package main

import (
	"context"
	"crypto/sha256"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"mime"
	"net/http"
	_ "net/http/pprof" // registers on DefaultServeMux; only mounted when STARGATE_PPROF=true
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"stargate-backend/agents"
	"stargate-backend/api"
	scmiddleware "stargate-backend/app/smart_contract"
	"stargate-backend/bitcoin"
	"stargate-backend/container"
	"stargate-backend/core/smart_contract"
	"stargate-backend/handlers"
	"stargate-backend/mcp"
	"stargate-backend/middleware"
	"stargate-backend/security"
	"stargate-backend/services"
	"stargate-backend/starlight"
	"stargate-backend/storage"
	auth "stargate-backend/storage/auth"
	"stargate-backend/storage/datadir"
	"stargate-backend/storage/ipfs"
	scstore "stargate-backend/storage/smart_contract"
	"stargate-backend/tui"

	"github.com/prometheus/client_golang/prometheus/promhttp"
)

//go:embed assets/frontend/*
var frontendAssets embed.FS

func contentTypeForFormat(format string) string {
	switch strings.ToLower(format) {
	case "png":
		return "image/png"
	case "jpg", "jpeg":
		return "image/jpeg"
	case "gif":
		return "image/gif"
	case "webp":
		return "image/webp"
	case "txt", "text":
		return "text/plain"
	default:
		return "application/octet-stream"
	}
}

// detectMimeType determines the MIME type based on file content and filename
// This is a simplified version of the inferMime function from api/data_api.go
func detectMimeType(content []byte, filename string) string {
	// Check filename-based detection first for common web assets
	// This is important because content detection often returns text/plain for JS/CSS
	lowerName := strings.ToLower(filename)
	switch {
	case strings.HasSuffix(lowerName, ".jpg"), strings.HasSuffix(lowerName, ".jpeg"):
		return "image/jpeg"
	case strings.HasSuffix(lowerName, ".png"):
		return "image/png"
	case strings.HasSuffix(lowerName, ".gif"):
		return "image/gif"
	case strings.HasSuffix(lowerName, ".webp"):
		return "image/webp"
	case strings.HasSuffix(lowerName, ".svg"):
		return "image/svg+xml"
	case strings.HasSuffix(lowerName, ".bmp"):
		return "image/bmp"
	case strings.HasSuffix(lowerName, ".html"), strings.HasSuffix(lowerName, ".htm"):
		return "text/html"
	case strings.HasSuffix(lowerName, ".json"):
		return "application/json"
	case strings.HasSuffix(lowerName, ".js"):
		return "text/javascript"
	case strings.HasSuffix(lowerName, ".css"):
		return "text/css"
	case strings.HasSuffix(lowerName, ".txt"), strings.HasSuffix(lowerName, ".md"):
		return "text/plain"
	}

	// Try to detect from content for unknown files
	if len(content) > 0 {
		sample := content
		if len(sample) > 512 {
			sample = sample[:512]
		}
		if detected := http.DetectContentType(sample); detected != "" && detected != "application/octet-stream" {
			return detected
		}
	}

	// Final content-based detection for common patterns
	if len(content) > 0 {
		trim := strings.TrimSpace(string(content))
		lower := strings.ToLower(trim)
		if strings.HasPrefix(lower, "<!doctype") || strings.HasPrefix(lower, "<html") {
			return "text/html"
		} else if strings.HasPrefix(lower, "<svg") {
			return "image/svg+xml"
		} else if strings.HasPrefix(lower, "{") || strings.HasPrefix(lower, "[") {
			// Simple JSON detection
			return "application/json"
		} else if isMostlyPrintable(trim) {
			return "text/plain"
		}
	}

	return "application/octet-stream"
}

// isMostlyPrintable checks if content is mostly printable text
func isMostlyPrintable(s string) bool {
	if len(s) == 0 {
		return false
	}
	printable := 0
	for _, r := range s {
		if r >= 32 && r <= 126 || r == '\n' || r == '\r' || r == '\t' {
			printable++
		}
	}
	return float64(printable)/float64(len(s)) > 0.8
}

// customUploadsHandler serves uploaded files with proper MIME type detection
// instead of relying on file extensions (hash-based filenames have no extensions)
func customUploadsHandler(uploadsDir string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// Extract relative path from URL (after /uploads/)
		relPath := strings.TrimPrefix(r.URL.Path, "/uploads/")
		if relPath == "" || relPath == "." {
			// Serve directory index if needed, otherwise not found
			http.FileServer(http.Dir(uploadsDir)).ServeHTTP(w, r)
			return
		}

		// Resolve path through the partition layout (tries
		// partitioned ab/cd/ef/<key> first, then flat fallback), then confine
		// it with the separator-aware helper. A bare HasPrefix check treats
		// uploadsDir + "-sibling" as inside uploadsDir (stargate-irl.5).
		filePath, err := confinedUploadPath(uploadsDir, relPath)
		if err != nil {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}

		// Check if file exists
		fileInfo, err := os.Stat(filePath)
		if os.IsNotExist(err) {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			http.Error(w, "Internal Server Error", http.StatusInternalServerError)
			return
		}

		// If it's a directory, use standard FileServer for indexing
		if fileInfo.IsDir() {
			http.StripPrefix("/uploads/", http.FileServer(http.Dir(uploadsDir))).ServeHTTP(w, r)
			return
		}

		// Open file for streaming (avoids loading entire file into memory)
		file, err := os.Open(filePath)
		if err != nil {
			http.Error(w, "Internal Server Error", http.StatusInternalServerError)
			return
		}
		defer file.Close()

		// Read only first 512 bytes for MIME detection
		sample := make([]byte, 512)
		n, err := file.Read(sample)
		if err != nil && err != io.EOF {
			http.Error(w, "Internal Server Error", http.StatusInternalServerError)
			return
		}
		sample = sample[:n]

		// Detect MIME type using content-based detection (Stealth Design)
		mimeType := detectMimeType(sample, filepath.Base(relPath))
		if mimeType == "" {
			mimeType = "application/octet-stream"
		}

		// Seek back to beginning for streaming
		if _, err := file.Seek(0, io.SeekStart); err != nil {
			http.Error(w, "Internal Server Error", http.StatusInternalServerError)
			return
		}

		// Set headers
		w.Header().Set("Content-Type", mimeType)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "public, max-age=31536000")
		w.Header().Set("Content-Length", strconv.FormatInt(fileInfo.Size(), 10))
		// Untrusted inscription/upload content: prevent active content (SVG/HTML/script)
		// from executing in the stargate origin if a user navigates to the URL.
		if isActiveUntrustedContent(mimeType) {
			w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
			w.Header().Set("Content-Disposition", "attachment")
		}

		// Stream file directly to response
		_, _ = io.Copy(w, file)
	}
}

// isActiveUntrustedContent reports MIME types that browsers may execute as documents.
func isActiveUntrustedContent(mimeType string) bool {
	m := strings.ToLower(strings.TrimSpace(mimeType))
	if i := strings.IndexByte(m, ';'); i >= 0 {
		m = strings.TrimSpace(m[:i])
	}
	switch m {
	case "image/svg+xml", "text/html", "application/xhtml+xml", "text/javascript", "application/javascript":
		return true
	default:
		return false
	}
}

// findImagePath searches for an image file within the blocks directory using the real block hash folder.
// Updated to support the 3-level partitioned layout (000/141/141985_xxxx/images/...).
func findImagePath(heightStr string, filename string) (string, bool) {
	baseDir := os.Getenv("BLOCKS_DIR")
	if baseDir == "" {
		baseDir = storage.DefaultPath("blocks")
	}

	height, err := strconv.ParseInt(heightStr, 10, 64)
	if err != nil {
		// fallback to legacy flat search if height parse fails
		pattern := filepath.Join(baseDir, fmt.Sprintf("%s_*", heightStr), "images", filename)
		if matches, _ := filepath.Glob(pattern); len(matches) > 0 {
			return matches[0], true
		}
		return "", false
	}

	blockDir, err := bitcoin.FindBlockDir(baseDir, height)
	if err != nil {
		return "", false
	}

	// The image is stored under <blockDir>/images/<filename>
	candidate := filepath.Join(blockDir, "images", filename)
	if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
		return candidate, true
	}

	// Legacy fallback (in case some old data is still flat)
	legacy := filepath.Join(baseDir, fmt.Sprintf("%s_00000000", heightStr), "images", filename)
	if info, err := os.Stat(legacy); err == nil && !info.IsDir() {
		return legacy, true
	}

	return "", false
}

// initializeMCPComponents is now a thin compatibility wrapper around the
// unified storage factory (Phase 7 cleanup).
//
// All storage decisions (MCP store, API keys, Ingestion, Data layer, caches)
// are made in one place: storage.LoadStorageConfigFromEnv() + NewAllStores().
// This removes ~100 lines of duplicated env-parsing and backend-selection logic.
//
// memory mode: fast ephemeral (in-memory keys + RAM cache) — excellent for
// debugging business logic and unit tests.
// sqlite mode: durable embedded single-binary (recommended default).
// No hybrid (filesystem JSON + sqlite) is supported — it would duplicate data.
func initializeMCPComponents() *storage.AllStores {
	cfg := storage.LoadStorageConfigFromEnv()

	allStores, err := storage.NewAllStores(cfg)
	if err != nil {
		log.Fatalf("failed to initialize unified storage (STARGATE_STORAGE=%s): %v", cfg.Type, err)
	}

	// The MCP/SmartContract Store is the one passed around as scmiddleware.Store
	mcpStore := allStores.SmartContractStore

	if _, ok := mcpStore.(*scstore.MemoryStore); ok {
		log.Printf("Components initialized with memory store")
	}

	// contract-<64-hex> is a legacy primary key for the same wish. Fold it onto
	// the bare hash before the HTTP server reads the catalog.
	if n, err := scstore.FoldContractPrefixTwins(context.Background(), mcpStore); err != nil {
		log.Printf("WARNING: contract-prefix twin fold failed: %v", err)
	} else if n > 0 {
		log.Printf("Folded %d contract-<hash> twin(s) onto the bare pixel hash", n)
	}

	// Returned whole rather than unpacked into pieces. Unpacking is how a second
	// data layer got built alongside this one: with only the pieces in hand,
	// runHTTPServer had no ingestion service or data storage to hand the
	// container, so the container made its own (stargate-a49).
	return allStores
}

// startMCPServices starts background services for sync (works with PostgreSQL or embedded SQLite).
func startMCPServices(ctx context.Context, escort *smart_contract.EscortService, store scmiddleware.Store, ingest *services.IngestionService, tipSource func() int64) {
	if store == nil {
		log.Printf("no valid store available, skipping background services")
		return
	}

	// The ingestion service is passed in, not derived. This used to build a DSN
	// here and hand it to StartIngestionSync, which constructed a third ingestion
	// service of its own; the derivation read STARGATE_PG_DSN but never
	// DATABASE_URL and never the configured storage type, so it could address a
	// different database than AllStores (stargate-t04).

	// Start ingestion -> MCP sync
	if os.Getenv("STARGATE_ENABLE_INGEST_SYNC") != "false" {
		syncInterval := 30 * time.Second
		if raw := os.Getenv("STARGATE_INGEST_SYNC_INTERVAL_SEC"); raw != "" {
			if v, err := strconv.Atoi(raw); err == nil && v > 0 {
				syncInterval = time.Duration(v) * time.Second
			}
		}

		if err := scmiddleware.StartIngestionSync(ctx, ingest, store, syncInterval); err != nil {
			log.Printf("ingestion sync disabled (init error): %v", err)
		} else {
			log.Printf("ingestion sync enabled (interval=%s)", syncInterval)
		}
	}

	// Start funding proof refresher (opt-in only; disabled by default since
	// the direct PSBT payment flow + block monitor makes external proof
	// refresh unnecessary for most deployments).
	if os.Getenv("STARGATE_ENABLE_FUNDING_SYNC") == "true" {
		fundingInterval := 60 * time.Second
		if raw := os.Getenv("STARGATE_FUNDING_SYNC_INTERVAL_SEC"); raw != "" {
			if v, err := strconv.Atoi(raw); err == nil && v > 0 {
				fundingInterval = time.Duration(v) * time.Second
			}
		}

		fundingProvider := "mock"
		if env := os.Getenv("STARGATE_FUNDING_PROVIDER"); env != "" {
			fundingProvider = env
		}
		fundingAPIBase := bitcoin.GetNetworkConfig(bitcoin.GetCurrentNetwork()).BaseURL
		if env := os.Getenv("STARGATE_FUNDING_API_BASE"); env != "" {
			fundingAPIBase = env
		}

		provider := scmiddleware.NewFundingProvider(fundingProvider, fundingAPIBase)
		// Confirmation depth is re-checked against the local chain tip, not the
		// provider; 0 means "unknown" and funding sync will only refresh proof
		// fields, never confirm.
		localTip := func() int64 {
			if tipSource == nil {
				return 0
			}
			return tipSource()
		}
		if err := scmiddleware.StartFundingSync(ctx, store, provider, escort, fundingInterval, localTip); err != nil {
			log.Printf("funding sync disabled (init error): %v", err)
		} else {
			log.Printf("funding sync enabled (interval=%s, provider=%s)", fundingInterval, fundingProvider)
		}
	} else {
		log.Printf("funding sync disabled (default; set STARGATE_ENABLE_FUNDING_SYNC=true to enable)")
	}
}

// consolidateEnvironmentPaths ensures all data-related environment variables are consistent.
func consolidateEnvironmentPaths() {
	// Root data directory
	dataDir := os.Getenv("STARGATE_DATA_DIR")
	if dataDir == "" {
		dataDir = "data"
	}

	// Consolidate standard paths if not explicitly set
	paths := map[string]string{
		"BLOCKS_DIR":             "blocks",
		"UPLOADS_DIR":            "uploads",
		"IPFS_STORAGE_DIR":       "ipfs_objects",
		"IPFS_EMBEDDED_REPO":     "ipfs_repo",
		"SMART_CONTRACTS_FILE":   "smart_contracts.json",
		"STARGATE_MCP_DB":        "sqlite/mcp.db",
		"STARGATE_API_KEYS_DB":   "sqlite/api_keys.db",
		"STARGATE_INGESTIONS_DB": "sqlite/ingestions.db",
	}

	// Ensure sqlite directory exists if we are using it
	sqliteDir := filepath.Join(dataDir, "sqlite")
	if err := os.MkdirAll(sqliteDir, 0755); err != nil {
		log.Printf("Warning: failed to create sqlite directory %s: %v", sqliteDir, err)
	}

	for envVar, defaultSubdir := range paths {
		if os.Getenv(envVar) == "" {
			resolved := filepath.Join(dataDir, defaultSubdir)
			os.Setenv(envVar, resolved)
			log.Printf("Consolidated %s to %s", envVar, resolved)
		}
	}
}

func main() {
	// CLI dispatch (serve/version/env/doctor/health/console/completion/help)
	// before any server setup. Bare `stargate` and `stargate serve` fall
	// through and start the HTTP server. install.sh uses `stargate --version`.
	if handleCLI(os.Args[1:]) {
		return
	}

	console := newConsoleControl()
	// Logs always land in the status sample. While the console owns the
	// terminal, extra is cleared so lines do not tear the screen. A non-TTY
	// (Docker, systemd) keeps writing to stderr.
	fan := &logFan{hub: console.hub, extra: os.Stderr}
	log.SetOutput(fan)

	ctx, stopSignals := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSignals()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	console.Start(ctx)

	interactive := tui.ShouldRun(os.Stdout, os.Stdin)
	tuiDone := make(chan struct{})
	if interactive {
		go func() {
			defer close(tuiDone)
			err := tui.Run(ctx, console.hub, os.Stdout, os.Stdin, tui.Options{
				View:    tui.ViewFromEnv(os.Getenv("STARGATE_TUI_VIEW")),
				Color:   tui.ColorEnabled(),
				ASCII:   tui.ASCIIRequested(),
				OnQuit:  cancel,
				OnReady: func() { fan.setExtra(nil) },
				OnExit:  func() { fan.setExtra(os.Stderr) },
			})
			if err != nil && !errors.Is(err, context.Canceled) {
				fan.setExtra(os.Stderr)
				fmt.Fprintf(os.Stderr, "status console unavailable (%v); logging here instead\n", err)
			}
		}()
	} else {
		close(tuiDone)
	}

	var serveErr error
	var ipfsClient *ipfs.Client
	// One exit path: put the terminal back, then close IPFS. Early returns
	// (quit during startup) hit this too.
	defer func() {
		console.SetPhase(tui.PhaseStopping, "shutting down")
		cancel()
		select {
		case <-tuiDone:
		case <-time.After(2 * time.Second):
		}
		log.SetOutput(os.Stderr)
		if serveErr != nil && !errors.Is(serveErr, context.Canceled) {
			fmt.Fprintf(os.Stderr, "stargate stopped: %v\n", serveErr)
		}
		if ipfsClient != nil {
			log.Println("Shutting down IPFS client...")
			_ = ipfsClient.Close()
		}
	}()

	log.Println("=== STARTING STARGATE BACKEND ===")

	// Ensure consistent data paths
	consolidateEnvironmentPaths()
	console.SetPhase(tui.PhaseStarting, "checking uploads")

	// Migrate flat uploads into three-level partitioned layout (idempotent).
	if uDir := os.Getenv("UPLOADS_DIR"); uDir != "" {
		if err := datadir.MigrateUploads(uDir); err != nil {
			log.Printf("WARNING: uploads partition migration failed: %v", err)
		}
		if err := datadir.MigrateContractPrefixResults(uDir); err != nil {
			log.Printf("WARNING: contract-prefix results migration failed: %v", err)
		}
	}

	if ctx.Err() != nil {
		return
	}

	console.SetPhase(tui.PhaseStarting, "opening storage")
	// Initialize MCP components (needed for both server and background)
	allStores := initializeMCPComponents()

	if ctx.Err() != nil {
		return
	}

	console.SetPhase(tui.PhaseStarting, "starting IPFS")
	// Initialize IPFS client (includes embedded node if enabled).
	// Closed by the defer registered above, after the console releases the terminal.
	ipfsClient = ipfs.NewClientFromEnv()

	if ctx.Err() != nil {
		return
	}

	// runHTTPServer owns the server-scoped background services and returns only
	// after they have stopped, so process-level defers (including IPFS close)
	// are guaranteed to run on SIGINT/SIGTERM.
	console.SetPhase(tui.PhaseStarting, "starting services")
	serveErr = runHTTPServer(ctx, allStores, ipfsClient, console)
}

func runHTTPServer(ctx context.Context, allStores *storage.AllStores, ipfsClient *ipfs.Client, console *consoleControl) error {
	log.Println("=== STARTING STARGATE HTTP SERVER ===")
	if console != nil {
		console.SetPhase(tui.PhaseStarting, "starting services")
	}

	// One data layer, unpacked here for readability rather than rebuilt.
	var store scmiddleware.Store = allStores.SmartContractStore
	apiKeyIssuer := allStores.APIKeyIssuer
	apiKeyValidator := allStores.APIKeyValidator
	ingestionSvc := allStores.IngestionService
	challengeStore := allStores.ChallengeStore

	// Wrap the MCP store so ConfirmContract / status updates / upserts invalidate
	// /api/open-contracts list caches (prevents stale /contracts first pages).
	notifyingStore := scstore.NewNotifyingStore(store)
	store = notifyingStore

	// Diagnostic snapshot of config that drives background CPU load.
	log.Printf("DIAG: STARGATE_AGENT_ENABLED=%s WATCHER=%s WORKER=%s POLL=%s",
		os.Getenv("STARGATE_AGENT_ENABLED"), os.Getenv("STARGATE_AGENT_WATCHER_ENABLED"), os.Getenv("STARGATE_AGENT_WORKER_ENABLED"),
		os.Getenv("STARGATE_AGENT_POLL_INTERVAL"))
	log.Printf("DIAG: BLOCK_MONITOR_INTERVAL=%s MAX_PER_CYCLE=%s RECONCILE_INTERVAL=%s RECONCILE_WINDOW=%s",
		os.Getenv("BLOCK_MONITOR_INTERVAL"), os.Getenv("BLOCK_MONITOR_MAX_PER_CYCLE"),
		os.Getenv("BLOCK_MONITOR_RECONCILE_INTERVAL"), os.Getenv("BLOCK_MONITOR_RECONCILE_WINDOW"))
	log.Printf("DIAG: INGEST_SYNC=%s FUNDING_SYNC=%s IPFS_MIRROR=%s GOMAXPROCS=%d goroutines_at_startup=%d",
		os.Getenv("STARGATE_ENABLE_INGEST_SYNC"), os.Getenv("STARGATE_ENABLE_FUNDING_SYNC"),
		os.Getenv("IPFS_MIRROR_ENABLED"), runtime.GOMAXPROCS(0), runtime.NumGoroutine())

	// Initialize IPFS native storage
	ipfsStorageDir := os.Getenv("IPFS_STORAGE_DIR")
	if ipfsStorageDir == "" {
		ipfsStorageDir = "ipfs_objects"
	}
	if err := os.MkdirAll(ipfsStorageDir, 0755); err != nil {
		log.Printf("Warning: failed to create IPFS storage directory %s: %v", ipfsStorageDir, err)
	} else {
		log.Printf("IPFS native storage initialized at: %s", ipfsStorageDir)
	}

	var mirror mirrorState
	onMirroredFile := func(ctx context.Context, ev ipfs.FileDownloadedEvent) {
		scmiddleware.IngestDownloadedFile(ctx, ev.FilePath, ev.CID, ingestionSvc, store)
		mirror.noteStegoFile(filepath.Base(ev.FilePath))
	}
	ipfsCfg := ipfs.LoadMirrorConfig()
	// When the mirror downloads a new file, trigger ingestion immediately
	// instead of relying on a separate pubsub re-fetch cycle.
	ipfsCfg.OnFileDownloaded = onMirroredFile
	wishCfg := ipfs.LoadWishMirrorConfig()
	wishCfg.OnFileDownloaded = onMirroredFile
	if ipfsCfg.Enabled {
		go mirror.startWithRetry(ctx, ipfsCfg, false)
	}
	if wishCfg.Enabled {
		go mirror.startWithRetry(ctx, wishCfg, true)
	}
	if console != nil {
		console.SetMirror(&mirror)
	}

	// Initialize dependency container
	container := container.NewContainer(allStores)
	// Stops the peer-cleanup and contract-cache goroutines on the way out, which
	// the Container comment claimed for a while without a method to back it.
	defer container.Close()

	// Start Bitcoin full node (btcd, no mining) or external/off chain backend.
	// This replaces unreliable public mempool.space polling for block data.
	if console != nil {
		console.SetPhase(tui.PhaseStarting, "starting Bitcoin node")
	}
	chainCtx, chainCancel := context.WithCancel(ctx)
	chainRuntime, err := bitcoin.StartChainFromEnv(chainCtx)
	if err != nil {
		chainCancel()
		if console != nil {
			console.SetPhase(tui.PhaseStopping, err.Error())
		}
		return fmt.Errorf("bitcoin chain backend failed to start: %w", err)
	}
	if console != nil {
		console.SetChain(chainRuntime)
	}
	defer func() {
		chainCancel()
		if err := chainRuntime.Close(); err != nil {
			log.Printf("bitcoin chain close: %v", err)
		}
	}()
	log.Printf("bitcoin chain ready (mode=%s network=%s)", chainRuntime.Mode, chainRuntime.Backend.Network())

	// Initialize EscortService
	rpcURL := bitcoin.GetNetworkConfig(bitcoin.GetCurrentNetwork()).BaseURL
	if env := os.Getenv("STARGATE_FUNDING_API_BASE"); env != "" {
		rpcURL = env
	}
	verifier := smart_contract.NewMerkleProofVerifier(rpcURL)
	interpreter := smart_contract.NewScriptInterpreter()
	escort := smart_contract.NewEscortService(verifier, interpreter)

	// Initialize HTTP MCP server (always enabled)
	scannerManager := starlight.GetScannerManager()
	httpMCPServer := mcp.NewHTTPMCPServer(store, apiKeyValidator, apiKeyIssuer, ingestionSvc, scannerManager, container.SmartContractService, challengeStore)
	httpMCPServer.SetChainBackend(chainRuntime.Backend)
	actionLimiter := middleware.NewActionLimiterFromEnv()
	httpMCPServer.SetActionLimiter(actionLimiter)
	publicRateLimiter := middleware.LoadPublicRateLimiter()

	// Set the smart contract handler with the store
	container.SetSmartContractHandler(store)
	// Also allow inscription handler to mirror into MCP store
	container.InscriptionHandler.SetStore(store)
	// Wire cache invalidation after mutations (handler now exists).
	notifyingStore.SetOnMutation(func() {
		if container.SmartContractHandler != nil {
			container.SmartContractHandler.InvalidateContractCache()
		}
	})

	// Start MCP background services if using PostgreSQL AND MCP server is not running separately
	if os.Getenv("STARGATE_MODE") != "mcp-only" && os.Getenv("STARGATE_MODE") != "both" {
		tipSource := func() int64 {
			if chainRuntime == nil || chainRuntime.Backend == nil {
				return 0
			}
			h, err := chainRuntime.Backend.GetTipHeight(context.Background())
			if err != nil {
				return 0
			}
			return h
		}
		startMCPServices(ctx, escort, store, ingestionSvc, tipSource)
	} else {
		log.Println("MCP background services skipped (will be handled by separate MCP process)")
	}

	// Start built-in agent orchestrator (opt-in via STARGATE_AGENT_ENABLED).
	// This brings the former Python starlight.agents orchestration logic into stargate.
	agentCfg := agents.LoadConfig()
	if agentCfg.Enabled {
		// Propagate executor config from LoadConfig into env so NewAutoDetectExecutor picks it up
		if agentCfg.ExecutorTool != "" {
			os.Setenv("STARGATE_AGENT_EXECUTOR", agentCfg.ExecutorTool)
		}
		if agentCfg.ExecutorModel != "" {
			os.Setenv("STARGATE_AGENT_EXECUTOR_MODEL", agentCfg.ExecutorModel)
		}

		agentOrch := agents.NewOrchestrator(agentCfg, store, nil)
		agentOrch.Start(ctx)
		defer agentOrch.Stop()
		log.Printf("Built-in agents enabled (watcher=%v, worker=%v, tool=%s, model=%s)",
			agentCfg.WatcherEnabled, agentCfg.WorkerEnabled, agentCfg.ExecutorTool, agentCfg.ExecutorModel)
	} else {
		log.Println("Built-in agents disabled (set STARGATE_AGENT_ENABLED=true to enable)")
	}

	// Set up middleware chain
	mux := http.NewServeMux()

	// Register HTTP MCP routes
	httpMCPServer.RegisterRoutes(mux)

	// Apply middleware to all routes
	if console != nil {
		console.SetPhase(tui.PhaseStarting, "starting HTTP")
	}
	routes, mcpRestServer, blockMonitor := setupRoutes(ctx, mux, container, store, apiKeyIssuer, apiKeyValidator, challengeStore, ingestionSvc, &mirror, escort, chainRuntime.Backend, console)
	defer blockMonitor.Stop()

	// Set smart_contract server reference on MCP server (must be done after mcpRestServer is created)
	httpMCPServer.SetServer(mcpRestServer)
	// Wire chain backend into REST smart-contract server (PSBT / UTXO).
	if mcpRestServer != nil {
		mcpRestServer.SetUTXOClient(chainRuntime.Backend)
		mcpRestServer.SetActionLimiter(actionLimiter)
	}

	handler := middleware.Recovery(
		middleware.Logging(
			middleware.SecurityHeaders(
				middleware.CORS(
					middleware.PublicRateLimit(publicRateLimiter)(
						middleware.Timeout(30 * time.Second)(routes),
					),
				)),
		),
	)

	// Determine HTTP port (allow override when both modes running)
	httpPort := os.Getenv("STARGATE_HTTP_PORT")
	if httpPort == "" {
		httpPort = "3001"
	}

	log.Printf("Server starting on :%s", httpPort)
	log.Printf("Frontend available at: http://localhost:%s", httpPort)
	log.Printf("Stargate API endpoints at: http://localhost:%s/api/", httpPort)
	log.Printf("Bitcoin steganography API at: http://localhost:%s/bitcoin/v1/", httpPort)
	log.Printf("Smart contract API at: http://localhost:%s/api/smart_contract/", httpPort)
	log.Printf("MCP HTTP tools at: http://localhost:%s/mcp/tools", httpPort)
	log.Printf("MCP HTTP calls at: http://localhost:%s/mcp/call", httpPort)
	log.Printf("Proxy to steganography API (port 8080) at: http://localhost:%s/stego/", httpPort)
	if diagnosticsEnabled("STARGATE_METRICS") {
		log.Printf("Metrics (loopback only) at: http://localhost:%s/metrics", httpPort)
	}
	if diagnosticsEnabled("STARGATE_PPROF") {
		log.Printf("pprof (loopback only) at: http://localhost:%s/debug/pprof/", httpPort)
	}
	log.Printf("Runtime info: GOMAXPROCS=%d numCPU=%d", runtime.GOMAXPROCS(0), runtime.NumCPU())

	// Lightweight periodic diagnostic heartbeat to correlate CPU with activity.
	go func() {
		t := time.NewTicker(5 * time.Minute)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				g := runtime.NumGoroutine()
				log.Printf("DIAG heartbeat: goroutines=%d", g)
			}
		}
	}()

	server := &http.Server{Addr: ":" + httpPort, Handler: handler}
	serverErr := make(chan error, 1)
	go func() {
		serverErr <- server.ListenAndServe()
	}()

	// A refused bind reports within this window. After it passes, the console
	// can tell the operator the browser URL is open.
	readyTimer := time.NewTimer(80 * time.Millisecond)
	defer readyTimer.Stop()
	readyC := readyTimer.C

	for {
		select {
		case err := <-serverErr:
			if errors.Is(err, http.ErrServerClosed) {
				return nil
			}
			if console != nil {
				console.SetPhase(tui.PhaseStopping, err.Error())
			}
			return err
		case <-readyC:
			readyC = nil
			if console != nil {
				console.SetPhase(tui.PhaseReady, "listening on :"+httpPort)
				console.publish()
			}
		case <-ctx.Done():
			log.Printf("Shutdown requested; draining HTTP requests")
			shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if err := server.Shutdown(shutdownCtx); err != nil {
				_ = server.Close()
				<-serverErr
				return fmt.Errorf("HTTP shutdown: %w", err)
			}
			if err := <-serverErr; err != nil && !errors.Is(err, http.ErrServerClosed) {
				return err
			}
			return nil
		}
	}
}

func setupRoutes(ctx context.Context, mux *http.ServeMux, container *container.Container, store scmiddleware.Store, apiKeyIssuer auth.APIKeyIssuer, apiKeyValidator auth.APIKeyValidator, challengeStore *auth.ChallengeStore, ingestionSvc *services.IngestionService, mirror *mirrorState, escort *smart_contract.EscortService, chainBackend bitcoin.ChainBackend, console *consoleControl) (http.Handler, *scmiddleware.Server, *bitcoin.BlockMonitor) {
	// Initialize MCP REST server for HTTP routes
	mcpRestServer := scmiddleware.NewServer(store, apiKeyValidator, ingestionSvc)
	if escort != nil {
		mcpRestServer.SetEscortService(escort)
	}
	if chainBackend != nil {
		mcpRestServer.SetUTXOClient(chainBackend)
	}
	mcpRestServer.RegisterRoutes(mux)
	if err := scmiddleware.StartStegoPubsubSync(ctx, mcpRestServer); err != nil {
		log.Printf("stego pubsub sync disabled: %v", err)
	}
	if err := scmiddleware.StartSyncPubsubSync(ctx, mcpRestServer); err != nil {
		log.Printf("mcp event sync disabled: %v", err)
	}
	// Health endpoints
	mux.HandleFunc("/api/health", container.HealthHandler.HandleHealth)
	if console != nil {
		mux.HandleFunc("/api/console/status", console.handleStatus)
	}

	// Peer Discovery endpoints
	mux.HandleFunc("/api/peers/register", container.DiscoveryHandler.HandleRegisterPeer)
	mux.HandleFunc("/api/peers/unregister", container.DiscoveryHandler.HandleUnregisterPeer)
	mux.HandleFunc("/api/peers", container.DiscoveryHandler.HandleListPeers)

	mux.HandleFunc("/api/ipfs-mirror/status", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}

		w.Header().Set("Content-Type", "application/json")
		status := mirror.Status()
		if err := json.NewEncoder(w).Encode(status); err != nil {
			http.Error(w, "failed to encode status", http.StatusInternalServerError)
			return
		}
	})

	// Auth: login/challenge/verify share one api_keys store with middleware and MCP.
	keyHandler := handlers.NewAPIKeyHandler(apiKeyIssuer, apiKeyValidator, challengeStore)
	mux.HandleFunc("/api/auth/login", keyHandler.HandleLogin)
	mux.HandleFunc("/api/auth/logout", keyHandler.HandleLogout)
	mux.HandleFunc("/api/auth/challenge", keyHandler.HandleChallenge)
	mux.HandleFunc("/api/auth/verify", keyHandler.HandleVerify)

	// Helper function to wrap handlers with auth
	wrapWithAuth := func(h http.HandlerFunc) http.Handler {
		return middleware.APIAuth(apiKeyValidator)(h)
	}

	// API Documentation - includes Swagger UI
	mux.HandleFunc("/api/docs", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/api/docs/", http.StatusFound)
	})
	mux.Handle("/api/docs/", http.StripPrefix("/api/docs/", http.FileServer(http.Dir("./docs"))))

	// Swagger UI redirect
	mux.HandleFunc("/swagger", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/api/docs/swagger.html", http.StatusFound)
	})
	mux.HandleFunc("/swagger/", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/api/docs/swagger.html", http.StatusFound)
	})

	registerDiagnosticRoutes(mux)

	// Inscription endpoints
	mux.HandleFunc("/api/inscriptions", container.InscriptionHandler.HandleGetInscriptions)
	mux.Handle("/api/inscriptions/", wrapWithAuth(container.InscriptionHandler.HandleInscription))
	mux.Handle("/api/inscribe", wrapWithAuth(container.InscriptionHandler.HandleCreateInscription))

	// Surface ownership catalog (primary vs legacy aliases) — see api/surfaces.go and docs/arch/MCP_UNIFIED_PLAN.md
	mux.HandleFunc("/api/surfaces", api.HandleSurfaces)

	// Block endpoints — primary browse APIs live under /api/data/*; /api/blocks is a legacy alias.
	// /api/blocks retired (3bk.8); use /api/data/blocks
	_ = container.BlockHandler // keep handler in container for data API parity if needed

	// UI contract list (inscription-shaped for the frontend). Prefer /api/open-contracts.
	// Lifecycle CRUD for agents stays on /api/smart_contract/*; MCP tools shim the same store.
	// Primary UI wish/contract browse (inscription-shaped).
	// Retired (3bk.8): /api/smart-contracts, /api/contracts-confirmed,
	// /api/data/contracts-with-pagination, /api/contract-stego(+ /create).
	mux.HandleFunc("/api/open-contracts", container.SmartContractHandler.HandleGetContracts)

	// Ingestion endpoints
	mux.Handle("/api/ingest-inscription", wrapWithAuth(container.IngestionHandler.HandleIngest))
	mux.HandleFunc("/api/ingest-inscription/", container.IngestionHandler.HandleGetIngestion)
	mux.HandleFunc("/api/ingest-hash", container.IngestionHandler.HandleHashImage)

	// Search endpoints
	mux.HandleFunc("/api/search", container.SearchHandler.HandleSearch)

	// QR code endpoints
	mux.HandleFunc("/api/qrcode", container.QRCodeHandler.HandleGenerateQRCode)

	// Proxy endpoints
	mux.Handle("/stego/", wrapWithAuth(container.ProxyHandler.HandleProxy))
	mux.Handle("/analyze/", wrapWithAuth(container.ProxyHandler.HandleProxy))
	mux.Handle("/generate/", wrapWithAuth(container.ProxyHandler.HandleProxy))

	// Serve uploaded files with proper MIME type detection
	uploadsDir := os.Getenv("UPLOADS_DIR")
	_ = os.MkdirAll(uploadsDir, 0755)
	mux.HandleFunc("/uploads/", customUploadsHandler(uploadsDir))

	// Serve sandbox files (alias for /uploads/results).
	// Uses partition-aware resolution so /sandbox/<hash>/file resolves to
	// results/ab/cd/ef/<hash>/file on disk.
	resultsDir := filepath.Join(uploadsDir, "results")
	_ = os.MkdirAll(resultsDir, 0755)
	mux.HandleFunc("/sandbox/", sandboxHandler(uploadsDir, resultsDir))

	// Serve frontend files from embedded FS
	frontendFS, _ := fs.Sub(frontendAssets, "assets/frontend")

	// Crawler files carry absolute URLs, so render them per request instead of
	// shipping the build machine's hostname. The same binary is reachable via
	// the k8s ingress and the public tunnel, which have different origins.
	sitemapHandler := handlers.NewSitemapHandler(frontendFS)
	mux.HandleFunc("/sitemap.xml", sitemapHandler.HandleSitemap)
	mux.HandleFunc("/sitemap-index.xml", sitemapHandler.HandleSitemapIndex)
	mux.HandleFunc("/robots.txt", sitemapHandler.HandleRobots)

	// serveFrontendFile serves one embedded file with a cache policy that
	// matches the file kind. Vite emits content-hashed filenames under
	// /assets/, so those are immutable for a year; index.html and every
	// other path is revalidated on each load (ETag) so a rebuild is picked
	// up on the next page load instead of heuristically cached forever by
	// the browser. Directories never serve listings — callers fall through.
	serveFrontendFile := func(w http.ResponseWriter, r *http.Request, path string) bool {
		content, err := fs.ReadFile(frontendFS, path)
		if err != nil {
			return false
		}
		contentType := mime.TypeByExtension(filepath.Ext(path))
		if contentType == "" {
			contentType = http.DetectContentType(content)
		}
		w.Header().Set("Content-Type", contentType)
		if strings.HasPrefix(path, "assets/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			_, _ = w.Write(content)
			return true
		}
		sum := sha256.Sum256(content)
		etag := fmt.Sprintf("\"%x\"", sum[:16])
		w.Header().Set("ETag", etag)
		w.Header().Set("Cache-Control", "no-cache, must-revalidate")
		if r.Header.Get("If-None-Match") == etag {
			w.WriteHeader(http.StatusNotModified)
			return true
		}
		_, _ = w.Write(content)
		return true
	}

	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		// Clean the path to prevent directory traversal
		path := filepath.Clean(strings.TrimPrefix(r.URL.Path, "/"))
		if path == "." || path == "" {
			path = "index.html"
		}

		// Directories are never served as file listings — they fall through
		// to the SPA fallback so client routes that share a directory name
		// (e.g. /docs, /desktop) render the app.
		if info, err := fs.Stat(frontendFS, path); err == nil && !info.IsDir() {
			serveFrontendFile(w, r, path)
			return
		}

		// Fallback to index.html for SPA routing
		// Only fallback if it doesn't look like an API or content request
		if !strings.HasPrefix(r.URL.Path, "/api/") &&
			!strings.HasPrefix(r.URL.Path, "/bitcoin/") &&
			!strings.HasPrefix(r.URL.Path, "/mcp/") &&
			!strings.HasPrefix(r.URL.Path, "/content/") &&
			!strings.HasPrefix(r.URL.Path, "/uploads/") &&
			!strings.HasPrefix(r.URL.Path, "/sandbox/") &&
			!strings.HasPrefix(r.URL.Path, "/stego/") &&
			!strings.HasPrefix(r.URL.Path, "/analyze/") &&
			!strings.HasPrefix(r.URL.Path, "/generate/") &&
			!strings.HasPrefix(r.URL.Path, "/metrics") &&
			!strings.HasPrefix(r.URL.Path, "/swagger") {

			// If the request has an extension and we reached here, the file was not found.
			// Return 404 instead of index.html to avoid "raw HTML" in SPA fetches.
			ext := filepath.Ext(path)
			if ext != "" && ext != ".html" {
				http.NotFound(w, r)
				return
			}

			if !serveFrontendFile(w, r, "index.html") {
				http.NotFound(w, r)
			}
			return
		}

		http.NotFound(w, r)
	})

	// Bitcoin API for scanning
	bitcoinNetwork := bitcoin.GetCurrentNetwork()
	bitcoinClient := bitcoin.NewBitcoinNodeClientForNetwork(bitcoinNetwork)
	if chainBackend != nil {
		bitcoinClient.SetChainBackend(chainBackend)
	}
	bitcoinAPI := bitcoin.NewBitcoinAPIWithClient(bitcoinClient)
	// /api/health is registered earlier, while the chain client does not exist yet.
	// Fill it now so it reports this scanner and node instead of empty zeros.
	if container.HealthService != nil {
		container.HealthService.SetScanner(starlight.GetScannerManager())
		container.HealthService.SetNode(bitcoinClient)
	}

	// Enhanced data API endpoints (keep existing functionality)
	dataStorage := container.DataStorage
	blockMonitor := bitcoin.NewBlockMonitorWithStorageAndAPI(
		bitcoinClient,
		dataStorage,
		bitcoinAPI,
	)
	if chainBackend != nil {
		blockMonitor.SetChainBackend(chainBackend)
	}
	log.Printf("DIAG: block monitor created (effective intervals logged at start)")
	if console != nil {
		console.SetMonitor(blockMonitor)
	}
	// The same handle StartIPFSIngestionSync and StartWishGC are given below.
	// This read container.IngestionService while they read ingestionSvc, and the
	// two were separately constructed services over what was not necessarily even
	// the same database (stargate-a49).
	blockMonitor.SetIngestionService(ingestionSvc)
	blockMonitor.SetStegoReconciler(bitcoin.StegoReconcilerFunc(func(ctx context.Context, stegoCID, expectedHash string) error {
		return mcpRestServer.ReconcileStego(ctx, stegoCID, expectedHash)
	}))
	blockMonitor.SetSandboxExtractor(bitcoin.SandboxExtractorFunc(func(ctx context.Context, contractID string) error {
		return mcpRestServer.DownloadSandboxArtifacts(ctx, contractID)
	}))
	blockMonitor.SetIPFSUnpin(func(ctx context.Context, path string) error {
		return mirror.UnpinPath(ctx, path)
	})
	// All Store implementations (Memory, SQLite, PG) now satisfy bitcoin.SweepTaskStore
	// because the required methods are part of the core Store interface (Phase 5).
	var sweepClient bitcoin.UTXOClient = chainBackend
	if sweepClient == nil {
		sweepClient = bitcoin.NewMempoolClient()
	}
	blockMonitor.SetSweepDependencies(store, sweepClient)
	// Mirror downloads can arrive before setupRoutes reaches this point.
	// The closure above reads the pointer, so set it before Start.
	if mirror != nil {
		mirror.setBlockMonitor(blockMonitor)
	}
	// OP_RETURN-based matching: block monitor discovers contracts during normal
	// block processing. A background walk covers history the tip tracker skips.
	if err := scmiddleware.StartIPFSIngestionSync(ctx, ingestionSvc, store, func(ctx context.Context, recent int) error {
		return blockMonitor.ReconcileRecentBlocks(ctx, recent)
	}); err != nil {
		log.Printf("ipfs ingestion sync disabled: %v", err)
	}
	scmiddleware.StartWishGC(ctx, ingestionSvc, store, func(ctx context.Context, path string) error {
		return mirror.UnpinPath(ctx, path)
	})

	// Pre-cache historical blocks (with rate limiting)
	go func() {
		if bitcoinNetwork != "mainnet" {
			log.Printf("Skipping historical block pre-cache on %s", bitcoinNetwork)
			return
		}
		log.Println("Pre-caching historical Bitcoin blocks...")
		// Start with most important blocks first
		priorityBlocks := []int64{0, 174923, 481824}
		otherBlocks := []int64{1, 210000, 420000, 630000, 709632}

		// Cache priority blocks immediately
		for _, height := range priorityBlocks {
			if ctx.Err() != nil {
				return
			}
			log.Printf("Caching priority historical block %d...", height)
			if err := blockMonitor.ProcessBlock(height); err != nil {
				log.Printf("Failed to cache block %d: %v", height, err)
			} else {
				log.Printf("Successfully cached block %d", height)
			}
			if !waitForContext(ctx, 2*time.Second) {
				return
			}
		}

		// Cache other blocks with longer delays
		for _, height := range otherBlocks {
			if ctx.Err() != nil {
				return
			}
			log.Printf("Caching historical block %d...", height)
			if err := blockMonitor.ProcessBlock(height); err != nil {
				log.Printf("Failed to cache block %d: %v", height, err)
			} else {
				log.Printf("Successfully cached block %d", height)
			}
			if !waitForContext(ctx, 5*time.Second) {
				return
			}
		}

		log.Println("Historical blocks caching completed")
	}()

	dataAPI := api.NewDataAPI(
		dataStorage,
		blockMonitor,
		bitcoinAPI,
	)

	// Keep the content tx index in sync as new blocks arrive.
	if blockMonitor != nil {
		blockMonitor.OnBlockProcessed(dataAPI.IndexBlock)
	}
	if err := blockMonitor.Start(); err != nil {
		log.Printf("Failed to start block monitor: %v", err)
	} else {
		log.Println("Block monitor started successfully")
	}

	mux.HandleFunc("/api/data/block/", dataAPI.HandleGetBlockData)
	mux.HandleFunc("/api/data/blocks", dataAPI.HandleGetRecentBlocks)
	mux.HandleFunc("/api/data/block-summaries", dataAPI.HandleGetBlockSummaries)
	mux.HandleFunc("/api/data/block-inscriptions/", dataAPI.HandleGetBlockInscriptionsPaginated)
	mux.HandleFunc("/api/data/stats", dataAPI.HandleGetSteganographyStats)
	mux.HandleFunc("/api/data/updates", dataAPI.HandleRealtimeUpdates)
	mux.HandleFunc("/api/data/scan", dataAPI.HandleScanBlockOnDemand)
	mux.HandleFunc("/api/data/block-images", dataAPI.HandleGetBlockImages)
	// /api/block-images retired (3bk.8); use /api/data/block-images
	if os.Getenv("STARLIGHT_CALLBACK_SECRET") == "" {
		log.Printf("SECURITY: /api/stego/callback is disabled until STARLIGHT_CALLBACK_SECRET is configured")
	}
	mux.HandleFunc("/api/stego/callback", dataAPI.HandleStegoCallback)
	mux.HandleFunc("/content/", dataAPI.HandleContent)

	// Serve block images
	mux.HandleFunc("/api/block-image/", func(w http.ResponseWriter, r *http.Request) {
		// Extract height and filename from URL path
		pathParts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/block-image/"), "/")
		if len(pathParts) < 2 {
			http.Error(w, "Invalid URL format", http.StatusBadRequest)
			return
		}

		height := pathParts[0]
		filename := pathParts[1]
		// Contract ids use wish-<hash>; on-disk image keys are bare pixel hash.
		filename = strings.TrimPrefix(filename, "wish-")

		// Try to locate the image on disk (blocks/<height>_<hash>/images/<filename>)
		if fsPath, ok := findImagePath(height, filename); ok {
			log.Printf("Serving image from filesystem: %s", fsPath)
			if filepath.Ext(fsPath) == "" {
				if file, err := os.Open(fsPath); err == nil {
					defer file.Close()
					buf := make([]byte, 512)
					n, _ := file.Read(buf)
					if n > 0 {
						w.Header().Set("Content-Type", http.DetectContentType(buf[:n]))
					}
				}
			}
			http.ServeFile(w, r, fsPath)
			return
		}

		// Fallback: check UPLOADS_DIR (images received via IPFS or local creation)
		if uDir := os.Getenv("UPLOADS_DIR"); uDir != "" {
			uploadPath, err := confinedResolvedPath(uDir, datadir.PartResolve(uDir, filename))
			if err != nil {
				http.Error(w, "Invalid filename", http.StatusBadRequest)
				return
			}
			if info, err := os.Stat(uploadPath); err == nil && !info.IsDir() {
				log.Printf("Serving image from uploads fallback: %s", uploadPath)
				http.ServeFile(w, r, uploadPath)
				return
			}
		}

		// Fallback to Postgres storage: delegate to data API to build an in-memory response
		h, _ := strconv.ParseInt(height, 10, 64)
		if cache, err := dataStorage.GetBlockData(h); err == nil {
			if block, ok := cache.(*storage.BlockDataCache); ok {
				for _, img := range block.Images {
					if img.FileName == filename {
						if len(img.Data) == 0 {
							// Inline bytes not present (e.g., DB-only storage)
							http.NotFound(w, r)
							return
						}
						w.Header().Set("Content-Type", contentTypeForFormat(img.Format))
						w.Header().Set("Content-Length", fmt.Sprintf("%d", len(img.Data)))
						_, _ = w.Write(img.Data)
						return
					}
				}
			}
		}

		http.NotFound(w, r)
	})

	// Bitcoin steganography scanning endpoints
	mux.HandleFunc("/bitcoin/v1/health", bitcoinAPI.HandleHealth)
	mux.HandleFunc("/bitcoin/v1/info", bitcoinAPI.HandleInfo)
	mux.HandleFunc("/bitcoin/v1/scan/transaction", bitcoinAPI.HandleScanTransaction)
	mux.HandleFunc("/bitcoin/v1/scan/image", bitcoinAPI.HandleScanImage)
	mux.HandleFunc("/bitcoin/v1/scan/block", bitcoinAPI.HandleBlockScan)
	mux.HandleFunc("/bitcoin/v1/extract", bitcoinAPI.HandleExtract)
	mux.HandleFunc("/bitcoin/v1/transaction/", bitcoinAPI.HandleGetTransaction)

	// MCP tools are available via HTTP endpoints at /mcp/

	log.Printf("All routes registered, returning handler")
	return mux, mcpRestServer, blockMonitor
}

func waitForContext(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// confinedUploadPath resolves a URL-relative upload path through the partition
// layout and refuses anything that escapes baseDir. SanitizePath is the check;
// ResolveUploadRelPath is only the layout mapping.
func confinedUploadPath(baseDir, relPath string) (string, error) {
	return confinedResolvedPath(baseDir, datadir.ResolveUploadRelPath(baseDir, relPath))
}

// confinedResolvedPath accepts an already-resolved filesystem path and refuses
// it unless it stays inside baseDir, including the base itself. Relativizing
// first lets SanitizePath run on a join of two cleaned paths instead of a
// hand-rolled HasPrefix that treats baseDir+"-sibling" as inside baseDir.
func confinedResolvedPath(baseDir, resolved string) (string, error) {
	baseDir = filepath.Clean(baseDir)
	resolved = filepath.Clean(resolved)
	rel, err := filepath.Rel(baseDir, resolved)
	if err != nil {
		return "", err
	}
	if rel == "." {
		return baseDir, nil
	}
	return security.SanitizePath(baseDir, rel)
}

// sandboxHandler serves /sandbox/<hash>/… from results/. A missing tree
// (this node has not confirmed / unpacked yet) returns a short HTML note
// instead of a blank 404 so the UI tab matches the docs.
func sandboxHandler(uploadsDir, resultsDir string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		rel := strings.TrimPrefix(r.URL.Path, "/sandbox/")
		if rel == "" || rel == "." {
			http.NotFound(w, r)
			return
		}
		resolved, err := confinedResolvedPath(resultsDir, datadir.ResolveUploadRelPath(uploadsDir, "results/"+rel))
		if err != nil {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
		info, err := os.Stat(resolved)
		if os.IsNotExist(err) {
			writeSandboxEmpty(w, r.URL.Path)
			return
		} else if err != nil {
			http.Error(w, "Internal Server Error", http.StatusInternalServerError)
			return
		}
		if info.IsDir() {
			// Keep the URL as /sandbox/<hash>/ so relative assets
			// (quantum.min.css, vendor/…) resolve under the hash, not /sandbox/.
			if !strings.HasSuffix(r.URL.Path, "/") {
				http.Redirect(w, r, pathWithSlash(r), http.StatusMovedPermanently)
				return
			}
			index := filepath.Join(resolved, "index.html")
			if _, err := os.Stat(index); err == nil {
				http.ServeFile(w, r, index)
				return
			}
			// Music / artifact contracts unpack files without an index.
			// List them instead of claiming the sandbox is empty.
			if err := writeSandboxListing(w, r.URL.Path, resolved); err != nil {
				http.Error(w, "Internal Server Error", http.StatusInternalServerError)
			}
			return
		}
		http.ServeFile(w, r, resolved)
	}
}

func writeSandboxEmpty(w http.ResponseWriter, requestPath string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNotFound)
	_, _ = fmt.Fprintf(w, `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><title>Sandbox empty</title>
<style>
body{font:16px/1.5 system-ui,sans-serif;max-width:40rem;margin:3rem auto;padding:0 1.25rem;color:#e5e7eb;background:#0f172a}
code{font-family:ui-monospace,monospace;font-size:.9em}
</style></head><body>
<h1>Sandbox not unpacked yet</h1>
<p>Nothing is at <code>%s</code> on this node.</p>
<p>Deliverables unpack when <strong>this node</strong> confirms the funding transaction on-chain. Gossip and stego metadata do not extract. If the tx is already confirmed here, retry <code>POST /api/smart_contract/contracts/{id}/sandbox/pull</code>.</p>
</body></html>`, htmlEscape(requestPath))
}

func htmlEscape(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;")
	return r.Replace(s)
}

func writeSandboxListing(w http.ResponseWriter, requestPath, dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	var b strings.Builder
	b.WriteString(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><title>Sandbox files</title>
<style>
body{font:16px/1.5 system-ui,sans-serif;max-width:44rem;margin:3rem auto;padding:0 1.25rem;color:#e5e7eb;background:#0f172a}
code,a{font-family:ui-monospace,monospace;font-size:.9em}
a{color:#93c5fd}
ul{padding-left:1.2rem}
</style></head><body>
<h1>Sandbox files</h1>
<p>Unpacked at <code>`)
	b.WriteString(htmlEscape(requestPath))
	b.WriteString(`</code>. No <code>index.html</code>.</p>
<ul>
`)
	n := 0
	for _, e := range entries {
		name := e.Name()
		if name == "" || strings.HasPrefix(name, ".") {
			continue
		}
		href := "./" + pathEscape(name)
		if e.IsDir() {
			href += "/"
			name += "/"
		}
		fmt.Fprintf(&b, "<li><a href=\"%s\">%s</a></li>\n", htmlEscape(href), htmlEscape(name))
		n++
	}
	if n == 0 {
		b.WriteString("<li><em>empty directory</em></li>\n")
	}
	b.WriteString("</ul></body></html>")
	_, err = io.WriteString(w, b.String())
	return err
}

func pathEscape(name string) string {
	return strings.ReplaceAll(url.PathEscape(name), "+", "%2B")
}

func pathWithSlash(r *http.Request) string {
	url := r.URL.Path + "/"
	if q := r.URL.RawQuery; q != "" {
		url += "?" + q
	}
	return url
}

// diagnosticsEnabled is the opt-in gate for /metrics and /debug/pprof.
// Unset or anything other than 1/true/yes/on leaves the route unregistered.
func diagnosticsEnabled(key string) bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv(key)))
	return v == "1" || v == "true" || v == "yes" || v == "on"
}

// registerDiagnosticRoutes mounts /metrics and /debug/pprof only when the
// matching env is set. Both stay loopback-only even then: the process binds
// 0.0.0.0, and heap dumps / node topology must not be reachable from the
// network. Off by default (irl.4).
func registerDiagnosticRoutes(mux *http.ServeMux) {
	if diagnosticsEnabled("STARGATE_METRICS") {
		mux.Handle("/metrics", middleware.LoopbackOnly(promhttp.Handler()))
	}
	if diagnosticsEnabled("STARGATE_PPROF") {
		// pprof for runtime profiling (CPU, heap, goroutines). Use:
		//   go tool pprof http://localhost:PORT/debug/pprof/profile?seconds=30
		//   go tool pprof http://localhost:PORT/debug/pprof/heap
		mux.Handle("/debug/pprof/", middleware.LoopbackOnly(http.DefaultServeMux))
	}
}

type mirrorState struct {
	mu      sync.RWMutex
	uploads *ipfs.Mirror
	wishes  *ipfs.Mirror
	monitor *bitcoin.BlockMonitor
}

func (m *mirrorState) setBlockMonitor(bm *bitcoin.BlockMonitor) {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.monitor = bm
	m.mu.Unlock()
}

func (m *mirrorState) noteStegoFile(name string) {
	if m == nil {
		return
	}
	m.mu.RLock()
	bm := m.monitor
	m.mu.RUnlock()
	if bm != nil {
		bm.NoteStegoFile(name)
	}
}

func (m *mirrorState) Status() ipfs.MirrorStatus {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m == nil {
		return ipfs.MirrorStatus{Enabled: false}
	}
	return ipfs.MergeMirrorStatus(m.uploads, m.wishes)
}

func (m *mirrorState) UnpinPath(ctx context.Context, path string) error {
	m.mu.RLock()
	uploads := m.uploads
	wishes := m.wishes
	m.mu.RUnlock()
	var first error
	if uploads != nil {
		if err := uploads.UnpinPath(ctx, path); err != nil {
			first = err
		}
	}
	if wishes != nil {
		if err := wishes.UnpinPath(ctx, path); err != nil && first == nil {
			first = err
		}
	}
	return first
}

func (m *mirrorState) set(mirror *ipfs.Mirror, wish bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if wish {
		m.wishes = mirror
		return
	}
	m.uploads = mirror
}

func (m *mirrorState) startWithRetry(ctx context.Context, cfg ipfs.MirrorConfig, wish bool) {
	backoff := 5 * time.Second
	maxBackoff := 1 * time.Minute
	label := cfg.Topic
	if label == "" {
		if wish {
			label = "wishes"
		} else {
			label = "uploads"
		}
	}

	for {
		started, err := ipfs.StartMirror(ctx, cfg)
		if err == nil && started != nil {
			m.set(started, wish)
			log.Printf("IPFS mirror started after retry (topic=%s)", label)
			return
		}
		if err != nil {
			log.Printf("IPFS mirror startup failed (topic=%s, retrying in %s): %v", label, backoff, err)
		}

		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}

		if backoff < maxBackoff {
			backoff *= 2
			if backoff > maxBackoff {
				backoff = maxBackoff
			}
		}
	}
}

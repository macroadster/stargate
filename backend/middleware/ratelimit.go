package middleware

import (
	"encoding/json"
	"math"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Public rate limiting at the HTTP edge.
//
// Public, unauthenticated (and otherwise unthrottled) endpoints get per-IP
// token buckets with class-specific quotas:
//
//   - scan   : POST /bitcoin/v1/scan/* and /bitcoin/v1/extract (expensive; LLM-prefilled)
//   - stream : /mcp/chat/stream and /mcp/events (long-lived SSE; concurrency-capped)
//   - default: everything else
//
// Claim/submit/review mutations stay governed by ActionLimiter — that limiter
// is untouched and still applies. Health probes and diagnostics are exempt.
//
// Disable entirely with STARGATE_RATE_LIMIT=off|0|false|disabled.
// Overrides (comma-separated env vars, see LoadPublicRateLimiter):
//
//	STARGATE_RATE_LIMIT_DEFAULT_RPS / STARGATE_RATE_LIMIT_DEFAULT_BURST
//	STARGATE_RATE_LIMIT_SCAN_RPS    / STARGATE_RATE_LIMIT_SCAN_BURST
//	STARGATE_RATE_LIMIT_STREAM_RPS  / STARGATE_RATE_LIMIT_STREAM_BURST
//	STARGATE_RATE_LIMIT_STREAM_MAX  (max concurrent streams per IP)
//
// X-Forwarded-For is only honored when STARGATE_TRUST_PROXY=true is set;
// otherwise RemoteAddr is used so the header cannot be spoofed by clients.

const (
	rateClassDefault = "default"
	rateClassScan    = "scan"
	rateClassStream  = "stream"
)

type ratePolicy struct {
	RPS   float64
	Burst int
}

type streamPolicy struct {
	RPS          float64
	Burst        int
	MaxConcurrent int
}

type rateBucket struct {
	tokens     float64
	lastRefill time.Time
	policy     ratePolicy
}

// PublicRateLimiter is a per-IP, per-class token bucket with a concurrent
// stream cap. In-process only (same shape as ActionLimiter).
type PublicRateLimiter struct {
	mu      sync.Mutex
	now     func() time.Time
	def     ratePolicy
	scan    ratePolicy
	stream  streamPolicy
	buckets map[string]*rateBucket
	streams map[string]int
	checks  uint64
}

// PublicRateLimitConfig carries the three policies.
type PublicRateLimitConfig struct {
	Default ratePolicy
	Scan    ratePolicy
	Stream  streamPolicy
}

// DefaultPublicRateLimitConfig returns the shipped defaults: 20 rps / burst 60
// for public routes, 2 rps / burst 6 for scan endpoints, 10 rps / burst 20
// attempts with a 2-concurrent-stream cap for SSE endpoints.
func DefaultPublicRateLimitConfig() PublicRateLimitConfig {
	return PublicRateLimitConfig{
		Default: ratePolicy{RPS: 20, Burst: 60},
		Scan:    ratePolicy{RPS: 2, Burst: 6},
		Stream:  streamPolicy{RPS: 10, Burst: 20, MaxConcurrent: 2},
	}
}

// LoadPublicRateLimiter builds the limiter from env, or returns nil when
// rate limiting is disabled via STARGATE_RATE_LIMIT=off|0|false|disabled.
func LoadPublicRateLimiter() *PublicRateLimiter {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("STARGATE_RATE_LIMIT"))) {
	case "off", "0", "false", "disabled":
		return nil
	}
	cfg := DefaultPublicRateLimitConfig()
	if v := parsePositiveFloat(os.Getenv("STARGATE_RATE_LIMIT_DEFAULT_RPS")); v > 0 {
		cfg.Default.RPS = v
	}
	if v := parsePositiveInt(os.Getenv("STARGATE_RATE_LIMIT_DEFAULT_BURST")); v > 0 {
		cfg.Default.Burst = v
	}
	if v := parsePositiveFloat(os.Getenv("STARGATE_RATE_LIMIT_SCAN_RPS")); v > 0 {
		cfg.Scan.RPS = v
	}
	if v := parsePositiveInt(os.Getenv("STARGATE_RATE_LIMIT_SCAN_BURST")); v > 0 {
		cfg.Scan.Burst = v
	}
	if v := parsePositiveFloat(os.Getenv("STARGATE_RATE_LIMIT_STREAM_RPS")); v > 0 {
		cfg.Stream.RPS = v
	}
	if v := parsePositiveInt(os.Getenv("STARGATE_RATE_LIMIT_STREAM_BURST")); v > 0 {
		cfg.Stream.Burst = v
	}
	if v := parsePositiveInt(os.Getenv("STARGATE_RATE_LIMIT_STREAM_MAX")); v > 0 {
		cfg.Stream.MaxConcurrent = v
	}
	return NewPublicRateLimiter(cfg)
}

// NewPublicRateLimiter builds a limiter from an explicit config.
func NewPublicRateLimiter(cfg PublicRateLimitConfig) *PublicRateLimiter {
	def := cfg.Default
	if def.RPS <= 0 {
		def.RPS = 20
	}
	if def.Burst <= 0 {
		def.Burst = 60
	}
	scan := cfg.Scan
	if scan.RPS <= 0 {
		scan.RPS = 2
	}
	if scan.Burst <= 0 {
		scan.Burst = 6
	}
	stream := cfg.Stream
	if stream.RPS <= 0 {
		stream.RPS = 10
	}
	if stream.Burst <= 0 {
		stream.Burst = 20
	}
	if stream.MaxConcurrent <= 0 {
		stream.MaxConcurrent = 2
	}
	return &PublicRateLimiter{
		def:     def,
		scan:    scan,
		stream:  stream,
		buckets: make(map[string]*rateBucket),
		streams: make(map[string]int),
		now:     time.Now,
	}
}

func parsePositiveFloat(s string) float64 {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || v <= 0 {
		return 0
	}
	return v
}

func parsePositiveInt(s string) int {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	v, err := strconv.Atoi(s)
	if err != nil || v <= 0 {
		return 0
	}
	return v
}

// skipRateLimitPath reports whether the path is exempt from public limiting
// (health probes and loopback diagnostics).
func skipRateLimitPath(path string) bool {
	switch path {
	case "/api/health", "/bitcoin/v1/health", "/mcp/health":
		return true
	}
	if strings.HasPrefix(path, "/metrics") || strings.HasPrefix(path, "/debug/pprof/") {
		return true
	}
	return false
}

// rateClassFor picks the quota class for a request.
func rateClassFor(r *http.Request) string {
	path := strings.TrimSuffix(r.URL.Path, "/")
	if path == "" {
		path = "/"
	}
	if strings.HasPrefix(path, "/mcp/chat/stream") || strings.HasPrefix(path, "/mcp/events") {
		return rateClassStream
	}
	if r.Method == http.MethodPost && (path == "/bitcoin/v1/extract" || strings.HasPrefix(path, "/bitcoin/v1/scan/")) {
		return rateClassScan
	}
	return rateClassDefault
}

// clientIP derives the bucket identity for a request. X-Forwarded-For is
// only honored when STARGATE_TRUST_PROXY=true (set it when running behind a
// trusted ingress); otherwise RemoteAddr is used so a client cannot spoof it.
func clientIP(r *http.Request) string {
	if strings.EqualFold(strings.TrimSpace(os.Getenv("STARGATE_TRUST_PROXY")), "true") {
		if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
			if i := strings.IndexByte(xff, ','); i >= 0 {
				xff = strings.TrimSpace(xff[:i])
			}
			if ip := net.ParseIP(xff); ip != nil {
				return ip.String()
			}
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if ip := net.ParseIP(strings.TrimSpace(host)); ip != nil {
		return ip.String()
	}
	return strings.TrimSpace(host)
}

func (l *PublicRateLimiter) policyFor(class string) ratePolicy {
	switch class {
	case rateClassScan:
		return l.scan
	case rateClassStream:
		return ratePolicy{RPS: l.stream.RPS, Burst: l.stream.Burst}
	default:
		return l.def
	}
}

// allow consumes one token for key+class.
func (l *PublicRateLimiter) allow(key, class string) AllowResult {
	policy := l.policyFor(class)

	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.now()
	l.checks++
	if l.checks%256 == 0 {
		l.sweepLocked(now)
	}

	bk := key + ":" + class
	b := l.buckets[bk]
	if b == nil {
		b = &rateBucket{tokens: float64(policy.Burst), lastRefill: now, policy: policy}
		l.buckets[bk] = b
	}

	elapsed := now.Sub(b.lastRefill).Seconds()
	if elapsed > 0 {
		b.tokens += elapsed * b.policy.RPS
		if b.tokens > float64(b.policy.Burst) {
			b.tokens = float64(b.policy.Burst)
		}
		b.lastRefill = now
	}

	resetUnix := now.Add(time.Second).Unix()
	if b.tokens < float64(b.policy.Burst) && b.policy.RPS > 0 {
		secs := (float64(b.policy.Burst) - b.tokens) / b.policy.RPS
		resetUnix = now.Add(time.Duration(secs * float64(time.Second))).Unix()
	}

	if b.tokens >= 1 {
		b.tokens--
		return AllowResult{
			Allowed:   true,
			Limit:     b.policy.Burst,
			Remaining: int(math.Floor(b.tokens)),
			ResetUnix: resetUnix,
			Key:       key,
		}
	}

	retry := time.Second
	if b.policy.RPS > 0 {
		retry = time.Duration(math.Ceil((1-b.tokens)/b.policy.RPS) * float64(time.Second))
		if retry < time.Second {
			retry = time.Second
		}
	}
	return AllowResult{
		Allowed:    false,
		Limit:      b.policy.Burst,
		Remaining:  0,
		ResetUnix:  now.Add(retry).Unix(),
		RetryAfter: retry,
		Key:        key,
	}
}

// acquireStream returns false when the IP already has MaxConcurrent streams
// open. Caller must releaseStream on return.
func (l *PublicRateLimiter) acquireStream(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.streams[key] >= l.stream.MaxConcurrent {
		return false
	}
	l.streams[key]++
	return true
}

func (l *PublicRateLimiter) releaseStream(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.streams[key] <= 0 {
		return
	}
	l.streams[key]--
	if l.streams[key] == 0 {
		delete(l.streams, key)
	}
}

func (l *PublicRateLimiter) sweepLocked(now time.Time) {
	for k, b := range l.buckets {
		if now.Sub(b.lastRefill) > 10*time.Minute && b.tokens >= float64(b.policy.Burst) {
			delete(l.buckets, k)
		}
	}
}

// PublicRateLimit is the HTTP-edge public rate limit middleware. A nil
// limiter (STARGATE_RATE_LIMIT=off) passes everything through.
func PublicRateLimit(limiter *PublicRateLimiter) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		if limiter == nil {
			return next
		}
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// Preflights are cheap and must not be throttled; CORS headers are
			// set by the CORS middleware before this runs.
			if r.Method == http.MethodOptions {
				next.ServeHTTP(w, r)
				return
			}
			if skipRateLimitPath(r.URL.Path) {
				next.ServeHTTP(w, r)
				return
			}

			class := rateClassFor(r)
			key := clientIP(r)

			if class == rateClassStream {
				if !limiter.acquireStream(key) {
					writePublicRateLimitDeny(w, "Too many concurrent streams", 2*time.Second)
					return
				}
				defer limiter.releaseStream(key)
			}

			res := limiter.allow(key, class)
			WriteRateLimitHeaders(w, res)
			if !res.Allowed {
				writePublicRateLimitDeny(w, "Rate limit exceeded. Retry later.", res.RetryAfter)
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}

// writePublicRateLimitDeny emits the shared 429 shape (matches the rest of the
// binary) plus Retry-After.
func writePublicRateLimitDeny(w http.ResponseWriter, message string, retry time.Duration) {
	if retry < time.Second {
		retry = time.Second
	}
	w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(retry.Seconds()))))
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusTooManyRequests)
	json.NewEncoder(w).Encode(map[string]interface{}{
		"success": false,
		"error": map[string]interface{}{
			"error":   "rate_limited",
			"message": message,
			"code":    http.StatusTooManyRequests,
		},
	})
}

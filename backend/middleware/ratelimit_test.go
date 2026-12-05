package middleware

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func testConfig() PublicRateLimitConfig {
	return PublicRateLimitConfig{
		Default: ratePolicy{RPS: 0.01, Burst: 2},
		Scan:    ratePolicy{RPS: 0.01, Burst: 1},
		Stream:  streamPolicy{RPS: 0.01, Burst: 10, MaxConcurrent: 1},
	}
}

func okHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
}

func TestPublicRateLimitDefaultClassDeniesAfterBurst(t *testing.T) {
	limiter := NewPublicRateLimiter(testConfig())
	h := PublicRateLimit(limiter)(okHandler())

	// Burst of 2 allowed.
	for i := 0; i < 2; i++ {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/search?q=x", nil))
		if w.Code != http.StatusOK {
			t.Fatalf("request %d: status = %d, want 200", i, w.Code)
		}
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/search?q=x", nil))
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429", w.Code)
	}
	if w.Header().Get("Retry-After") == "" {
		t.Fatal("429 must set Retry-After")
	}
	if w.Header().Get("X-RateLimit-Limit") == "" {
		t.Fatal("429 must set X-RateLimit-Limit")
	}
	var body map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("429 body must be JSON: %v", err)
	}
	if body["success"] != false {
		t.Fatalf("429 body success = %v", body["success"])
	}
}

func TestPublicRateLimitScanClassStricter(t *testing.T) {
	limiter := NewPublicRateLimiter(testConfig())
	h := PublicRateLimit(limiter)(okHandler())

	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/bitcoin/v1/scan/image", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("first scan: %d", w.Code)
	}
	// Scan burst is 1; the next scan is denied even though the default bucket is looser.
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/bitcoin/v1/scan/image", nil))
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("second scan: %d, want 429", w.Code)
	}

	// /bitcoin/v1/extract is also in the scan class.
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/bitcoin/v1/extract", nil))
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("extract: %d, want 429", w.Code)
	}
}

func TestPublicRateLimitStreamConcurrencyCap(t *testing.T) {
	limiter := NewPublicRateLimiter(testConfig())

	release := make(chan struct{})
	h := PublicRateLimit(limiter)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-release // hold the stream open until the test releases it
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodGet, "/mcp/chat/stream?room=r&agent=a", nil)
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		done <- w
	}()

	// Give the first stream a moment to acquire the slot, then hit it again.
	time.Sleep(50 * time.Millisecond)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/mcp/chat/stream?room=r&agent=b", nil))
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("concurrent stream: %d, want 429", w.Code)
	}
	if !strings.Contains(w.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("concurrent stream 429 Content-Type = %q", w.Header().Get("Content-Type"))
	}

	close(release)
	<-done
	// After release, the slot is free again.
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/mcp/chat/stream?room=r&agent=c", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("stream after release: %d", w.Code)
	}
}

func TestPublicRateLimitSkipsHealthAndOptions(t *testing.T) {
	limiter := NewPublicRateLimiter(testConfig())
	h := PublicRateLimit(limiter)(okHandler())

	// Health probes never consume tokens.
	for i := 0; i < 5; i++ {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/health", nil))
		if w.Code != http.StatusOK {
			t.Fatalf("health %d: %d", i, w.Code)
		}
	}
	// OPTIONS preflights never consume tokens either.
	for i := 0; i < 5; i++ {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodOptions, "/api/search", nil))
		if w.Code != http.StatusOK {
			t.Fatalf("options %d: %d", i, w.Code)
		}
	}
}

func TestPublicRateLimitNilLimiterAllowsAll(t *testing.T) {
	h := PublicRateLimit(nil)(okHandler())
	for i := 0; i < 10; i++ {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/search", nil))
		if w.Code != http.StatusOK {
			t.Fatalf("request %d: %d", i, w.Code)
		}
	}
}

func TestLoadPublicRateLimiterDisabled(t *testing.T) {
	t.Setenv("STARGATE_RATE_LIMIT", "off")
	if LoadPublicRateLimiter() != nil {
		t.Fatal("STARGATE_RATE_LIMIT=off must disable the public limiter")
	}
	t.Setenv("STARGATE_RATE_LIMIT", "false")
	if LoadPublicRateLimiter() != nil {
		t.Fatal("STARGATE_RATE_LIMIT=false must disable the public limiter")
	}
}

func TestLoadPublicRateLimiterDefaultsAndEnv(t *testing.T) {
	t.Setenv("STARGATE_RATE_LIMIT", "")
	limiter := LoadPublicRateLimiter()
	if limiter == nil {
		t.Fatal("default limiter must be enabled")
	}
	if limiter.def.RPS != 20 || limiter.def.Burst != 60 {
		t.Fatalf("default policy = %+v", limiter.def)
	}
	if limiter.scan.RPS != 2 || limiter.scan.Burst != 6 {
		t.Fatalf("scan policy = %+v", limiter.scan)
	}
	if limiter.stream.MaxConcurrent != 2 {
		t.Fatalf("stream max concurrent = %d", limiter.stream.MaxConcurrent)
	}

	t.Setenv("STARGATE_RATE_LIMIT_SCAN_BURST", "9")
	t.Setenv("STARGATE_RATE_LIMIT_STREAM_MAX", "5")
	limiter = LoadPublicRateLimiter()
	if limiter.scan.Burst != 9 {
		t.Fatalf("scan burst env override = %d", limiter.scan.Burst)
	}
	if limiter.stream.MaxConcurrent != 5 {
		t.Fatalf("stream max env override = %d", limiter.stream.MaxConcurrent)
	}
}

func TestClientIPRemoteAddrAndTrustedProxy(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "203.0.113.7:5555"
	if got := clientIP(req); got != "203.0.113.7" {
		t.Fatalf("clientIP = %q, want remote addr", got)
	}

	// Untrusted X-Forwarded-For is ignored.
	req.Header.Set("X-Forwarded-For", "198.51.100.23")
	if got := clientIP(req); got != "203.0.113.7" {
		t.Fatalf("untrusted XFF must be ignored, got %q", got)
	}

	// Trusted proxy: first XFF entry wins.
	t.Setenv("STARGATE_TRUST_PROXY", "true")
	req.Header.Set("X-Forwarded-For", "198.51.100.23, 10.0.0.1")
	if got := clientIP(req); got != "198.51.100.23" {
		t.Fatalf("trusted XFF = %q, want first entry", got)
	}
}

package middleware

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func corsHeadersFor(t *testing.T, origin string, method string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, "/api/health", nil)
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	w := httptest.NewRecorder()
	CORS(okHandler()).ServeHTTP(w, req)
	return w
}

func TestCORSAllowedOriginEchoedWithCredentials(t *testing.T) {
	for _, origin := range []string{"https://starlight.local", "https://starlight-ai.freemyip.com", "http://localhost:3001"} {
		w := corsHeadersFor(t, origin, http.MethodGet)
		if got := w.Header().Get("Access-Control-Allow-Origin"); got != origin {
			t.Fatalf("origin %s: ACAO = %q, want echo", origin, got)
		}
		if got := w.Header().Get("Access-Control-Allow-Credentials"); got != "true" {
			t.Fatalf("origin %s: credentials = %q, want true", origin, got)
		}
		if got := w.Header().Get("Vary"); !strings.Contains(got, "Origin") {
			t.Fatalf("origin %s: Vary = %q, want Origin", origin, got)
		}
	}
}

func TestCORSDisallowedOriginGetsCredentialFreeWildcard(t *testing.T) {
	w := corsHeadersFor(t, "https://attacker.example", http.MethodGet)
	if got := w.Header().Get("Access-Control-Allow-Origin"); got != "*" {
		t.Fatalf("ACAO = %q, want *", got)
	}
	if got := w.Header().Get("Access-Control-Allow-Credentials"); got != "" {
		t.Fatalf("credentials must not be set for disallowed origins, got %q", got)
	}
	if got := w.Header().Get("Vary"); !strings.Contains(got, "Origin") {
		t.Fatalf("Vary = %q, want Origin", got)
	}
}

func TestCORSNoOriginGetsWildcardWithoutCredentials(t *testing.T) {
	w := corsHeadersFor(t, "", http.MethodGet)
	if got := w.Header().Get("Access-Control-Allow-Origin"); got != "*" {
		t.Fatalf("ACAO = %q, want *", got)
	}
	if got := w.Header().Get("Access-Control-Allow-Credentials"); got != "" {
		t.Fatalf("credentials must not be set without Origin, got %q", got)
	}
}

func TestCORSPreflight(t *testing.T) {
	// Allowed origin: echoed with credentials.
	w := corsHeadersFor(t, "https://starlight.local", http.MethodOptions)
	if got := w.Header().Get("Access-Control-Allow-Origin"); got != "https://starlight.local" {
		t.Fatalf("preflight ACAO = %q", got)
	}
	if got := w.Header().Get("Access-Control-Allow-Credentials"); got != "true" {
		t.Fatalf("preflight credentials = %q", got)
	}
	if w.Code != http.StatusOK {
		t.Fatalf("preflight status = %d", w.Code)
	}

	// Disallowed origin: no echo, no credentials.
	w = corsHeadersFor(t, "https://attacker.example", http.MethodOptions)
	if got := w.Header().Get("Access-Control-Allow-Origin"); got != "*" {
		t.Fatalf("preflight ACAO = %q, want *", got)
	}
	if got := w.Header().Get("Access-Control-Allow-Credentials"); got != "" {
		t.Fatalf("preflight credentials must not be set for disallowed origins, got %q", got)
	}
}

func TestCORSEnvOverrideExtendsAllowlist(t *testing.T) {
	t.Setenv("STARGATE_CORS_ORIGINS", "https://custom.example.com")
	w := corsHeadersFor(t, "https://custom.example.com", http.MethodGet)
	if got := w.Header().Get("Access-Control-Allow-Origin"); got != "https://custom.example.com" {
		t.Fatalf("ACAO = %q, want custom origin echoed", got)
	}
	if got := w.Header().Get("Access-Control-Allow-Credentials"); got != "true" {
		t.Fatalf("credentials = %q, want true", got)
	}
	// Defaults are preserved, not replaced.
	w = corsHeadersFor(t, "https://starlight.local", http.MethodGet)
	if got := w.Header().Get("Access-Control-Allow-Origin"); got != "https://starlight.local" {
		t.Fatalf("default origin must still be allowed: ACAO = %q", got)
	}
}

func TestNormalizeOriginRejectsGarbage(t *testing.T) {
	for _, bad := range []string{"", "   ", "attacker.example", "https://evil.example/path", "file:///etc/passwd", "javascript:alert(1)", "https://"} {
		if IsAllowedOrigin(bad) {
			t.Fatalf("%q must not be a valid origin", bad)
		}
	}
}

func TestSecurityHeadersCSPNeverEchoesOrigin(t *testing.T) {
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	for _, origin := range []string{"https://attacker.example", "https://evil.test", "https://starlight.local"} {
		req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
		req.Header.Set("Origin", origin)
		w := httptest.NewRecorder()
		SecurityHeaders(inner).ServeHTTP(w, req)
		csp := w.Header().Get("Content-Security-Policy")
		if !strings.Contains(csp, "connect-src") {
			t.Fatalf("CSP missing connect-src: %s", csp)
		}
		// The request origin must never be echoed into connect-src; the
		// allowlist is static.
		if origin != "https://starlight.local" && strings.Contains(csp, origin) {
			t.Fatalf("CSP must not echo %s: %s", origin, csp)
		}
	}

	// Trusted origins appear in connect-src.
	req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
	w := httptest.NewRecorder()
	SecurityHeaders(inner).ServeHTTP(w, req)
	csp := w.Header().Get("Content-Security-Policy")
	for _, o := range []string{"'self'", "https://starlight.local", "https://starlight-ai.freemyip.com"} {
		if !strings.Contains(csp, o) {
			t.Fatalf("CSP connect-src missing %s: %s", o, csp)
		}
	}
}

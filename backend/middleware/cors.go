package middleware

import (
	"net/http"
	"net/url"
	"os"
	"strings"
)

// defaultCORSOrigins are trusted origins that may be echoed back with
// Access-Control-Allow-Credentials. STARGATE_CORS_ORIGINS (comma-separated
// exact origins, e.g. "https://app.example.com,https://admin.example.com")
// is appended to this list — it extends, never replaces, the defaults so a
// custom deployment can never silently lose the dev/local origins.
var defaultCORSOrigins = []string{
	"http://localhost:3001",
	"http://127.0.0.1:3001",
	"https://starlight.local",
	"http://starlight.local",
	"https://starlight-ai.freemyip.com",
}

// normalizeOrigin validates and canonicalizes an origin. Returns "" when the
// value is not a bare http(s) origin (scheme://host[:port], no path/query).
func normalizeOrigin(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	s = strings.TrimSuffix(s, "/")
	u, err := url.Parse(s)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	if u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		return ""
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return ""
	}
	return scheme + "://" + strings.ToLower(u.Host)
}

// corsAllowlist returns the normalized trusted origin list (defaults plus
// STARGATE_CORS_ORIGINS).
func corsAllowlist() []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(defaultCORSOrigins)+2)
	add := func(o string) {
		o = normalizeOrigin(o)
		if o == "" || seen[o] {
			return
		}
		seen[o] = true
		out = append(out, o)
	}
	for _, o := range defaultCORSOrigins {
		add(o)
	}
	for _, o := range strings.Split(os.Getenv("STARGATE_CORS_ORIGINS"), ",") {
		add(o)
	}
	return out
}

// IsAllowedOrigin reports whether origin is in the trusted allowlist.
func IsAllowedOrigin(origin string) bool {
	o := normalizeOrigin(origin)
	if o == "" {
		return false
	}
	for _, a := range corsAllowlist() {
		if a == o {
			return true
		}
	}
	return false
}

// connectSrcList returns the CSP connect-src source list: 'self' plus every
// trusted origin. Used by SecurityHeaders — never echoes the request's Origin.
func connectSrcList() []string {
	parts := make([]string, 0, len(defaultCORSOrigins)+2)
	parts = append(parts, "'self'")
	for _, o := range corsAllowlist() {
		parts = append(parts, o)
	}
	return parts
}

// CORS middleware. Echoes Access-Control-Allow-Origin only for allowlisted
// origins and sets Access-Control-Allow-Credentials with it; every other
// origin gets a credential-free "*". Vary: Origin is always sent.
func CORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin != "" && IsAllowedOrigin(origin) {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Access-Control-Allow-Credentials", "true")
		} else {
			w.Header().Set("Access-Control-Allow-Origin", "*")
		}
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS, PATCH")
		w.Header().Set("Access-Control-Allow-Headers", "Accept, Content-Type, Content-Length, Accept-Encoding, Authorization, X-API-Key, X-Requested-With")
		w.Header().Add("Vary", "Origin")

		if r.Method == "OPTIONS" {
			w.WriteHeader(http.StatusOK)
			return
		}

		next.ServeHTTP(w, r)
	})
}

package handlers

import (
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestRequestOrigin(t *testing.T) {
	tests := []struct {
		name    string
		host    string
		tls     bool
		headers map[string]string
		want    string
	}{
		{
			name: "direct http request uses Host",
			host: "starlight.local",
			want: "http://starlight.local",
		},
		{
			name: "direct TLS request uses https",
			host: "starlight.local",
			tls:  true,
			want: "https://starlight.local",
		},
		{
			name: "proxy headers win over connection values",
			host: "10.0.0.5:3001",
			headers: map[string]string{
				"X-Forwarded-Proto": "https",
				"X-Forwarded-Host":  "starlight-ai.freemyip.com",
			},
			want: "https://starlight-ai.freemyip.com",
		},
		{
			name: "leftmost proxy header value wins",
			host: "backend:3001",
			headers: map[string]string{
				"X-Forwarded-Proto": "https, http",
				"X-Forwarded-Host":  "public.example, 10.0.0.1",
			},
			want: "https://public.example",
		},
		{
			name: "X-Original-Host fallback",
			host: "backend:3001",
			headers: map[string]string{
				"X-Forwarded-Proto": "https",
				"X-Original-Host":   "original.example",
			},
			want: "https://original.example",
		},
		{
			name: "RFC 7239 Forwarded header",
			host: "backend:3001",
			headers: map[string]string{
				"Forwarded": `for=192.0.2.1;proto=https;host="forwarded.example"`,
			},
			want: "https://forwarded.example",
		},
		{
			name: "invalid forwarded scheme falls back to TLS state",
			host: "backend:3001",
			tls:  true,
			headers: map[string]string{
				"X-Forwarded-Proto": "gopher",
			},
			want: "https://backend:3001",
		},
		{
			name: "unsanitizable proxy host yields no origin",
			host: "backend:3001",
			headers: map[string]string{
				"X-Forwarded-Host": "evil.example/<script>",
			},
			want: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "http://example.com/sitemap.xml", nil)
			r.Host = tt.host
			if tt.tls {
				r.TLS = &tls.ConnectionState{}
			}
			for k, v := range tt.headers {
				r.Header.Set(k, v)
			}
			if got := RequestOrigin(r); got != tt.want {
				t.Fatalf("RequestOrigin() = %q, want %q", got, tt.want)
			}
		})
	}

	if got := RequestOrigin(nil); got != "" {
		t.Fatalf("RequestOrigin(nil) = %q, want empty", got)
	}
}

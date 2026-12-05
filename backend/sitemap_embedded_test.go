package main

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"stargate-backend/handlers"
)

// The shipped crawler templates must keep absolute origins so the runtime
// rewrite has something to replace. This guards the actual embedded assets,
// not just synthetic fixtures.
func TestEmbeddedCrawlerFilesFollowRequestOrigin(t *testing.T) {
	frontendFS, err := fs.Sub(frontendAssets, "assets/frontend")
	if err != nil {
		t.Fatal(err)
	}
	h := handlers.NewSitemapHandler(frontendFS)

	tests := []struct {
		name   string
		handle http.HandlerFunc
		want   string
	}{
		{"sitemap.xml", h.HandleSitemap, "https://public.example/"},
		{"sitemap-index.xml", h.HandleSitemapIndex, "https://public.example/sitemap.xml"},
		{"robots.txt", h.HandleRobots, "Sitemap: https://public.example/sitemap.xml"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/"+tt.name, nil)
			r.Host = "backend:3001"
			r.Header.Set("X-Forwarded-Proto", "https")
			r.Header.Set("X-Forwarded-Host", "public.example")
			w := httptest.NewRecorder()
			tt.handle(w, r)
			if w.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200", w.Code)
			}
			body := w.Body.String()
			if !strings.Contains(body, tt.want) {
				t.Errorf("body missing %q:\n%s", tt.want, body)
			}
			for _, stale := range []string{"starlight.local", "starlight-ai.freemyip.com"} {
				if strings.Contains(body, stale) {
					t.Errorf("body still contains %q:\n%s", stale, body)
				}
			}
		})
	}
}

package handlers

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

const sitemapTemplate = `<?xml version="1.0" encoding="UTF-8"?>
<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">
  <url><loc>https://starlight.local/</loc></url>
  <url><loc>https://starlight.local/pending</loc></url>
  <url><loc>https://starlight-ai.freemyip.com/docs</loc></url>
</urlset>`

const sitemapIndexTemplate = `<?xml version="1.0" encoding="UTF-8"?>
<sitemapindex xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">
  <sitemap><loc>https://starlight-ai.freemyip.com/sitemap.xml</loc></sitemap>
</sitemapindex>`

const robotsTemplate = `# Sitemap location
Sitemap: https://starlight-ai.freemyip.com/sitemap.xml
`

func newTestSitemapHandler() *SitemapHandler {
	return NewSitemapHandler(fstest.MapFS{
		"sitemap.xml":       &fstest.MapFile{Data: []byte(sitemapTemplate)},
		"sitemap-index.xml": &fstest.MapFile{Data: []byte(sitemapIndexTemplate)},
		"robots.txt":        &fstest.MapFile{Data: []byte(robotsTemplate)},
	})
}

func TestSitemapHandlerRendersAccessingOrigin(t *testing.T) {
	h := newTestSitemapHandler()

	tests := []struct {
		name        string
		path        string
		host        string
		headers     map[string]string
		contentType string
		contains    []string
		absent      []string
	}{
		{
			name:        "sitemap via public tunnel",
			path:        "/sitemap.xml",
			host:        "10.0.0.5:3001",
			headers:     map[string]string{"X-Forwarded-Proto": "https", "X-Forwarded-Host": "starlight-ai.freemyip.com"},
			contentType: "application/xml; charset=utf-8",
			contains: []string{
				"<loc>https://starlight-ai.freemyip.com/</loc>",
				"<loc>https://starlight-ai.freemyip.com/pending</loc>",
				"<loc>https://starlight-ai.freemyip.com/docs</loc>",
			},
			absent: []string{"starlight.local", "10.0.0.5"},
		},
		{
			name:        "sitemap via k8s ingress",
			path:        "/sitemap.xml",
			host:        "starlight.local",
			headers:     map[string]string{"X-Forwarded-Proto": "https"},
			contentType: "application/xml; charset=utf-8",
			contains:    []string{"<loc>https://starlight.local/</loc>"},
			absent:      []string{"freemyip"},
		},
		{
			name:        "sitemap index follows request host",
			path:        "/sitemap-index.xml",
			host:        "starlight.local",
			contentType: "application/xml; charset=utf-8",
			contains:    []string{"<loc>http://starlight.local/sitemap.xml</loc>"},
			absent:      []string{"freemyip"},
		},
		{
			name:        "robots sitemap directive follows request host",
			path:        "/robots.txt",
			host:        "backend:3001",
			headers:     map[string]string{"X-Forwarded-Proto": "https", "X-Forwarded-Host": "starlight-ai.freemyip.com"},
			contentType: "text/plain; charset=utf-8",
			contains:    []string{"Sitemap: https://starlight-ai.freemyip.com/sitemap.xml"},
			absent:      []string{"https://starlight.local"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, tt.path, nil)
			r.Host = tt.host
			for k, v := range tt.headers {
				r.Header.Set(k, v)
			}
			w := httptest.NewRecorder()
			h.serve(w, r, strings.TrimPrefix(tt.path, "/"), tt.contentType, tt.path == "/robots.txt")

			body := w.Body.String()
			for _, want := range tt.contains {
				if !strings.Contains(body, want) {
					t.Errorf("body missing %q:\n%s", want, body)
				}
			}
			for _, absent := range tt.absent {
				if strings.Contains(body, absent) {
					t.Errorf("body still contains %q:\n%s", absent, body)
				}
			}
			if got := w.Header().Get("Content-Type"); got != tt.contentType {
				t.Errorf("Content-Type = %q, want %q", got, tt.contentType)
			}
			if got := w.Header().Get("Cache-Control"); got != "no-cache" {
				t.Errorf("Cache-Control = %q, want no-cache", got)
			}
			if !strings.Contains(w.Header().Get("Vary"), "X-Forwarded-Host") {
				t.Errorf("Vary = %q, want X-Forwarded-Host", w.Header().Get("Vary"))
			}
		})
	}
}

func TestSitemapHandlerExportedRoutes(t *testing.T) {
	h := newTestSitemapHandler()
	for _, tc := range []struct {
		name string
		fn   http.HandlerFunc
	}{
		{"sitemap.xml", h.HandleSitemap},
		{"sitemap-index.xml", h.HandleSitemapIndex},
		{"robots.txt", h.HandleRobots},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/"+tc.name, nil)
			r.Host = "starlight.local"
			w := httptest.NewRecorder()
			tc.fn(w, r)
			if w.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200", w.Code)
			}
			if w.Body.Len() == 0 {
				t.Fatal("empty body")
			}
		})
	}
}

func TestSitemapHandlerMethodAndMissingFile(t *testing.T) {
	h := newTestSitemapHandler()

	r := httptest.NewRequest(http.MethodPost, "/sitemap.xml", nil)
	w := httptest.NewRecorder()
	h.HandleSitemap(w, r)
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST status = %d, want 405", w.Code)
	}

	r = httptest.NewRequest(http.MethodGet, "/sitemap.xml", nil)
	w = httptest.NewRecorder()
	NewSitemapHandler(fstest.MapFS{}).HandleSitemap(w, r)
	if w.Code != http.StatusNotFound {
		t.Fatalf("missing file status = %d, want 404", w.Code)
	}
}

func TestSitemapHandlerHeadHasNoBody(t *testing.T) {
	h := newTestSitemapHandler()
	r := httptest.NewRequest(http.MethodHead, "/sitemap.xml", nil)
	r.Host = "starlight.local"
	w := httptest.NewRecorder()
	h.HandleSitemap(w, r)
	if w.Code != http.StatusOK || w.Body.Len() != 0 {
		t.Fatalf("HEAD status=%d body=%q, want 200 and empty body", w.Code, w.Body.String())
	}
}

func TestSitemapHandlerKeepsBuildOriginWhenNoHost(t *testing.T) {
	h := newTestSitemapHandler()
	r := httptest.NewRequest(http.MethodGet, "/sitemap.xml", nil)
	r.Host = ""
	w := httptest.NewRecorder()
	h.HandleSitemap(w, r)
	if body := w.Body.String(); !strings.Contains(body, "https://starlight.local/") {
		t.Fatalf("expected build-time origin to remain, got:\n%s", body)
	}
}

package handlers

import (
	"html"
	"io/fs"
	"net/http"
	"regexp"
)

// Crawler-facing files contain absolute URLs. The build-time copies ship with
// a placeholder origin (or one hostname from a previous deploy), so a single
// binary served under two hostnames advertises the wrong links. These handlers
// serve the embedded templates with their origins rewritten to the origin the
// client actually used to reach stargate.
type SitemapHandler struct {
	*BaseHandler
	frontendFS fs.FS
}

// Matches the origin portion of a <loc> in sitemap.xml / sitemap-index.xml,
// preserving whatever path follows it.
var sitemapLocPattern = regexp.MustCompile(`(<loc>)(https?://[^/<]+)([^<]*)(</loc>)`)

// Matches the Sitemap directive in robots.txt, preserving leading whitespace.
var robotsSitemapPattern = regexp.MustCompile(`(?m)^([ \t]*Sitemap:[ \t]*)https?://[^/<]+([^\s<]*)`)

func NewSitemapHandler(frontendFS fs.FS) *SitemapHandler {
	return &SitemapHandler{
		BaseHandler: NewBaseHandler(),
		frontendFS:  frontendFS,
	}
}

func (h *SitemapHandler) HandleSitemap(w http.ResponseWriter, r *http.Request) {
	h.serve(w, r, "sitemap.xml", "application/xml; charset=utf-8", false)
}

func (h *SitemapHandler) HandleSitemapIndex(w http.ResponseWriter, r *http.Request) {
	h.serve(w, r, "sitemap-index.xml", "application/xml; charset=utf-8", false)
}

func (h *SitemapHandler) HandleRobots(w http.ResponseWriter, r *http.Request) {
	h.serve(w, r, "robots.txt", "text/plain; charset=utf-8", true)
}

func (h *SitemapHandler) serve(w http.ResponseWriter, r *http.Request, name, contentType string, robots bool) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		h.sendError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	content, err := fs.ReadFile(h.frontendFS, name)
	if err != nil {
		http.NotFound(w, r)
		return
	}

	// Keep the build-time origin as a best-effort fallback for requests with
	// no determinable host (e.g. an internal caller without a Host header).
	if origin := RequestOrigin(r); origin != "" {
		escaped := html.EscapeString(origin)
		if robots {
			content = robotsSitemapPattern.ReplaceAllFunc(content, func(match []byte) []byte {
				groups := robotsSitemapPattern.FindSubmatch(match)
				return joinBytes(groups[1], []byte(escaped), groups[2])
			})
		} else {
			content = sitemapLocPattern.ReplaceAllFunc(content, func(match []byte) []byte {
				groups := sitemapLocPattern.FindSubmatch(match)
				return joinBytes(groups[1], []byte(escaped), groups[3], groups[4])
			})
		}
	}

	w.Header().Set("Content-Type", contentType)
	// The body depends on request headers, not just the path: caches must not
	// reuse a sitemap rendered for one hostname on another.
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Vary", "Host, Forwarded, X-Forwarded-Host, X-Forwarded-Proto, X-Original-Host")
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(content)
}

func joinBytes(parts ...[]byte) []byte {
	size := 0
	for _, part := range parts {
		size += len(part)
	}
	out := make([]byte, 0, size)
	for _, part := range parts {
		out = append(out, part...)
	}
	return out
}

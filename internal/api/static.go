package api

import (
	"bytes"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"time"
)

var zeroTime time.Time

// handleStatic serves the embedded SPA bundle with history-API fallback to
// index.html for client-side routes.
func (s *Server) handleStatic(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") || r.URL.Path == "/api" {
		writeError(w, http.StatusNotFound, "Not found.")
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		writeError(w, http.StatusMethodNotAllowed, "Method not allowed.")
		return
	}
	if s.deps.Web == nil {
		writeError(w, http.StatusNotFound, "The web interface is not available in this build.")
		return
	}
	clean := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	if clean == "" || clean == "." {
		clean = "index.html"
	}
	name := clean
	if info, err := fs.Stat(s.deps.Web, clean); err != nil || info.IsDir() {
		// Missing static assets are real 404s; extension-less paths are SPA
		// client routes and fall back to the app shell.
		if path.Ext(clean) != "" {
			http.NotFound(w, r)
			return
		}
		name = "index.html"
	}
	data, err := fs.ReadFile(s.deps.Web, name)
	if err != nil {
		writeError(w, http.StatusNotFound, "Not found.")
		return
	}
	if name == "index.html" {
		w.Header().Set("Cache-Control", "no-cache")
	} else {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	}
	http.ServeContent(w, r, name, zeroTime, bytes.NewReader(data))
}

// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package api

import (
	"io/fs"
	"net/http"
	"path"
	"strings"
)

const placeholder = `<!doctype html><meta charset="utf-8"><title>Firestorm RCON Commander</title>
<body><h1>Firestorm RCON Commander</h1>
<p>The UI is not built. Run <code>make build</code> (or <code>npm --prefix web run build</code>).</p>
<p>The API is available under <code>/api</code>.</p></body>`

// serveUI serves the embedded UI with a fallback to index.html for client routes.
func (s *Server) serveUI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	p := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	if p == "" {
		p = "index.html"
	}
	if s.d.UI != nil {
		if fi, err := fs.Stat(s.d.UI, p); err == nil && !fi.IsDir() {
			if strings.HasPrefix(p, "assets/") {
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			} else {
				w.Header().Set("Cache-Control", "no-cache")
			}
			if path.Ext(p) == ".webmanifest" {
				// Go's mime table has no entry for it; do not depend on the host's.
				w.Header().Set("Content-Type", "application/manifest+json")
			}
			http.ServeFileFS(w, r, s.d.UI, p)
			return
		}
		if path.Ext(p) == "" || p == "index.html" { // client-side route
			if _, err := fs.Stat(s.d.UI, "index.html"); err == nil {
				w.Header().Set("Cache-Control", "no-cache")
				http.ServeFileFS(w, r, s.d.UI, "index.html")
				return
			}
		} else {
			http.NotFound(w, r)
			return
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	w.Write([]byte(placeholder))
}

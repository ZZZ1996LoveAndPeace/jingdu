package webui

import (
	"bytes"
	"embed"
	"html"
	"io/fs"
	"net/http"
	"path"
	"strings"

	"reader-tool/internal/security"
)

//go:embed all:dist
var distFS embed.FS

// Handler returns an http.Handler serving the embedded Vite SPA with proper caching,
// <base href> injection (so deep paths like /read/:id resolve ./assets/ cleanly),
// and fnOS unified-gateway base-path meta injection (no inline scripts, CSP safe).
func Handler() http.Handler {
	sub, err := fs.Sub(distFS, "dist")
	if err != nil {
		return http.NotFoundHandler()
	}
	fileServer := http.FileServer(http.FS(sub))

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		clean := path.Clean("/" + r.URL.Path)
		if strings.HasPrefix(clean, "/api/") || clean == "/api" {
			http.NotFound(w, r)
			return
		}

		name := strings.TrimPrefix(clean, "/")
		if name == "" {
			name = "index.html"
		}
		if name != "index.html" {
			if f, err := sub.Open(name); err == nil {
				st, statErr := f.Stat()
				_ = f.Close()
				if statErr == nil && !st.IsDir() {
					if strings.HasPrefix(name, "assets/") {
						w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
					} else if name == "sw.js" || name == "manifest.webmanifest" {
						w.Header().Set("Cache-Control", "no-cache")
					}
					fileServer.ServeHTTP(w, r)
					return
				}
			}
		}

		raw, err := fs.ReadFile(sub, "index.html")
		if err != nil {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte("Web UI not built yet. Run: cd web && npm run build"))
			return
		}
		prefix := security.GatewayPrefixFrom(r.Context())
		var headInject string
		if prefix != "" {
			baseHref := prefix + "/"
			headInject = `<base href="` + html.EscapeString(baseHref) + `"><meta name="reader-base" content="` + html.EscapeString(prefix) + `">`
		} else {
			headInject = `<base href="/">`
		}
		if bytes.Contains(raw, []byte("<head>")) {
			raw = bytes.Replace(raw, []byte("<head>"), []byte("<head>"+headInject), 1)
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
		w.Header().Set("Pragma", "no-cache")
		_, _ = w.Write(raw)
	})
}

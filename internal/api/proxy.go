package api

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"reader-tool/internal/security"
)

func (s *Server) handleImageProxy(w http.ResponseWriter, r *http.Request) {
	rawURL := strings.TrimSpace(r.URL.Query().Get("url"))
	if rawURL == "" {
		writeError(w, http.StatusBadRequest, "url parameter required")
		return
	}
	s.serveProxiedImage(w, r, rawURL)
}

func (s *Server) serveProxiedImage(w http.ResponseWriter, r *http.Request, rawURL string) {
	u, err := security.ValidateURL(rawURL, s.cfg.AllowNonStandardPorts)
	if err != nil {
		writeError(w, http.StatusForbidden, "image url blocked: "+err.Error())
		return
	}

	sum := sha256.Sum256([]byte(u.String()))
	cacheKey := hex.EncodeToString(sum[:16])
	metaPath := filepath.Join(s.proxyCacheDir, cacheKey+".ct")
	dataPath := filepath.Join(s.proxyCacheDir, cacheKey+".bin")

	if data, err := os.ReadFile(dataPath); err == nil {
		if ctBytes, err2 := os.ReadFile(metaPath); err2 == nil {
			ct := strings.TrimSpace(string(ctBytes))
			if strings.HasPrefix(ct, "image/") && ct != "image/svg+xml" {
				w.Header().Set("Content-Type", ct)
				w.Header().Set("Cache-Control", "public, max-age=86400")
				_, _ = w.Write(data)
				return
			}
		}
	}

	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, u.String(), nil)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	req.Header.Set("User-Agent", "Mozilla/5.0")

	resp, data, err := security.Fetch(r.Context(), s.proxyClient, req, 5<<20)
	if err != nil {
		status := http.StatusBadGateway
		if errors.Is(err, security.ErrSSRFBlocked) {
			status = http.StatusForbidden
		}
		writeError(w, status, "fetch image failed: "+err.Error())
		return
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		writeError(w, http.StatusBadGateway, "upstream image request failed")
		return
	}

	ct := strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Type")))
	ct, _, _ = strings.Cut(ct, ";")
	if ct == "" {
		ct = http.DetectContentType(data)
		ct, _, _ = strings.Cut(strings.ToLower(ct), ";")
	}
	// Strictly block SVG to prevent active script XSS via image proxy.
	if !strings.HasPrefix(ct, "image/") || ct == "image/svg+xml" {
		writeError(w, http.StatusUnsupportedMediaType, "disallowed content type: "+ct)
		return
	}

	_ = os.WriteFile(dataPath, data, 0o644)
	_ = os.WriteFile(metaPath, []byte(ct), 0o644)

	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "public, max-age=86400")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

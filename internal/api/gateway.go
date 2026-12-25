package api

import (
	"net/http"
	"strings"

	"reader-tool/internal/config"
	"reader-tool/internal/security"
)

var trimIdentityHeaders = []string{"X-Trim-Userid", "X-Trim-Username", "X-Trim-Isadmin"}

// DirectHandler wraps TCP listeners to strip untrusted fnOS gateway identity headers.
func DirectHandler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, h := range trimIdentityHeaders {
			r.Header.Del(h)
		}
		next.ServeHTTP(w, r)
	})
}

// GatewayHandler wraps the fnOS unified-gateway Unix socket listener.
// It validates the registered prefix, redirects bare prefix GETs to prefix+"/"
// so relative ./assets/ resolve cleanly, strips the prefix, and marks trusted context.
func GatewayHandler(prefix string, next http.Handler) http.Handler {
	norm := config.NormalizeGatewayPrefix(prefix)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if norm == "" {
			next.ServeHTTP(w, r)
			return
		}
		p := r.URL.Path
		if p != norm && !strings.HasPrefix(p, norm+"/") {
			http.NotFound(w, r)
			return
		}
		if p == norm && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
			target := norm + "/"
			if r.URL.RawQuery != "" {
				target += "?" + r.URL.RawQuery
			}
			http.Redirect(w, r, target, http.StatusFound)
			return
		}

		gwCtx := security.WithGatewayContext(r.Context(), security.GatewayContext{
			Prefix:  norm,
			UserID:  r.Header.Get("X-Trim-Userid"),
			Name:    r.Header.Get("X-Trim-Username"),
			IsAdmin: strings.EqualFold(r.Header.Get("X-Trim-Isadmin"), "true"),
		})
		r2 := r.Clone(gwCtx)
		r2.URL.Path = strings.TrimPrefix(p, norm)
		if r2.URL.Path == "" {
			r2.URL.Path = "/"
		}
		r2.URL.RawPath = ""
		next.ServeHTTP(w, r2)
	})
}

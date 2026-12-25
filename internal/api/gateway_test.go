package api

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"reader-tool/internal/config"
	"reader-tool/internal/library"
	"reader-tool/internal/store"
)

func TestGatewayAndDirectHandlers(t *testing.T) {
	tmp := t.TempDir()
	libDir := filepath.Join(tmp, "library")
	dataDir := filepath.Join(tmp, "data")
	_ = os.MkdirAll(libDir, 0o755)
	createTinyEPUB(t, filepath.Join(libDir, "gw.epub"))

	st, err := store.Open(filepath.Join(dataDir, "reader.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	_, _ = st.EnsureLibraryRoot(t.Context(), "lib", libDir)

	cfg := config.Default()
	cfg.DataDir = dataDir
	cfg.GatewayPrefix = "/app/jingdu"
	sc := library.NewScanner(st, filepath.Join(dataDir, "covers"), nil)
	srv, err := NewServer(cfg, st, sc, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = sc.ScanAll(t.Context())

	gw := GatewayHandler("/app/jingdu", srv.Handler())

	// 1. Bare prefix redirects to trailing slash.
	rec := httptest.NewRecorder()
	gw.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/app/jingdu", nil))
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/app/jingdu/" {
		t.Fatalf("expected 302 -> /app/jingdu/, got %d loc=%q", rec.Code, rec.Header().Get("Location"))
	}

	// 2. Gateway health routes through prefix strip.
	rec = httptest.NewRecorder()
	gw.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/app/jingdu/api/health", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok":true`) {
		t.Fatalf("gateway health failed: %d %s", rec.Code, rec.Body.String())
	}

	// 3. Index and deep /read/:id routes inject <base href> and <meta name="reader-base">.
	rec = httptest.NewRecorder()
	gw.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/app/jingdu/", nil))
	if rec.Code != http.StatusOK ||
		!strings.Contains(rec.Body.String(), `<base href="/app/jingdu/">`) ||
		!strings.Contains(rec.Body.String(), `<meta name="reader-base" content="/app/jingdu">`) {
		t.Fatalf("expected base+reader-base injected on /, got %d %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	gw.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/app/jingdu/read/42", nil))
	if rec.Code != http.StatusOK ||
		!strings.Contains(rec.Body.String(), `<base href="/app/jingdu/">`) ||
		!strings.Contains(rec.Body.String(), `<meta name="reader-base" content="/app/jingdu">`) {
		t.Fatalf("expected base+reader-base injected on /read/42, got %d %s", rec.Code, rec.Body.String())
	}

	// Direct /read/42 injects <base href="/"> without reader-base meta.
	rec = httptest.NewRecorder()
	DirectHandler(srv.Handler()).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/read/42", nil))
	if rec.Code != http.StatusOK ||
		!strings.Contains(rec.Body.String(), `<base href="/">`) ||
		strings.Contains(rec.Body.String(), `name="reader-base"`) {
		t.Fatalf("expected direct /read/42 base href='/', got %d %s", rec.Code, rec.Body.String())
	}

	// 4. Trusted gateway PUT with Sec-Fetch-Site: same-origin passes even when Host differs from Origin.
	postReq := httptest.NewRequest(http.MethodPut, "/app/jingdu/api/settings", strings.NewReader(`{"theme":"sepia"}`))
	postReq.Host = "localhost"
	postReq.Header.Set("Origin", "https://nas.local:5666")
	postReq.Header.Set("Sec-Fetch-Site", "same-origin")
	rec = httptest.NewRecorder()
	gw.ServeHTTP(rec, postReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected trusted gateway same-origin POST to succeed, got %d %s", rec.Code, rec.Body.String())
	}

	// 5. Cross-site POST is STILL blocked on gateway.
	badReq := httptest.NewRequest(http.MethodPost, "/app/jingdu/api/settings", strings.NewReader(`{}`))
	badReq.Header.Set("Origin", "https://evil.example")
	badReq.Header.Set("Sec-Fetch-Site", "cross-site")
	rec = httptest.NewRecorder()
	gw.ServeHTTP(rec, badReq)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-site gateway POST, got %d", rec.Code)
	}

	// 6. DirectHandler strips X-Trim-* headers.
	var seenUser string
	dh := DirectHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenUser = r.Header.Get("X-Trim-Username")
		w.WriteHeader(http.StatusOK)
	}))
	spoof := httptest.NewRequest(http.MethodGet, "/api/health", nil)
	spoof.Header.Set("X-Trim-Username", "admin")
	dh.ServeHTTP(httptest.NewRecorder(), spoof)
	if seenUser != "" {
		t.Fatalf("expected X-Trim-Username stripped, got %q", seenUser)
	}

	// 7. Unknown prefix rejected.
	rec = httptest.NewRecorder()
	gw.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/other/api/health", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for wrong prefix, got %d", rec.Code)
	}

	// 8. EPUB image URLs include gateway prefix.
	books, _, _ := st.ListBooks(t.Context(), store.BookFilter{Format: "epub"})
	if len(books) == 1 {
		rec = httptest.NewRecorder()
		gw.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, fmt.Sprintf("/app/jingdu/api/books/%d/chapters/0", books[0].ID), nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("epub gateway chapter failed: %d", rec.Code)
		}
	}
}

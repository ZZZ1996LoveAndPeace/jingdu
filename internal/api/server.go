package api

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"reader-tool/internal/config"
	"reader-tool/internal/library"
	"reader-tool/internal/security"
	"reader-tool/internal/source"
	"reader-tool/internal/store"
	"reader-tool/internal/webui"
)

// Server bundles HTTP routes, middlewares, storage, scanner, and book source engine.
type Server struct {
	cfg          config.Config
	store        *store.Store
	scanner      *library.Scanner
	sourceEngine *source.Engine
	proxyClient  *http.Client
	cfVerifier   *security.CFAccessVerifier
	logger       *slog.Logger

	coversDir     string
	fontsDir      string
	proxyCacheDir string
}

// NewServer constructs a fully wired API + SPA server.
func NewServer(cfg config.Config, st *store.Store, sc *library.Scanner, eng *source.Engine, logger *slog.Logger) (*Server, error) {
	if logger == nil {
		logger = slog.Default()
	}
	coversDir := filepath.Join(cfg.DataDir, "covers")
	fontsDir := filepath.Join(cfg.DataDir, "fonts")
	proxyCacheDir := filepath.Join(cfg.DataDir, "proxy-cache")
	for _, d := range []string{cfg.DataDir, coversDir, fontsDir, proxyCacheDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return nil, err
		}
	}
	if eng == nil {
		eng = source.NewEngine(cfg.AllowNonStandardPorts, cfg.MaxHTMLBytes)
	}
	var verifier *security.CFAccessVerifier
	if cfg.CFAccessTeam != "" && cfg.CFAccessAud != "" {
		verifier = security.NewCFAccessVerifier(cfg.CFAccessTeam, cfg.CFAccessAud, nil)
	}
	return &Server{
		cfg:          cfg,
		store:        st,
		scanner:      sc,
		sourceEngine: eng,
		proxyClient: security.SafeHTTPClient(security.Options{
			AllowNonStandardPorts: cfg.AllowNonStandardPorts,
			DialTimeout:           5 * time.Second,
			RequestTimeout:        12 * time.Second,
			MaxRedirects:          5,
		}),
		cfVerifier:    verifier,
		logger:        logger,
		coversDir:     coversDir,
		fontsDir:      fontsDir,
		proxyCacheDir: proxyCacheDir,
	}, nil
}

// SetCFAccessVerifier overrides the verifier (used in integration tests).
func (s *Server) SetCFAccessVerifier(v *security.CFAccessVerifier) {
	s.cfVerifier = v
}

// Handler returns the root http.Handler with all middlewares registered.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	// Health & Settings & Stats.
	mux.HandleFunc("GET /api/health", s.handleHealth)
	mux.HandleFunc("GET /api/settings", s.handleGetSettings)
	mux.HandleFunc("PUT /api/settings", s.handlePutSettings)
	mux.HandleFunc("GET /api/stats", s.handleGetStats)
	mux.HandleFunc("POST /api/stats/heartbeat", s.handleStatsHeartbeat)

	// Libraries & Scanning.
	mux.HandleFunc("GET /api/libraries", s.handleListLibraries)
	mux.HandleFunc("POST /api/libraries", s.handleAddLibrary)
	mux.HandleFunc("DELETE /api/libraries/{id}", s.handleDeleteLibrary)
	mux.HandleFunc("POST /api/libraries/scan", s.handleTriggerScan)
	mux.HandleFunc("GET /api/libraries/scan/status", s.handleScanStatus)

	// Books & Search.
	mux.HandleFunc("GET /api/books", s.handleListBooks)
	mux.HandleFunc("GET /api/books/{id}", s.handleGetBook)
	mux.HandleFunc("PATCH /api/books/{id}", s.handlePatchBook)
	mux.HandleFunc("DELETE /api/books/{id}", s.handleDeleteBook)
	mux.HandleFunc("POST /api/books/cleanup-missing", s.handleCleanupMissing)
	mux.HandleFunc("POST /api/books/cleanup-trial", s.handleCleanupTrialOnline)
	mux.HandleFunc("GET /api/books/{id}/cover", s.handleBookCover)
	mux.HandleFunc("GET /api/books/{id}/chapters", s.handleListChapters)
	mux.HandleFunc("GET /api/books/{id}/chapters/{idx}", s.handleGetChapter)
	mux.HandleFunc("GET /api/books/{id}/epub/asset/{path...}", s.handleEPUBAsset)
	mux.HandleFunc("PUT /api/books/{id}/encoding", s.handleOverrideEncoding)
	mux.HandleFunc("PUT /api/books/{id}/chapter-rule", s.handleOverrideChapterRule)
	mux.HandleFunc("GET /api/books/{id}/search", s.handleSearchInBook)
	mux.HandleFunc("GET /api/search", s.handleGlobalSearch)

	// Progress & Bookmarks.
	mux.HandleFunc("GET /api/books/{id}/progress", s.handleGetProgress)
	mux.HandleFunc("PUT /api/books/{id}/progress", s.handlePutProgress)
	mux.HandleFunc("POST /api/books/{id}/progress/beacon", s.handleProgressBeacon)
	mux.HandleFunc("GET /api/books/{id}/bookmarks", s.handleListBookmarks)
	mux.HandleFunc("POST /api/books/{id}/bookmarks", s.handleAddBookmark)
	mux.HandleFunc("DELETE /api/books/{id}/bookmarks/{bmId}", s.handleDeleteBookmark)

	// Custom Fonts.
	mux.HandleFunc("GET /api/fonts", s.handleListFonts)
	mux.HandleFunc("POST /api/fonts", s.handleUploadFont)
	mux.HandleFunc("GET /api/fonts/{id}/file", s.handleServeFont)
	mux.HandleFunc("DELETE /api/fonts/{id}", s.handleDeleteFont)

	// Book Sources & Purify Rules (P1 Route C).
	mux.HandleFunc("GET /api/sources", s.handleListSources)
	mux.HandleFunc("POST /api/sources/import", s.handleImportSources)
	mux.HandleFunc("POST /api/sources/reanalyze", s.handleReanalyzeSources)
	mux.HandleFunc("POST /api/sources/enable-supported", s.handleEnableSupportedSources)
	mux.HandleFunc("GET /api/sources/export", s.handleExportSources)
	mux.HandleFunc("PATCH /api/sources/{id}", s.handlePatchSource)
	mux.HandleFunc("DELETE /api/sources/{id}", s.handleDeleteSource)
	mux.HandleFunc("POST /api/sources/{id}/test", s.handleTestSource)
	mux.HandleFunc("GET /api/sources/search", s.handleSearchSources)
	mux.HandleFunc("GET /api/sources/search/stream", s.handleSearchSourcesStream)
	mux.HandleFunc("POST /api/sources/books/add", s.handleAddOnlineBook)
	mux.HandleFunc("POST /api/books/{id}/refresh-toc", s.handleRefreshTOC)
	mux.HandleFunc("GET /api/books/{id}/switch-sources", s.handleSwitchSourcesSearch)
	mux.HandleFunc("POST /api/books/{id}/switch-source", s.handleSwitchSourceApply)

	mux.HandleFunc("GET /api/purify-rules", s.handleListPurifyRules)
	mux.HandleFunc("POST /api/purify-rules", s.handleAddPurifyRule)
	mux.HandleFunc("POST /api/purify-rules/import", s.handleImportPurifyRules)
	mux.HandleFunc("PUT /api/purify-rules/{id}", s.handleUpdatePurifyRule)
	mux.HandleFunc("DELETE /api/purify-rules/{id}", s.handleDeletePurifyRule)

	// SSRF-safe image proxy.
	mux.HandleFunc("GET /api/proxy/image", s.handleImageProxy)

	// Embedded SPA fallback.
	mux.Handle("/", webui.Handler())

	var h http.Handler = mux
	h = gzipMiddleware(h)
	h = security.CSRFGuard(h)
	if s.cfVerifier != nil {
		h = s.cfVerifier.Middleware(h)
	}
	h = security.SecurityHeaders(h)
	h = s.recoverMiddleware(h)
	return h
}

func (s *Server) recoverMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				s.logger.Error("http panic recovered", "path", r.URL.Path, "panic", rec)
				writeError(w, http.StatusInternalServerError, "internal server error")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	if err := s.store.Ping(r.Context()); err != nil {
		writeError(w, http.StatusServiceUnavailable, "database unavailable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"app":      "reader-tool",
		"time":     time.Now().UnixMilli(),
		"cf_auth":  s.cfVerifier != nil,
		"scanning": s.scanner.Status().Running,
	})
}

func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{"error": msg})
}

func readJSON(w http.ResponseWriter, r *http.Request, dst any, maxBytes int64) error {
	if maxBytes <= 0 {
		maxBytes = 2 << 20
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(dst); err != nil {
		return err
	}
	return nil
}

func parseID(r *http.Request, name string) (int64, error) {
	raw := strings.TrimSpace(r.PathValue(name))
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		return 0, errors.New("invalid id")
	}
	return id, nil
}

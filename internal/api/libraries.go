package api

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"reader-tool/internal/store"
)

func (s *Server) handleListLibraries(w http.ResponseWriter, r *http.Request) {
	roots, err := s.store.ListLibraryRoots(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"libraries": roots,
		"scan":      s.scanner.Status(),
	})
}

func (s *Server) handleAddLibrary(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
		Path string `json:"path"`
	}
	if err := readJSON(w, r, &req, 64<<10); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	p := strings.TrimSpace(req.Path)
	if p == "" {
		writeError(w, http.StatusBadRequest, "path is required")
		return
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid path")
		return
	}
	st, err := os.Stat(abs)
	if err != nil || !st.IsDir() {
		writeError(w, http.StatusBadRequest, "directory does not exist or is not accessible")
		return
	}
	root, err := s.store.EnsureLibraryRoot(r.Context(), strings.TrimSpace(req.Name), abs)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, root)
}

func (s *Server) handleDeleteLibrary(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid library id")
		return
	}
	if err := s.store.DeleteLibraryRoot(r.Context(), id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "library not found")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleTriggerScan(w http.ResponseWriter, r *http.Request) {
	if s.scanner.Status().Running {
		writeJSON(w, http.StatusAccepted, s.scanner.Status())
		return
	}
	syncMode := r.URL.Query().Get("sync") == "1" || r.URL.Query().Get("sync") == "true"
	if syncMode {
		st, err := s.scanner.ScanAll(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, st)
		return
	}
	go func() {
		_, _ = s.scanner.ScanAll(context.Background())
	}()
	writeJSON(w, http.StatusAccepted, map[string]any{
		"running": true,
		"message": "scan started",
	})
}

func (s *Server) handleScanStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.scanner.Status())
}

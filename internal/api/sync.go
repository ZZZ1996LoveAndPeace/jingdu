package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"reader-tool/internal/store"
)

const readerSettingsKey = "reader_settings"

var defaultReaderSettings = map[string]any{
	"theme":             "sepia",
	"fontFamily":        "system",
	"fontSize":          18,
	"lineHeight":        1.85,
	"paragraphSpacing":  1.0,
	"marginX":           24,
	"maxWidth":          760,
	"readingMode":       "scroll",
	"epubOverrideStyle": true,
}

func (s *Server) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	val, ts, err := s.store.GetSetting(r.Context(), readerSettingsKey)
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusOK, map[string]any{
			"settings":   defaultReaderSettings,
			"updated_at": 0,
		})
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(val), &parsed); err != nil {
		parsed = defaultReaderSettings
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"settings":   parsed,
		"updated_at": ts,
	})
}

func (s *Server) handlePutSettings(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	if err := readJSON(w, r, &body, 64<<10); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	// Accept either {"settings": {...}} or flat object.
	payload := body
	if nested, ok := body["settings"].(map[string]any); ok {
		payload = nested
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		writeError(w, http.StatusBadRequest, "cannot encode settings")
		return
	}
	ts, err := s.store.SetSetting(r.Context(), readerSettingsKey, string(raw))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"settings":   payload,
		"updated_at": ts,
	})
}

func (s *Server) handleGetProgress(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid book id")
		return
	}
	p, err := s.store.GetProgress(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, p)
}

func (s *Server) handlePutProgress(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid book id")
		return
	}
	var p store.ReadingProgress
	if err := readJSON(w, r, &p, 32<<10); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	p.BookID = id
	saved, updated, err := s.store.SaveProgress(r.Context(), p)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"progress": saved,
		"updated":  updated,
	})
}

func (s *Server) handleProgressBeacon(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid book id")
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 32<<10))
	if err != nil {
		writeError(w, http.StatusBadRequest, "read failed")
		return
	}
	var p store.ReadingProgress
	if err := json.Unmarshal(raw, &p); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	p.BookID = id
	if _, _, err := s.store.SaveProgress(r.Context(), p); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleListBookmarks(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid book id")
		return
	}
	list, err := s.store.ListBookmarks(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"bookmarks": list})
}

func (s *Server) handleAddBookmark(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid book id")
		return
	}
	var req store.Bookmark
	if err := readJSON(w, r, &req, 64<<10); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	req.BookID = id
	if req.Excerpt == "" {
		req.Excerpt = "书签"
	}
	bm, err := s.store.AddBookmark(r.Context(), req)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, bm)
}

func (s *Server) handleDeleteBookmark(w http.ResponseWriter, r *http.Request) {
	bookID, err := parseID(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid book id")
		return
	}
	bmID, err := parseID(r, "bmId")
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid bookmark id")
		return
	}
	if err := s.store.DeleteBookmark(r.Context(), bookID, bmID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "bookmark not found")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleGetStats(w http.ResponseWriter, r *http.Request) {
	days, total, err := s.store.ListReadingStats(r.Context(), 30)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	today := time.Now().Format("2006-01-02")
	var todaySec, weekSec int64
	weekCut := time.Now().AddDate(0, 0, -6).Format("2006-01-02")
	for _, d := range days {
		if d.Day == today {
			todaySec += d.Seconds
		}
		if d.Day >= weekCut {
			weekSec += d.Seconds
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"today_seconds": todaySec,
		"week_seconds":  weekSec,
		"total_seconds": total,
		"days":          days,
	})
}

func (s *Server) handleStatsHeartbeat(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Seconds int64 `json:"seconds"`
	}
	if err := readJSON(w, r, &req, 4<<10); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if req.Seconds <= 0 {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}
	if req.Seconds > 120 {
		req.Seconds = 120
	}
	day := time.Now().Format("2006-01-02")
	if err := s.store.AddReadingSeconds(r.Context(), day, req.Seconds); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

package api

import (
	"errors"
	"net/http"
	"os"
	"strconv"
	"strings"

	"reader-tool/internal/parser/epub"
	"reader-tool/internal/parser/txt"
	"reader-tool/internal/store"
)

func (s *Server) handleListBooks(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	filter := store.BookFilter{
		Kind:   strings.TrimSpace(q.Get("kind")),
		Format: strings.TrimSpace(q.Get("format")),
		Query:  strings.TrimSpace(q.Get("q")),
		Sort:   strings.TrimSpace(q.Get("sort")),
	}
	if v := q.Get("in_shelf"); v == "1" || v == "true" {
		b := true
		filter.InShelf = &b
	} else if v == "0" || v == "false" {
		b := false
		filter.InShelf = &b
	}
	if v := q.Get("missing"); v == "1" || v == "true" {
		b := true
		filter.Missing = &b
	} else if v == "0" || v == "false" {
		b := false
		filter.Missing = &b
	}
	if v := q.Get("read"); v == "1" || v == "true" {
		filter.ReadOnly = true
	}
	if v := q.Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			filter.Limit = n
		}
	}
	if v := q.Get("offset"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			filter.Offset = n
		}
	}

	books, total, err := s.store.ListBooks(r.Context(), filter)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"books": books,
		"total": total,
	})
}

func (s *Server) handleGetBook(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid book id")
		return
	}
	book, err := s.store.GetBook(r.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "book not found")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	prog, _ := s.store.GetProgress(r.Context(), id)
	writeJSON(w, http.StatusOK, map[string]any{
		"book":     book,
		"progress": prog,
	})
}

func (s *Server) handlePatchBook(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid book id")
		return
	}
	var req struct {
		Title   *string `json:"title"`
		Author  *string `json:"author"`
		Intro   *string `json:"intro"`
		InShelf *bool   `json:"in_shelf"`
	}
	if err := readJSON(w, r, &req, 64<<10); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if err := s.store.UpdateBookMeta(r.Context(), id, req.Title, req.Author, req.Intro, req.InShelf); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "book not found")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	book, err := s.store.GetBook(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, book)
}

func (s *Server) handleDeleteBook(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid book id")
		return
	}
	if err := s.store.DeleteBook(r.Context(), id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "book not found")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleCleanupMissing(w http.ResponseWriter, r *http.Request) {
	n, err := s.store.CleanupMissingBooks(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": n})
}

func (s *Server) handleCleanupTrialOnline(w http.ResponseWriter, r *http.Request) {
	n, err := s.store.CleanupTrialOnlineBooks(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": n})
}

func (s *Server) handleBookCover(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid book id")
		return
	}
	book, err := s.store.GetBook(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusNotFound, "book not found")
		return
	}
	if book.CoverPath != "" {
		if _, statErr := os.Stat(book.CoverPath); statErr == nil {
			w.Header().Set("Cache-Control", "public, max-age=86400")
			http.ServeFile(w, r, book.CoverPath)
			return
		}
	}
	if book.CoverURL != "" {
		// Delegate online cover strictly through SSRF-safe image proxy.
		s.serveProxiedImage(w, r, book.CoverURL)
		return
	}
	http.NotFound(w, r)
}

func (s *Server) handleGlobalSearch(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		writeJSON(w, http.StatusOK, map[string]any{"books": []store.Book{}, "in_book_hits": []any{}})
		return
	}
	books, _, err := s.store.ListBooks(r.Context(), store.BookFilter{Query: q, Limit: 50})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	type globalHit struct {
		BookID         int64  `json:"book_id"`
		BookTitle      string `json:"book_title"`
		Format         string `json:"format"`
		ChapterIndex   int    `json:"chapter_index"`
		ChapterTitle   string `json:"chapter_title"`
		ParagraphIndex int    `json:"paragraph_index"`
		Snippet        string `json:"snippet"`
	}
	hits := make([]globalHit, 0)
	if r.URL.Query().Get("content") == "1" {
		allLocal, _, _ := s.store.ListBooks(r.Context(), store.BookFilter{Kind: "local", Limit: 60})
		for _, b := range allLocal {
			if b.Missing || len(hits) >= 40 {
				continue
			}
			bhits, err := s.searchInsideBook(r, b, q, 5)
			if err != nil {
				continue
			}
			for _, h := range bhits {
				hits = append(hits, globalHit{
					BookID:         b.ID,
					BookTitle:      b.Title,
					Format:         b.Format,
					ChapterIndex:   h.ChapterIndex,
					ChapterTitle:   h.ChapterTitle,
					ParagraphIndex: h.ParagraphIndex,
					Snippet:        h.Snippet,
				})
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"books":        books,
		"in_book_hits": hits,
	})
}

func (s *Server) searchInsideBook(r *http.Request, book store.Book, q string, limit int) ([]txt.SearchHit, error) {
	if limit <= 0 {
		limit = 50
	}
	chapters, err := s.store.ListChapters(r.Context(), book.ID)
	if err != nil {
		return nil, err
	}
	if book.Kind == "online" {
		ql := strings.ToLower(q)
		hits := make([]txt.SearchHit, 0)
		for _, ch := range chapters {
			if strings.Contains(strings.ToLower(ch.Title), ql) {
				hits = append(hits, txt.SearchHit{ChapterIndex: ch.Idx, ChapterTitle: ch.Title, Snippet: ch.Title})
				if len(hits) >= limit {
					break
				}
			}
		}
		return hits, nil
	}
	absPath, err := s.scanner.BookAbsPath(r.Context(), book)
	if err != nil {
		return nil, err
	}
	if book.Format == "txt" {
		metas := make([]txt.ChapterMeta, len(chapters))
		for i, c := range chapters {
			metas[i] = txt.ChapterMeta{Title: c.Title, Depth: c.Depth, StartOffset: c.StartOffset, EndOffset: c.EndOffset}
		}
		return txt.SearchInFile(absPath, book.Encoding, metas, q, limit)
	}
	if book.Format == "epub" {
		metas := make([]epub.ChapterMeta, len(chapters))
		for i, c := range chapters {
			metas[i] = epub.ChapterMeta{Title: c.Title, Depth: c.Depth, Href: c.Href, Fragment: c.Fragment}
		}
		ehits, err := epub.SearchInEPUB(absPath, metas, q, limit)
		if err != nil {
			return nil, err
		}
		out := make([]txt.SearchHit, len(ehits))
		for i, h := range ehits {
			out[i] = txt.SearchHit{
				ChapterIndex:   h.ChapterIndex,
				ChapterTitle:   h.ChapterTitle,
				ParagraphIndex: h.ParagraphIndex,
				Snippet:        h.Snippet,
			}
		}
		return out, nil
	}
	return []txt.SearchHit{}, nil
}

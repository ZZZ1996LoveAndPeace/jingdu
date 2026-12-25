package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"reader-tool/internal/parser/epub"
	"reader-tool/internal/parser/txt"
	"reader-tool/internal/security"
	"reader-tool/internal/source"
	"reader-tool/internal/store"
)

func (s *Server) handleListChapters(w http.ResponseWriter, r *http.Request) {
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
	chapters, err := s.store.ListChapters(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"book":     book,
		"chapters": chapters,
	})
}

func (s *Server) handleGetChapter(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid book id")
		return
	}
	idx, err := strconv.Atoi(r.PathValue("idx"))
	if err != nil || idx < 0 {
		writeError(w, http.StatusBadRequest, "invalid chapter index")
		return
	}
	book, err := s.store.GetBook(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusNotFound, "book not found")
		return
	}
	ch, err := s.store.GetChapter(r.Context(), id, idx)
	if err != nil {
		writeError(w, http.StatusNotFound, "chapter not found")
		return
	}

	purifyDB, _ := s.store.ListPurifyRules(r.Context(), true)
	purifyInputs := toPurifyInputs(purifyDB)
	title := source.ApplyPurify(ch.Title, purifyInputs, true)

	switch {
	case book.Kind == "local" && book.Format == "txt":
		absPath, err := s.scanner.BookAbsPath(r.Context(), book)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		paras, err := txt.ReadChapter(absPath, book.Encoding, ch.StartOffset, ch.EndOffset)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "read chapter failed: "+err.Error())
			return
		}
		for i := range paras {
			paras[i] = source.ApplyPurify(paras[i], purifyInputs, false)
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"book_id":        book.ID,
			"format":         "txt",
			"chapter_index":  ch.Idx,
			"chapter_count":  book.ChapterCount,
			"title":          title,
			"encoding":       book.Encoding,
			"paragraphs":     paras,
		})

	case book.Kind == "local" && book.Format == "epub":
		absPath, err := s.scanner.BookAbsPath(r.Context(), book)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		htmlOut, _, err := epub.ReadChapterHTMLWithPrefix(absPath, ch.Href, book.ID, security.GatewayPrefixFrom(r.Context()))
		if err != nil {
			writeError(w, http.StatusInternalServerError, "read epub chapter failed: "+err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"book_id":       book.ID,
			"format":        "epub",
			"chapter_index": ch.Idx,
			"chapter_count": book.ChapterCount,
			"title":         title,
			"href":          ch.Href,
			"fragment":      ch.Fragment,
			"html":          htmlOut,
		})

	case book.Kind == "online":
		forceRefresh := r.URL.Query().Get("refresh") == "1"
		if !forceRefresh && ch.CachedContent != nil && *ch.CachedContent != "" {
			var paras []string
			if err := json.Unmarshal([]byte(*ch.CachedContent), &paras); err == nil && len(paras) > 0 {
				writeJSON(w, http.StatusOK, map[string]any{
					"book_id":       book.ID,
					"format":        "online",
					"chapter_index": ch.Idx,
					"chapter_count": book.ChapterCount,
					"title":         title,
					"paragraphs":    paras,
					"cached":        true,
				})
				return
			}
		}
		if book.SourceID == nil {
			writeError(w, http.StatusBadRequest, "book has no source assigned")
			return
		}
		srcRec, err := s.store.GetBookSource(r.Context(), *book.SourceID)
		if err != nil {
			writeError(w, http.StatusNotFound, "book source not found")
			return
		}
		var bs source.BookSource
		if err := json.Unmarshal([]byte(srcRec.RawJSON), &bs); err != nil {
			writeError(w, http.StatusInternalServerError, "invalid stored source json")
			return
		}
		paras, err := s.sourceEngine.GetContent(r.Context(), bs, ch.URL, purifyInputs)
		if err != nil {
			writeError(w, http.StatusBadGateway, "fetch chapter failed: "+err.Error())
			return
		}
		if encoded, err := json.Marshal(paras); err == nil {
			_ = s.store.CacheChapterContent(r.Context(), book.ID, ch.Idx, string(encoded))
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"book_id":       book.ID,
			"format":        "online",
			"chapter_index": ch.Idx,
			"chapter_count": book.ChapterCount,
			"title":         title,
			"paragraphs":    paras,
			"cached":        false,
		})

	default:
		writeError(w, http.StatusBadRequest, "unsupported book format")
	}
}

func (s *Server) handleEPUBAsset(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid book id")
		return
	}
	assetPath := r.PathValue("path")
	if unesc, err := url.PathUnescape(assetPath); err == nil {
		assetPath = unesc
	}
	book, err := s.store.GetBook(r.Context(), id)
	if err != nil || book.Format != "epub" {
		writeError(w, http.StatusNotFound, "epub book not found")
		return
	}
	absPath, err := s.scanner.BookAbsPath(r.Context(), book)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	data, mimeType, err := epub.ReadAsset(absPath, assetPath)
	if err != nil {
		writeError(w, http.StatusNotFound, "asset not found or disallowed")
		return
	}
	w.Header().Set("Content-Type", mimeType)
	w.Header().Set("Cache-Control", "public, max-age=604800, immutable")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (s *Server) handleOverrideEncoding(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid book id")
		return
	}
	var req struct {
		Encoding string `json:"encoding"`
	}
	if err := readJSON(w, r, &req, 16<<10); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	book, err := s.store.GetBook(r.Context(), id)
	if err != nil || book.Kind != "local" || book.Format != "txt" {
		writeError(w, http.StatusBadRequest, "not a local txt book")
		return
	}
	absPath, err := s.scanner.BookAbsPath(r.Context(), book)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	idx, err := txt.IndexChapters(absPath, req.Encoding, book.ChapterRule)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	book.Encoding = idx.Encoding
	chapters := make([]store.Chapter, len(idx.Chapters))
	for i, c := range idx.Chapters {
		chapters[i] = store.Chapter{Idx: i, Title: c.Title, Depth: c.Depth, StartOffset: c.StartOffset, EndOffset: c.EndOffset}
	}
	if _, err := s.store.UpsertLocalBookWithChapters(r.Context(), book, chapters); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"encoding": idx.Encoding, "chapter_count": len(chapters)})
}

func (s *Server) handleOverrideChapterRule(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid book id")
		return
	}
	var req struct {
		ChapterRule string `json:"chapter_rule"`
	}
	if err := readJSON(w, r, &req, 16<<10); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	book, err := s.store.GetBook(r.Context(), id)
	if err != nil || book.Kind != "local" || book.Format != "txt" {
		writeError(w, http.StatusBadRequest, "not a local txt book")
		return
	}
	absPath, err := s.scanner.BookAbsPath(r.Context(), book)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	idx, err := txt.IndexChapters(absPath, book.Encoding, req.ChapterRule)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	book.ChapterRule = strings.TrimSpace(req.ChapterRule)
	chapters := make([]store.Chapter, len(idx.Chapters))
	for i, c := range idx.Chapters {
		chapters[i] = store.Chapter{Idx: i, Title: c.Title, Depth: c.Depth, StartOffset: c.StartOffset, EndOffset: c.EndOffset}
	}
	if _, err := s.store.UpsertLocalBookWithChapters(r.Context(), book, chapters); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"chapter_rule": book.ChapterRule, "chapter_count": len(chapters)})
}

func (s *Server) handleSearchInBook(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid book id")
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	book, err := s.store.GetBook(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusNotFound, "book not found")
		return
	}
	hits, err := s.searchInsideBook(r, book, q, 60)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"hits": hits})
}

func toPurifyInputs(rules []store.PurifyRuleRecord) []source.PurifyRuleRecordInput {
	out := make([]source.PurifyRuleRecordInput, len(rules))
	for i, r := range rules {
		out[i] = source.PurifyRuleRecordInput{
			Pattern:      r.Pattern,
			Replacement:  r.Replacement,
			IsRegex:      r.IsRegex,
			ScopeTitle:   r.ScopeTitle,
			ScopeContent: r.ScopeContent,
			Enabled:      r.Enabled,
		}
	}
	return out
}

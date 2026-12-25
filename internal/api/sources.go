package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"reader-tool/internal/security"
	"reader-tool/internal/source"
	"reader-tool/internal/store"
)

func (s *Server) handleListSources(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.ListBookSources(r.Context(), false)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"sources": list})
}

func (s *Server) handleImportSources(w http.ResponseWriter, r *http.Request) {
	var rawData []byte
	ct := strings.ToLower(r.Header.Get("Content-Type"))

	if strings.HasPrefix(ct, "multipart/form-data") {
		r.Body = http.MaxBytesReader(w, r.Body, 10<<20)
		if err := r.ParseMultipartForm(4 << 20); err != nil {
			writeError(w, http.StatusBadRequest, "invalid multipart upload")
			return
		}
		f, _, err := r.FormFile("file")
		if err != nil {
			writeError(w, http.StatusBadRequest, "missing file field")
			return
		}
		defer f.Close()
		rawData, err = io.ReadAll(io.LimitReader(f, 10<<20))
		if err != nil {
			writeError(w, http.StatusInternalServerError, "read failed")
			return
		}
	} else {
		var req struct {
			JSON string `json:"json"`
			URL  string `json:"url"`
		}
		if err := readJSON(w, r, &req, 10<<20); err != nil {
			writeError(w, http.StatusBadRequest, "invalid request body")
			return
		}
		if strings.TrimSpace(req.URL) != "" {
			u, err := security.ValidateURL(req.URL, s.cfg.AllowNonStandardPorts)
			if err != nil {
				writeError(w, http.StatusForbidden, "source URL rejected: "+err.Error())
				return
			}
			httpReq, err := http.NewRequestWithContext(r.Context(), http.MethodGet, u.String(), nil)
			if err != nil {
				writeError(w, http.StatusBadRequest, err.Error())
				return
			}
			resp, body, err := security.Fetch(r.Context(), s.proxyClient, httpReq, 8<<20)
			if err != nil {
				status := http.StatusBadGateway
				if errors.Is(err, security.ErrSSRFBlocked) {
					status = http.StatusForbidden
				}
				writeError(w, status, "fetch source URL failed: "+err.Error())
				return
			}
			if resp.StatusCode < 200 || resp.StatusCode >= 300 {
				writeError(w, http.StatusBadGateway, fmt.Sprintf("upstream returned status %d", resp.StatusCode))
				return
			}
			rawData = body
		} else {
			rawData = []byte(req.JSON)
		}
	}

	parsed, err := source.ParseSourcesJSON(rawData)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	added, updated, unsupported := 0, 0, 0
	for _, ps := range parsed {
		enabled := ps.Supported && bool(ps.Source.Enabled)
		if ps.Supported && !strings.Contains(ps.RawJSON, `"enabled"`) {
			enabled = true
		}
		if !ps.Supported {
			enabled = false
			unsupported++
		}
		_, created, err := s.store.UpsertBookSource(r.Context(), store.BookSourceRecord{
			SourceURL:          ps.Source.BookSourceURL,
			Name:               ps.Source.BookSourceName,
			SourceGroup:        ps.Source.BookSourceGroup,
			SourceType:         int(ps.Source.BookSourceType),
			Enabled:            enabled,
			Supported:          ps.Supported,
			UnsupportedReasons: ps.UnsupportedReasons,
			RawJSON:            ps.RawJSON,
			Weight:             int(ps.Source.Weight),
		})
		if err != nil {
			continue
		}
		if created {
			added++
		} else {
			updated++
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"total_parsed": len(parsed),
		"added":        added,
		"updated":      updated,
		"unsupported":  unsupported,
	})
}

func (s *Server) handleExportSources(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.ListBookSources(r.Context(), false)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	raws := make([]json.RawMessage, 0, len(list))
	for _, item := range list {
		raws = append(raws, json.RawMessage(item.RawJSON))
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="book-sources.json"`)
	_ = json.NewEncoder(w).Encode(raws)
}

func (s *Server) handleReanalyzeSources(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.ListBookSources(r.Context(), false)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	unlocked, totalSupported := 0, 0
	for _, item := range list {
		var bs source.BookSource
		if err := json.Unmarshal([]byte(item.RawJSON), &bs); err != nil {
			continue
		}
		sup, reasons := source.AnalyzeSupport(bs)
		if sup {
			totalSupported++
			if !item.Supported {
				unlocked++
			}
		}
		if sup != item.Supported || strings.Join(reasons, ",") != strings.Join(item.UnsupportedReasons, ",") {
			_ = s.store.UpdateBookSourceSupport(r.Context(), item.ID, sup, reasons)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"total":     len(list),
		"supported": totalSupported,
		"unlocked":  unlocked,
	})
}

func (s *Server) handleEnableSupportedSources(w http.ResponseWriter, r *http.Request) {
	n, err := s.store.EnableAllSupportedSources(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"enabled": n})
}

func (s *Server) handlePatchSource(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid source id")
		return
	}
	var req struct {
		Enabled *bool   `json:"enabled"`
		Weight  *int    `json:"weight"`
		Group   *string `json:"source_group"`
	}
	if err := readJSON(w, r, &req, 16<<10); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if err := s.store.UpdateBookSourceState(r.Context(), id, req.Enabled, req.Weight, req.Group); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "source not found")
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	rec, err := s.store.GetBookSource(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, rec)
}

func (s *Server) handleDeleteSource(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid source id")
		return
	}
	if err := s.store.DeleteBookSource(r.Context(), id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "source not found")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleTestSource(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid source id")
		return
	}
	var req struct {
		Keyword string `json:"keyword"`
	}
	_ = readJSON(w, r, &req, 16<<10)

	rec, err := s.store.GetBookSource(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusNotFound, "source not found")
		return
	}
	if !rec.Supported {
		writeError(w, http.StatusBadRequest, "source unsupported: "+strings.Join(rec.UnsupportedReasons, ","))
		return
	}
	var bs source.BookSource
	if err := json.Unmarshal([]byte(rec.RawJSON), &bs); err != nil {
		writeError(w, http.StatusInternalServerError, "invalid source json")
		return
	}
	steps := s.sourceEngine.TestSource(r.Context(), source.SourceInput{ID: rec.ID, Name: rec.Name, Source: bs}, req.Keyword)
	status := "ok"
	for _, st := range steps {
		if !st.OK {
			status = "fail:" + st.Step
			break
		}
	}
	_ = s.store.UpdateBookSourceCheck(r.Context(), id, status)
	writeJSON(w, http.StatusOK, map[string]any{
		"status": status,
		"steps":  steps,
	})
}

func (s *Server) handleSearchSources(w http.ResponseWriter, r *http.Request) {
	keyword := strings.TrimSpace(r.URL.Query().Get("q"))
	if keyword == "" {
		writeJSON(w, http.StatusOK, map[string]any{"results": []source.SearchResult{}, "errors": []string{}})
		return
	}
	page := 1
	if p, err := strconv.Atoi(r.URL.Query().Get("page")); err == nil && p > 0 {
		page = p
	}
	records, err := s.store.ListBookSources(r.Context(), true)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	inputs := make([]source.SourceInput, 0, len(records))
	for _, rec := range records {
		var bs source.BookSource
		if err := json.Unmarshal([]byte(rec.RawJSON), &bs); err != nil {
			continue
		}
		inputs = append(inputs, source.SourceInput{ID: rec.ID, Name: rec.Name, Source: bs})
	}
	results, errs := s.sourceEngine.Search(r.Context(), inputs, keyword, page)
	writeJSON(w, http.StatusOK, map[string]any{
		"results": results,
		"errors":  errs,
	})
}

func (s *Server) handleSearchSourcesStream(w http.ResponseWriter, r *http.Request) {
	keyword := strings.TrimSpace(r.URL.Query().Get("q"))
	page := 1
	if p, err := strconv.Atoi(r.URL.Query().Get("page")); err == nil && p > 0 {
		page = p
	}
	records, err := s.store.ListBookSources(r.Context(), true)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	inputs := make([]source.SourceInput, 0, len(records))
	for _, rec := range records {
		var bs source.BookSource
		if err := json.Unmarshal([]byte(rec.RawJSON), &bs); err != nil {
			continue
		}
		inputs = append(inputs, source.SourceInput{ID: rec.ID, Name: rec.Name, Source: bs})
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		s.handleSearchSources(w, r)
		return
	}

	h := w.Header()
	h.Set("Content-Type", "text/event-stream; charset=utf-8")
	h.Set("Cache-Control", "no-cache, no-transform")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	var mu sync.Mutex
	sendEvent := func(event string, payload any) {
		b, err := json.Marshal(payload)
		if err != nil {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, b)
		flusher.Flush()
	}

	sendEvent("start", map[string]any{"total": len(inputs)})
	if keyword == "" || len(inputs) == 0 {
		sendEvent("done", map[string]any{"done": 0, "total": len(inputs), "hits": 0, "errors": 0})
		return
	}

	sCtx, cancel := context.WithTimeout(r.Context(), 28*time.Second)
	defer cancel()

	var doneCount, hitCount, errCount int
	s.sourceEngine.SearchStream(sCtx, inputs, keyword, page, func(o source.SearchOutcome) {
		mu.Lock()
		doneCount++
		curDone := doneCount
		if len(o.Items) > 0 {
			hitCount += len(o.Items)
		}
		if o.Err != "" {
			errCount++
		}
		mu.Unlock()

		if len(o.Items) > 0 {
			sendEvent("result", map[string]any{
				"source_id":   o.SourceID,
				"source_name": o.SourceName,
				"items":       o.Items,
				"done":        curDone,
				"total":       len(inputs),
			})
		} else {
			sendEvent("progress", map[string]any{
				"done":  curDone,
				"total": len(inputs),
				"error": o.Err,
			})
		}
	})
	sendEvent("done", map[string]any{
		"done":   doneCount,
		"total":  len(inputs),
		"hits":   hitCount,
		"errors": errCount,
	})
}

func (s *Server) handleAddOnlineBook(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SourceID      int64  `json:"source_id"`
		BookURL       string `json:"book_url"`
		Title         string `json:"title"`
		Author        string `json:"author"`
		Intro         string `json:"intro"`
		CoverURL      string `json:"cover_url"`
		LatestChapter string `json:"latest_chapter"`
		InShelf       bool   `json:"in_shelf"`
	}
	if err := readJSON(w, r, &req, 64<<10); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.SourceID <= 0 || strings.TrimSpace(req.BookURL) == "" {
		writeError(w, http.StatusBadRequest, "source_id and book_url required")
		return
	}
	srcRec, err := s.store.GetBookSource(r.Context(), req.SourceID)
	if err != nil {
		writeError(w, http.StatusNotFound, "source not found")
		return
	}
	var bs source.BookSource
	if err := json.Unmarshal([]byte(srcRec.RawJSON), &bs); err != nil {
		writeError(w, http.StatusInternalServerError, "invalid source json")
		return
	}
	info, err := s.sourceEngine.GetBookInfo(r.Context(), bs, req.BookURL)
	if err != nil {
		status := http.StatusBadGateway
		if errors.Is(err, security.ErrSSRFBlocked) {
			status = http.StatusForbidden
		}
		writeError(w, status, "fetch book info failed: "+err.Error())
		return
	}
	tocURL := info.TocURL
	if tocURL == "" {
		tocURL = req.BookURL
	}
	toc, err := s.sourceEngine.GetTOC(r.Context(), bs, tocURL)
	if err != nil {
		writeError(w, http.StatusBadGateway, "fetch toc failed: "+err.Error())
		return
	}
	title := firstNonEmpty(info.Title, req.Title, "未命名网文")
	author := firstNonEmpty(info.Author, req.Author)
	intro := firstNonEmpty(info.Intro, req.Intro)
	coverURL := firstNonEmpty(info.CoverURL, req.CoverURL)
	latest := firstNonEmpty(info.LatestChapter, req.LatestChapter)
	if latest == "" && len(toc) > 0 {
		latest = toc[len(toc)-1].Title
	}
	chapters := make([]store.Chapter, len(toc))
	for i, ch := range toc {
		chapters[i] = store.Chapter{Idx: i, Title: ch.Title, URL: ch.URL}
	}
	srcID := srcRec.ID
	bookID, err := s.store.UpsertOnlineBook(r.Context(), store.Book{
		Title:         title,
		Author:        author,
		Intro:         intro,
		CoverURL:      coverURL,
		SourceID:      &srcID,
		BookURL:       req.BookURL,
		TocURL:        tocURL,
		LatestChapter: latest,
		InShelf:       req.InShelf,
	}, chapters)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	book, _ := s.store.GetBook(r.Context(), bookID)
	writeJSON(w, http.StatusCreated, book)
}

func (s *Server) handleRefreshTOC(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid book id")
		return
	}
	book, err := s.store.GetBook(r.Context(), id)
	if err != nil || book.Kind != "online" || book.SourceID == nil {
		writeError(w, http.StatusBadRequest, "not an online book")
		return
	}
	srcRec, err := s.store.GetBookSource(r.Context(), *book.SourceID)
	if err != nil {
		writeError(w, http.StatusNotFound, "source not found")
		return
	}
	var bs source.BookSource
	if err := json.Unmarshal([]byte(srcRec.RawJSON), &bs); err != nil {
		writeError(w, http.StatusInternalServerError, "invalid source json")
		return
	}
	tocURL := firstNonEmpty(book.TocURL, book.BookURL)
	toc, err := s.sourceEngine.GetTOC(r.Context(), bs, tocURL)
	if err != nil {
		writeError(w, http.StatusBadGateway, "refresh toc failed: "+err.Error())
		return
	}
	chapters := make([]store.Chapter, len(toc))
	for i, ch := range toc {
		chapters[i] = store.Chapter{Idx: i, Title: ch.Title, URL: ch.URL}
	}
	latest := book.LatestChapter
	if len(toc) > 0 {
		latest = toc[len(toc)-1].Title
	}
	if err := s.store.ReplaceBookChapters(r.Context(), book.ID, chapters, latest); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"chapter_count": len(chapters), "latest_chapter": latest})
}

func (s *Server) handleSwitchSourcesSearch(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid book id")
		return
	}
	book, err := s.store.GetBook(r.Context(), id)
	if err != nil || book.Kind != "online" {
		writeError(w, http.StatusBadRequest, "not an online book")
		return
	}
	records, err := s.store.ListBookSources(r.Context(), true)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	inputs := make([]source.SourceInput, 0, len(records))
	for _, rec := range records {
		if book.SourceID != nil && rec.ID == *book.SourceID {
			continue
		}
		var bs source.BookSource
		if err := json.Unmarshal([]byte(rec.RawJSON), &bs); err != nil {
			continue
		}
		inputs = append(inputs, source.SourceInput{ID: rec.ID, Name: rec.Name, Source: bs})
	}
	results, errs := s.sourceEngine.Search(r.Context(), inputs, book.Title, 1)
	// Prefer exact or matching title results.
	matched := make([]source.SearchResult, 0)
	for _, res := range results {
		if strings.Contains(res.Title, book.Title) || strings.Contains(book.Title, res.Title) {
			matched = append(matched, res)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"candidates": matched,
		"errors":     errs,
	})
}

func (s *Server) handleSwitchSourceApply(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid book id")
		return
	}
	var req struct {
		SourceID int64  `json:"source_id"`
		BookURL  string `json:"book_url"`
	}
	if err := readJSON(w, r, &req, 32<<10); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	srcRec, err := s.store.GetBookSource(r.Context(), req.SourceID)
	if err != nil {
		writeError(w, http.StatusNotFound, "target source not found")
		return
	}
	var bs source.BookSource
	if err := json.Unmarshal([]byte(srcRec.RawJSON), &bs); err != nil {
		writeError(w, http.StatusInternalServerError, "invalid source json")
		return
	}
	info, err := s.sourceEngine.GetBookInfo(r.Context(), bs, req.BookURL)
	if err != nil {
		writeError(w, http.StatusBadGateway, "fetch target book info failed: "+err.Error())
		return
	}
	tocURL := firstNonEmpty(info.TocURL, req.BookURL)
	toc, err := s.sourceEngine.GetTOC(r.Context(), bs, tocURL)
	if err != nil || len(toc) == 0 {
		writeError(w, http.StatusBadGateway, "fetch target toc failed")
		return
	}

	prog, _ := s.store.GetProgress(r.Context(), id)
	newIdx := matchChapterIndex(toc, prog.ChapterTitle, prog.ChapterIndex)

	chapters := make([]store.Chapter, len(toc))
	for i, ch := range toc {
		chapters[i] = store.Chapter{Idx: i, Title: ch.Title, URL: ch.URL}
	}
	latest := toc[len(toc)-1].Title
	if err := s.store.SwitchOnlineBookSource(r.Context(), id, req.SourceID, req.BookURL, tocURL, latest, chapters, newIdx); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":            true,
		"chapter_count": len(chapters),
		"mapped_index":  newIdx,
	})
}

func matchChapterIndex(toc []source.TocItem, curTitle string, fallbackIdx int) int {
	norm := func(s string) string {
		s = strings.TrimSpace(strings.ToLower(s))
		s = strings.ReplaceAll(s, " ", "")
		s = strings.ReplaceAll(s, "　", "")
		return s
	}
	target := norm(curTitle)
	if target != "" {
		for i, ch := range toc {
			if norm(ch.Title) == target {
				return i
			}
		}
		for i, ch := range toc {
			nt := norm(ch.Title)
			if nt != "" && (strings.Contains(nt, target) || strings.Contains(target, nt)) {
				return i
			}
		}
	}
	if fallbackIdx >= 0 && fallbackIdx < len(toc) {
		return fallbackIdx
	}
	return 0
}

// --- Purify Rules ---

func (s *Server) handleListPurifyRules(w http.ResponseWriter, r *http.Request) {
	rules, err := s.store.ListPurifyRules(r.Context(), false)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"rules": rules})
}

func (s *Server) handleAddPurifyRule(w http.ResponseWriter, r *http.Request) {
	var rule store.PurifyRuleRecord
	if err := readJSON(w, r, &rule, 64<<10); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if strings.TrimSpace(rule.Pattern) == "" {
		writeError(w, http.StatusBadRequest, "pattern required")
		return
	}
	if strings.TrimSpace(rule.Name) == "" {
		rule.Name = rule.Pattern
	}
	created, err := s.store.AddPurifyRule(r.Context(), rule)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, created)
}

func (s *Server) handleImportPurifyRules(w http.ResponseWriter, r *http.Request) {
	var req struct {
		JSON string `json:"json"`
	}
	if err := readJSON(w, r, &req, 4<<20); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	// Accept Legado replaceRule JSON format or our native schema.
	var items []map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(req.JSON)), &items); err != nil {
		var single map[string]any
		if err2 := json.Unmarshal([]byte(strings.TrimSpace(req.JSON)), &single); err2 != nil {
			writeError(w, http.StatusBadRequest, "expected JSON array or object")
			return
		}
		items = []map[string]any{single}
	}
	added := 0
	for _, it := range items {
		pattern := strField(it, "pattern")
		if pattern == "" {
			continue
		}
		name := firstNonEmpty(strField(it, "name"), pattern)
		rule := store.PurifyRuleRecord{
			Name:         name,
			GroupName:    firstNonEmpty(strField(it, "group_name"), strField(it, "group")),
			Pattern:      pattern,
			Replacement:  strField(it, "replacement"),
			IsRegex:      boolField(it, "is_regex", boolField(it, "isRegex", true)),
			ScopeTitle:   boolField(it, "scope_title", boolField(it, "scopeTitle", false)),
			ScopeContent: boolField(it, "scope_content", boolField(it, "scopeContent", true)),
			Enabled:      boolField(it, "enabled", boolField(it, "isEnabled", true)),
		}
		if _, err := s.store.AddPurifyRule(r.Context(), rule); err == nil {
			added++
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"added": added})
}

func (s *Server) handleUpdatePurifyRule(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid rule id")
		return
	}
	var rule store.PurifyRuleRecord
	if err := readJSON(w, r, &rule, 64<<10); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	rule.ID = id
	if err := s.store.UpdatePurifyRule(r.Context(), rule); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "rule not found")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, rule)
}

func (s *Server) handleDeletePurifyRule(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid rule id")
		return
	}
	if err := s.store.DeletePurifyRule(r.Context(), id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "rule not found")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		v = strings.TrimSpace(v)
		if v != "" {
			return v
		}
	}
	return ""
}

func strField(m map[string]any, key string) string {
	if v, ok := m[key].(string); ok {
		return v
	}
	return ""
}

func boolField(m map[string]any, key string, fallback bool) bool {
	if v, ok := m[key].(bool); ok {
		return v
	}
	return fallback
}

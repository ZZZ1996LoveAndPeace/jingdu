package store

import (
	"context"
	"path/filepath"
	"testing"
)

func TestStoreCoreLifecycle(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "reader.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer s.Close()

	root, err := s.EnsureLibraryRoot(ctx, "novels", "/tmp/novels")
	if err != nil {
		t.Fatalf("EnsureLibraryRoot: %v", err)
	}

	rootID := root.ID
	bookID, err := s.UpsertLocalBookWithChapters(ctx, Book{
		Format:      "txt",
		Title:       "雪中悍刀行",
		Author:      "烽火戏诸侯",
		Intro:       "北凉王府世子徐凤年",
		RootID:      &rootID,
		RelPath:     "xuezho.txt",
		FileSize:    1234,
		MtimeNS:     999,
		ContentHash: "abc123",
		Encoding:    "UTF-8",
		InShelf:     true,
	}, []Chapter{
		{Title: "第一章 小二上酒", StartOffset: 0, EndOffset: 100},
		{Title: "第二章 江湖路远", StartOffset: 100, EndOffset: 200},
	})
	if err != nil {
		t.Fatalf("UpsertLocalBookWithChapters: %v", err)
	}

	// Short CJK substring search should match via LIKE + FTS5.
	books, total, err := s.ListBooks(ctx, BookFilter{Query: "悍刀"})
	if err != nil || total != 1 || len(books) != 1 || books[0].ID != bookID {
		t.Fatalf("ListBooks(悍刀) got total=%d len=%d err=%v", total, len(books), err)
	}

	// Progress LWW sync check.
	p1, updated, err := s.SaveProgress(ctx, ReadingProgress{
		BookID:         bookID,
		ChapterIndex:   1,
		ParagraphIndex: 4,
		Percent:        55.0,
		ChapterTitle:   "第二章 江湖路远",
		UpdatedAt:      2000,
	})
	if err != nil || !updated || p1.Version != 1 {
		t.Fatalf("SaveProgress p1: updated=%v v=%d err=%v", updated, p1.Version, err)
	}
	// Stale update must not overwrite newer progress.
	pOld, updated, err := s.SaveProgress(ctx, ReadingProgress{
		BookID:       bookID,
		ChapterIndex: 0,
		UpdatedAt:    1000,
	})
	if err != nil || updated || pOld.ChapterIndex != 1 {
		t.Fatalf("expected stale update rejected, got updated=%v ch=%d err=%v", updated, pOld.ChapterIndex, err)
	}

	// Bookmarks CRUD.
	bm, err := s.AddBookmark(ctx, Bookmark{BookID: bookID, ChapterIndex: 1, ParagraphIndex: 4, Excerpt: "北凉刀", Note: "精彩"})
	if err != nil {
		t.Fatalf("AddBookmark: %v", err)
	}
	bms, err := s.ListBookmarks(ctx, bookID)
	if err != nil || len(bms) != 1 || bms[0].ID != bm.ID {
		t.Fatalf("ListBookmarks got %d err=%v", len(bms), err)
	}

	// Reading stats accumulate cleanly.
	if err := s.AddReadingSeconds(ctx, "2026-12-25", 120); err != nil {
		t.Fatal(err)
	}
	if err := s.AddReadingSeconds(ctx, "2026-12-25", 60); err != nil {
		t.Fatal(err)
	}
	stats, sum, err := s.ListReadingStats(ctx, 7)
	if err != nil || sum != 180 || len(stats) != 1 {
		t.Fatalf("stats sum=%d len=%d err=%v", sum, len(stats), err)
	}

	// Missing soft mark keeps progress.
	if err := s.MarkLocalBookMissing(ctx, bookID, true); err != nil {
		t.Fatal(err)
	}
	found, err := s.FindMissingLocalBookByHash(ctx, "abc123")
	if err != nil || found.ID != bookID {
		t.Fatalf("FindMissingLocalBookByHash: found=%v err=%v", found, err)
	}
	prog, _ := s.GetProgress(ctx, bookID)
	if prog.ChapterIndex != 1 {
		t.Fatalf("progress lost after missing mark: %+v", prog)
	}

	// Book source unsupported enable guard.
	src, created, err := s.UpsertBookSource(ctx, BookSourceRecord{
		SourceURL:          "https://example.com",
		Name:               "JS Source",
		Enabled:            false,
		Supported:          false,
		UnsupportedReasons: []string{"contains_js"},
		RawJSON:            `{}`,
	})
	if err != nil || !created {
		t.Fatalf("UpsertBookSource: created=%v err=%v", created, err)
	}
	yes := true
	if err := s.UpdateBookSourceState(ctx, src.ID, &yes, nil, nil); err == nil {
		t.Fatalf("expected error enabling unsupported source")
	}

	// Purify rule CRUD.
	pr, err := s.AddPurifyRule(ctx, PurifyRuleRecord{Name: "去广告", Pattern: "广告", Replacement: "", IsRegex: false, ScopeContent: true, Enabled: true})
	if err != nil || pr.ID == 0 {
		t.Fatalf("AddPurifyRule: %v", err)
	}
}

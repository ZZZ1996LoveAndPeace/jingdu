package library

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"reader-tool/internal/parser/txt"
	"reader-tool/internal/store"
)

func TestScannerIncrementalRenameAndMissing(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	libDir := filepath.Join(tmp, "books")
	if err := os.MkdirAll(libDir, 0o755); err != nil {
		t.Fatal(err)
	}
	content := "第一章 开始\n很久很久以前，在一座安静的山谷里住着一位书生。\n\n第二章 远行\n书生背起行囊走向远方。\n"
	origPath := filepath.Join(libDir, "山谷书生.txt")
	if err := os.WriteFile(origPath, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	st, err := store.Open(filepath.Join(tmp, "reader.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := st.EnsureLibraryRoot(ctx, "test", libDir); err != nil {
		t.Fatal(err)
	}

	sc := NewScanner(st, filepath.Join(tmp, "covers"), nil)
	s1, err := sc.ScanAll(ctx)
	if err != nil || s1.Added != 1 || s1.Running || s1.FinishedAt == 0 {
		t.Fatalf("scan1: %+v err=%v", s1, err)
	}

	books, total, err := st.ListBooks(ctx, store.BookFilter{})
	if err != nil || total != 1 {
		t.Fatalf("ListBooks: total=%d err=%v", total, err)
	}
	bookID := books[0].ID

	// Save reading progress.
	if _, _, err := st.SaveProgress(ctx, store.ReadingProgress{BookID: bookID, ChapterIndex: 1, Percent: 80}); err != nil {
		t.Fatal(err)
	}

	// Second scan with no changes must skip.
	s2, err := sc.ScanAll(ctx)
	if err != nil || s2.Skipped != 1 || s2.Added != 0 {
		t.Fatalf("scan2 expected skip=1, got %+v err=%v", s2, err)
	}

	// Rename file -> should relocate and preserve bookID + progress!
	movedPath := filepath.Join(libDir, "renamed.txt")
	if err := os.Rename(origPath, movedPath); err != nil {
		t.Fatal(err)
	}
	s3, err := sc.ScanAll(ctx)
	if err != nil || s3.Relocated != 1 {
		t.Fatalf("scan3 expected relocated=1, got %+v err=%v", s3, err)
	}
	prog, _ := st.GetProgress(ctx, bookID)
	if prog.ChapterIndex != 1 {
		t.Fatalf("expected progress preserved after rename, got %+v", prog)
	}

	// Remove file -> soft mark missing, preserve progress.
	if err := os.Remove(movedPath); err != nil {
		t.Fatal(err)
	}
	s4, err := sc.ScanAll(ctx)
	if err != nil || s4.Missing != 1 {
		t.Fatalf("scan4 expected missing=1, got %+v err=%v", s4, err)
	}
	bAfter, _ := st.GetBook(ctx, bookID)
	if !bAfter.Missing {
		t.Fatalf("expected book marked missing")
	}
	prog2, _ := st.GetProgress(ctx, bookID)
	if prog2.ChapterIndex != 1 {
		t.Fatalf("expected progress preserved after delete, got %+v", prog2)
	}
}

func TestScannerAutoResplitsOversizedChapters(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	libDir := filepath.Join(tmp, "books")
	_ = os.MkdirAll(libDir, 0o755)
	bigCh := "第一章 巨章\n" + strings.Repeat("这是一段测试文本用于模拟超大章节的自动重切分。\n", 1500)
	ch2 := "第二章 尾声\n正文结束。\n"
	full := bigCh + ch2
	fpath := filepath.Join(libDir, "巨章测试.txt")
	if err := os.WriteFile(fpath, []byte(full), 0o644); err != nil {
		t.Fatal(err)
	}
	fi, _ := os.Stat(fpath)

	st, err := store.Open(filepath.Join(tmp, "reader.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	root, err := st.EnsureLibraryRoot(ctx, "test", libDir)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate legacy v0.1.0 DB row with one oversized chapter + progress on ch1 ("第二章 尾声").
	rootID := root.ID
	bookID, err := st.UpsertLocalBookWithChapters(ctx, store.Book{
		Kind: "local", Format: "txt", Title: "巨章测试", RootID: &rootID, RelPath: "巨章测试.txt",
		FileSize: fi.Size(), MtimeNS: fi.ModTime().UnixNano(), Encoding: "UTF-8",
	}, []store.Chapter{
		{Idx: 0, Title: "第一章 巨章", StartOffset: 0, EndOffset: int64(len(bigCh))},
		{Idx: 1, Title: "第二章 尾声", StartOffset: int64(len(bigCh)), EndOffset: int64(len(full))},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.SaveProgress(ctx, store.ReadingProgress{
		BookID: bookID, ChapterIndex: 1, ParagraphIndex: 1, ChapterTitle: "第二章 尾声", UpdatedAt: 1000,
	}); err != nil {
		t.Fatal(err)
	}

	sc := NewScanner(st, filepath.Join(tmp, "covers"), nil)
	s, err := sc.ScanAll(ctx)
	if err != nil || s.Updated != 1 {
		t.Fatalf("expected oversized book to auto-update, got %+v err=%v", s, err)
	}
	oversized, _ := st.BookHasOversizedChapters(ctx, bookID, txt.MaxChapterBytes)
	if oversized {
		t.Fatalf("book still has oversized chapters after scan")
	}
	chs, _ := st.ListChapters(ctx, bookID)
	if len(chs) < 3 {
		t.Fatalf("expected >=3 split chapters, got %d", len(chs))
	}
	prog, _ := st.GetProgress(ctx, bookID)
	if prog.ChapterIndex != len(chs)-1 || prog.ChapterTitle != "第二章 尾声" {
		t.Fatalf("expected progress remapped to last chapter '第二章 尾声', got %+v", prog)
	}
}

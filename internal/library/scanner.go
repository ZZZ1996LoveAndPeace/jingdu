package library

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"reader-tool/internal/parser/epub"
	"reader-tool/internal/parser/txt"
	"reader-tool/internal/store"
)

// ScanStatus exposes current or last library scan progress.
type ScanStatus struct {
	Running     bool   `json:"running"`
	TotalFiles  int    `json:"total_files"`
	Processed   int    `json:"processed"`
	Added       int    `json:"added"`
	Updated     int    `json:"updated"`
	Skipped     int    `json:"skipped"`
	Relocated   int    `json:"relocated"`
	Missing     int    `json:"missing"`
	Errors      int    `json:"errors"`
	LastError   string `json:"last_error,omitempty"`
	StartedAt   int64  `json:"started_at"`
	FinishedAt  int64  `json:"finished_at"`
}

// Scanner performs read-only incremental directory scanning for TXT and EPUB files.
type Scanner struct {
	store    *store.Store
	coverDir string
	logger   *slog.Logger

	mu     sync.Mutex
	status ScanStatus
}

// NewScanner creates a library scanner storing extracted covers under coverDir.
func NewScanner(st *store.Store, coverDir string, logger *slog.Logger) *Scanner {
	if logger == nil {
		logger = slog.Default()
	}
	return &Scanner{
		store:    st,
		coverDir: coverDir,
		logger:   logger,
	}
}

// Status returns a snapshot of the scanner status.
func (sc *Scanner) Status() ScanStatus {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	return sc.status
}

func (sc *Scanner) updateStatus(fn func(*ScanStatus)) {
	sc.mu.Lock()
	fn(&sc.status)
	sc.mu.Unlock()
}

// FastHash computes a content fingerprint from file size + first 64KB + last 64KB.
func FastHash(filePath string) (string, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return "", err
	}
	defer f.Close()

	st, err := f.Stat()
	if err != nil {
		return "", err
	}
	h := sha256.New()
	var sizeBuf [8]byte
	binary.BigEndian.PutUint64(sizeBuf[:], uint64(st.Size()))
	h.Write(sizeBuf[:])

	const chunk = 64 * 1024
	buf := make([]byte, chunk)
	n, err := f.Read(buf)
	if err != nil && err != io.EOF {
		return "", err
	}
	h.Write(buf[:n])

	if st.Size() > chunk {
		off := st.Size() - chunk
		if off < chunk {
			off = chunk
		}
		if _, err := f.Seek(off, io.SeekStart); err == nil {
			n2, err2 := f.Read(buf)
			if err2 == nil || err2 == io.EOF {
				h.Write(buf[:n2])
			}
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// ScanAll scans every enabled library root incrementally. If a scan is already running, it returns immediately.
func (sc *Scanner) ScanAll(ctx context.Context) (ScanStatus, error) {
	sc.mu.Lock()
	if sc.status.Running {
		st := sc.status
		sc.mu.Unlock()
		return st, nil
	}
	sc.status = ScanStatus{
		Running:   true,
		StartedAt: time.Now().UnixMilli(),
	}
	sc.mu.Unlock()

	var finalStatus ScanStatus
	var scanErr error
	defer func() {
		sc.updateStatus(func(s *ScanStatus) {
			s.Running = false
			s.FinishedAt = time.Now().UnixMilli()
		})
	}()

	roots, err := sc.store.ListLibraryRoots(ctx)
	if err != nil {
		sc.updateStatus(func(s *ScanStatus) {
			s.Errors++
			s.LastError = err.Error()
			s.Running = false
			s.FinishedAt = time.Now().UnixMilli()
		})
		return sc.Status(), err
	}

	for _, root := range roots {
		if ctx.Err() != nil {
			break
		}
		if !root.Enabled {
			continue
		}
		if err := sc.scanRoot(ctx, root); err != nil {
			sc.logger.Warn("library root scan failed", "root", root.Path, "err", err)
			sc.updateStatus(func(s *ScanStatus) {
				s.Errors++
				s.LastError = err.Error()
			})
			scanErr = err
		}
	}
	sc.updateStatus(func(s *ScanStatus) {
		s.Running = false
		s.FinishedAt = time.Now().UnixMilli()
		finalStatus = *s
	})
	_ = scanErr
	return finalStatus, nil
}

func (sc *Scanner) scanRoot(ctx context.Context, root store.LibraryRoot) error {
	info, err := os.Stat(root.Path)
	if err != nil || !info.IsDir() {
		// Root mount temporarily unavailable: do NOT mark books missing!
		sc.logger.Warn("library root unreachable, skipping missing cleanup", "path", root.Path, "err", err)
		return err
	}

	type foundFile struct {
		absPath string
		relPath string
		size    int64
		mtimeNS int64
		format  string
	}
	var files []foundFile
	err = filepath.WalkDir(root.Path, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		name := d.Name()
		if strings.HasPrefix(name, ".") {
			if d.IsDir() && p != root.Path {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		ext := strings.ToLower(filepath.Ext(name))
		if ext != ".txt" && ext != ".epub" {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return nil
		}
		rel, err := filepath.Rel(root.Path, p)
		if err != nil {
			return nil
		}
		files = append(files, foundFile{
			absPath: p,
			relPath: filepath.ToSlash(rel),
			size:    fi.Size(),
			mtimeNS: fi.ModTime().UnixNano(),
			format:  strings.TrimPrefix(ext, "."),
		})
		return nil
	})
	if err != nil {
		return err
	}

	sc.updateStatus(func(s *ScanStatus) {
		s.TotalFiles += len(files)
	})

	existingBooks, err := sc.store.ListLocalBooksByRoot(ctx, root.ID)
	if err != nil {
		return err
	}
	existingByRel := make(map[string]store.Book, len(existingBooks))
	for _, b := range existingBooks {
		existingByRel[b.RelPath] = b
	}
	seenPaths := make(map[string]struct{}, len(files))

	rootID := root.ID
	for _, f := range files {
		if ctx.Err() != nil {
			break
		}
		seenPaths[f.relPath] = struct{}{}
		sc.updateStatus(func(s *ScanStatus) { s.Processed++ })

		// Fast incremental skip when path, size, and mtime match, book is not missing,
		// and (for TXT) no chapter exceeds MaxChapterBytes.
		if ex, ok := existingByRel[f.relPath]; ok && !ex.Missing && ex.FileSize == f.size && ex.MtimeNS == f.mtimeNS {
			oversized := false
			if ex.Format == "txt" {
				oversized, _ = sc.store.BookHasOversizedChapters(ctx, ex.ID, txt.MaxChapterBytes)
			}
			if !oversized {
				sc.updateStatus(func(s *ScanStatus) { s.Skipped++ })
				continue
			}
		}

		hash, err := FastHash(f.absPath)
		if err != nil {
			sc.logger.Warn("hash file failed", "path", f.absPath, "err", err)
			sc.updateStatus(func(s *ScanStatus) {
				s.Errors++
				s.LastError = err.Error()
			})
			continue
		}

		var targetID int64
		var encOverride, ruleOverride string
		var prevBook *store.Book
		var prevProg *store.ReadingProgress
		var prevCh *store.Chapter
		isRelocated := false
		isUpdate := false

		if ex, ok := existingByRel[f.relPath]; ok {
			targetID = ex.ID
			encOverride = ex.Encoding
			ruleOverride = ex.ChapterRule
			exCopy := ex
			prevBook = &exCopy
			isUpdate = true
			if ex.Format == "txt" {
				if p, err := sc.store.GetProgress(ctx, ex.ID); err == nil && p.UpdatedAt > 0 {
					prevProg = &p
					if ch, err := sc.store.GetChapter(ctx, ex.ID, p.ChapterIndex); err == nil {
						prevCh = &ch
					}
				}
			}
		} else {
			// Check for moved/renamed book matching this content hash (missing first, or vanished in this scan).
			candidates, _ := sc.store.FindLocalBooksByHash(ctx, hash)
			for _, cand := range candidates {
				if cand.Missing {
					targetID = cand.ID
					encOverride = cand.Encoding
					ruleOverride = cand.ChapterRule
					isRelocated = true
					break
				}
				// Vanished in same root (old path no longer exists on disk).
				if cand.RootID != nil && *cand.RootID == root.ID {
					oldAbs := filepath.Join(root.Path, filepath.FromSlash(cand.RelPath))
					if _, statErr := os.Stat(oldAbs); os.IsNotExist(statErr) {
						targetID = cand.ID
						encOverride = cand.Encoding
						ruleOverride = cand.ChapterRule
						isRelocated = true
						break
					}
				}
			}
		}

		var book store.Book
		var chapters []store.Chapter

		if f.format == "txt" {
			idx, err := txt.IndexChapters(f.absPath, encOverride, ruleOverride)
			if err != nil {
				sc.logger.Warn("index txt failed", "path", f.absPath, "err", err)
				sc.updateStatus(func(s *ScanStatus) {
					s.Errors++
					s.LastError = err.Error()
				})
				continue
			}
			book = store.Book{
				ID:          targetID,
				Kind:        "local",
				Format:      "txt",
				Title:       idx.Title,
				Author:      idx.Author,
				Intro:       idx.Intro,
				RootID:      &rootID,
				RelPath:     f.relPath,
				FileSize:    f.size,
				MtimeNS:     f.mtimeNS,
				ContentHash: hash,
				Encoding:    idx.Encoding,
				ChapterRule: ruleOverride,
			}
			if prevBook != nil {
				if prevBook.Title != "" {
					book.Title = prevBook.Title
				}
				if prevBook.Author != "" {
					book.Author = prevBook.Author
				}
				if prevBook.Intro != "" {
					book.Intro = prevBook.Intro
				}
			}
			chapters = make([]store.Chapter, len(idx.Chapters))
			for i, ch := range idx.Chapters {
				chapters[i] = store.Chapter{
					Idx:         i,
					Title:       ch.Title,
					Depth:       ch.Depth,
					StartOffset: ch.StartOffset,
					EndOffset:   ch.EndOffset,
				}
			}
		} else {
			bookKey := hash
			if len(bookKey) > 16 {
				bookKey = bookKey[:16]
			}
			parsed, err := epub.Parse(f.absPath, sc.coverDir, bookKey)
			if err != nil {
				sc.logger.Warn("parse epub failed", "path", f.absPath, "err", err)
				sc.updateStatus(func(s *ScanStatus) {
					s.Errors++
					s.LastError = err.Error()
				})
				continue
			}
			book = store.Book{
				ID:          targetID,
				Kind:        "local",
				Format:      "epub",
				Title:       parsed.Title,
				Author:      parsed.Author,
				Intro:       parsed.Intro,
				CoverPath:   parsed.CoverPath,
				RootID:      &rootID,
				RelPath:     f.relPath,
				FileSize:    f.size,
				MtimeNS:     f.mtimeNS,
				ContentHash: hash,
			}
			chapters = make([]store.Chapter, len(parsed.Chapters))
			for i, ch := range parsed.Chapters {
				chapters[i] = store.Chapter{
					Idx:      i,
					Title:    ch.Title,
					Depth:    ch.Depth,
					Href:     ch.Href,
					Fragment: ch.Fragment,
				}
			}
		}

		savedID, err := sc.store.UpsertLocalBookWithChapters(ctx, book, chapters)
		if err != nil {
			sc.logger.Warn("upsert book failed", "path", f.absPath, "err", err)
			sc.updateStatus(func(s *ScanStatus) {
				s.Errors++
				s.LastError = err.Error()
			})
			continue
		}

		// Preserve reading progress position when an existing TXT book's chapters are re-indexed/re-split.
		if prevProg != nil && prevCh != nil && len(chapters) > 0 {
			targetOff := prevCh.StartOffset
			if prevProg.CharOffset > 0 && prevProg.CharOffset <= 10000 && prevCh.EndOffset > prevCh.StartOffset {
				targetOff = prevCh.StartOffset + (prevCh.EndOffset-prevCh.StartOffset)*int64(prevProg.CharOffset)/10000
			}
			newIdx := len(chapters) - 1
			for i, ch := range chapters {
				if targetOff < ch.EndOffset {
					newIdx = i
					break
				}
			}
			newCh := chapters[newIdx]
			newPara := prevProg.ParagraphIndex
			newCharOff := prevProg.CharOffset
			if newCh.StartOffset != prevCh.StartOffset {
				newPara = 0
				if newCh.EndOffset > newCh.StartOffset && targetOff >= newCh.StartOffset {
					newCharOff = int((targetOff - newCh.StartOffset) * 10000 / (newCh.EndOffset - newCh.StartOffset))
					if newCharOff > 10000 {
						newCharOff = 10000
					}
				} else {
					newCharOff = 0
				}
			}
			inChFrac := float64(newCharOff) / 10000.0
			newPct := (float64(newIdx) + inChFrac) / float64(len(chapters)) * 100.0
			_ = sc.store.RemapProgress(ctx, savedID, newIdx, newPara, newCharOff, float64(int(newPct*10+0.5))/10.0, newCh.Title)
		}

		// Keep map aligned if a book was relocated inside the same root.
		if isRelocated {
			sc.updateStatus(func(s *ScanStatus) { s.Relocated++ })
		} else if isUpdate {
			sc.updateStatus(func(s *ScanStatus) { s.Updated++ })
		} else {
			sc.updateStatus(func(s *ScanStatus) { s.Added++ })
		}
	}

	// Mark books in this root not seen on disk as missing (unless relocated to a new seen path).
	refreshed, _ := sc.store.ListLocalBooksByRoot(ctx, root.ID)
	for _, b := range refreshed {
		if _, ok := seenPaths[b.RelPath]; !ok && !b.Missing {
			if err := sc.store.MarkLocalBookMissing(ctx, b.ID, true); err == nil {
				sc.updateStatus(func(s *ScanStatus) { s.Missing++ })
			}
		}
	}

	_ = sc.store.UpdateLibraryRootScanTime(ctx, root.ID, time.Now().UnixMilli())
	return nil
}

// BookAbsPath resolves the absolute disk path for a local book.
func (sc *Scanner) BookAbsPath(ctx context.Context, b store.Book) (string, error) {
	if b.Kind != "local" || b.RootID == nil {
		return "", os.ErrInvalid
	}
	root, err := sc.store.GetLibraryRoot(ctx, *b.RootID)
	if err != nil {
		return "", err
	}
	full := filepath.Join(root.Path, filepath.FromSlash(b.RelPath))
	// Ensure resolved path remains inside root directory.
	rel, err := filepath.Rel(root.Path, full)
	if err != nil || strings.HasPrefix(rel, "..") {
		return "", os.ErrPermission
	}
	return full, nil
}

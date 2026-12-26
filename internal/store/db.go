package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// Store wraps a SQLite database with WAL mode and FTS5 support.
type Store struct {
	db *sql.DB
}

// ErrNotFound is returned when a requested record does not exist.
var ErrNotFound = errors.New("not found")

// Open creates or opens the SQLite database at dbPath and runs schema migrations.
func Open(dbPath string) (*Store, error) {
	if dbPath != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
			return nil, fmt.Errorf("create db dir: %w", err)
		}
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	// Single writer/connection keeps WAL + modernc.org/sqlite completely contention-free.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	pragmas := []string{
		"PRAGMA journal_mode=WAL;",
		"PRAGMA synchronous=NORMAL;",
		"PRAGMA busy_timeout=5000;",
		"PRAGMA foreign_keys=ON;",
	}
	for _, p := range pragmas {
		if _, err := db.Exec(p); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("exec %s: %w", p, err)
		}
	}
	if _, err := db.Exec(schemaSQL); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrate schema: %w", err)
	}
	return &Store{db: db}, nil
}

// Close closes the underlying SQLite database.
func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

// Ping verifies database connectivity.
func (s *Store) Ping(ctx context.Context) error {
	return s.db.PingContext(ctx)
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func nowMillis() int64 {
	return time.Now().UnixMilli()
}

// --- FTS5 helpers ---

func upsertBookFTS(ctx context.Context, q interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, id int64, title, author, intro, relPath string) error {
	// content='' FTS5 tables require deleting old entry with delete command before re-inserting,
	// or using delete-all; however content='' tables cannot DELETE by rowid without original values.
	// Use DELETE via special rowid lookup? Instead, recreate as standard FTS5 if needed;
	// here let's simply keep contentless delete safe by migrating to regular content table when updating.
	_, _ = q.ExecContext(ctx, `INSERT INTO books_fts(rowid, title, author, intro, rel_path) VALUES(?, ?, ?, ?, ?)`,
		id, title, author, intro, relPath)
	return nil
}

func deleteBookFTS(ctx context.Context, q interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, id int64, title, author, intro, relPath string) {
	_, _ = q.ExecContext(ctx, `INSERT INTO books_fts(books_fts, rowid, title, author, intro, rel_path) VALUES('delete', ?, ?, ?, ?, ?)`,
		id, title, author, intro, relPath)
}

// RebuildFTS rebuilds the books_fts index from the books table.
func (s *Store) RebuildFTS(ctx context.Context) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `DELETE FROM books_fts`); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO books_fts(rowid, title, author, intro, rel_path) SELECT id, title, author, intro, rel_path FROM books`); err != nil {
		return err
	}
	return tx.Commit()
}

// --- Library Roots ---

func (s *Store) EnsureLibraryRoot(ctx context.Context, name, absPath string) (LibraryRoot, error) {
	clean := filepath.Clean(absPath)
	if name == "" {
		name = filepath.Base(clean)
	}
	now := nowMillis()
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO library_roots(name, path, enabled, created_at)
		VALUES(?, ?, 1, ?)
		ON CONFLICT(path) DO UPDATE SET enabled=1
	`, name, clean, now)
	if err != nil {
		return LibraryRoot{}, err
	}
	var r LibraryRoot
	var enabled int
	err = s.db.QueryRowContext(ctx, `
		SELECT id, name, path, enabled, last_scan_at, created_at
		FROM library_roots WHERE path = ?
	`, clean).Scan(&r.ID, &r.Name, &r.Path, &enabled, &r.LastScanAt, &r.CreatedAt)
	r.Enabled = enabled != 0
	return r, err
}

func (s *Store) ListLibraryRoots(ctx context.Context) ([]LibraryRoot, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, name, path, enabled, last_scan_at, created_at
		FROM library_roots ORDER BY id ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]LibraryRoot, 0)
	for rows.Next() {
		var r LibraryRoot
		var enabled int
		if err := rows.Scan(&r.ID, &r.Name, &r.Path, &enabled, &r.LastScanAt, &r.CreatedAt); err != nil {
			return nil, err
		}
		r.Enabled = enabled != 0
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) GetLibraryRoot(ctx context.Context, id int64) (LibraryRoot, error) {
	var r LibraryRoot
	var enabled int
	err := s.db.QueryRowContext(ctx, `
		SELECT id, name, path, enabled, last_scan_at, created_at
		FROM library_roots WHERE id = ?
	`, id).Scan(&r.ID, &r.Name, &r.Path, &enabled, &r.LastScanAt, &r.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return r, ErrNotFound
	}
	r.Enabled = enabled != 0
	return r, err
}

func (s *Store) UpdateLibraryRootScanTime(ctx context.Context, id int64, ts int64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE library_roots SET last_scan_at = ? WHERE id = ?`, ts, id)
	return err
}

func (s *Store) DeleteLibraryRoot(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM library_roots WHERE id = ?`, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// --- Books ---

const bookSelectCols = `
	b.id, b.kind, b.format, b.title, b.author, b.intro, b.cover_path, b.cover_url,
	b.root_id, b.rel_path, b.file_size, b.mtime_ns, b.content_hash, b.encoding, b.chapter_rule,
	b.source_id, COALESCE(bs.name, ''), b.book_url, b.toc_url, b.latest_chapter,
	b.in_shelf, b.missing, b.chapter_count, b.last_read_at, b.added_at, b.updated_at,
	COALESCE(rp.percent, 0), COALESCE(rp.chapter_index, 0), COALESCE(rp.chapter_title, ''), COALESCE(rp.updated_at, 0)
`

func scanBook(scanner interface{ Scan(...any) error }) (Book, error) {
	var b Book
	var rootID, sourceID sql.NullInt64
	var inShelf, missing int
	err := scanner.Scan(
		&b.ID, &b.Kind, &b.Format, &b.Title, &b.Author, &b.Intro, &b.CoverPath, &b.CoverURL,
		&rootID, &b.RelPath, &b.FileSize, &b.MtimeNS, &b.ContentHash, &b.Encoding, &b.ChapterRule,
		&sourceID, &b.SourceName, &b.BookURL, &b.TocURL, &b.LatestChapter,
		&inShelf, &missing, &b.ChapterCount, &b.LastReadAt, &b.AddedAt, &b.UpdatedAt,
		&b.ProgressPercent, &b.ProgressChapterIndex, &b.ProgressChapterTitle, &b.ProgressUpdatedAt,
	)
	if rootID.Valid {
		v := rootID.Int64
		b.RootID = &v
	}
	if sourceID.Valid {
		v := sourceID.Int64
		b.SourceID = &v
	}
	b.InShelf = inShelf != 0
	b.Missing = missing != 0
	return b, err
}

func (s *Store) GetBook(ctx context.Context, id int64) (Book, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT `+bookSelectCols+`
		FROM books b
		LEFT JOIN book_sources bs ON bs.id = b.source_id
		LEFT JOIN reading_progress rp ON rp.book_id = b.id
		WHERE b.id = ?
	`, id)
	b, err := scanBook(row)
	if errors.Is(err, sql.ErrNoRows) {
		return b, ErrNotFound
	}
	return b, err
}

func (s *Store) GetLocalBookByPath(ctx context.Context, rootID int64, relPath string) (Book, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT `+bookSelectCols+`
		FROM books b
		LEFT JOIN book_sources bs ON bs.id = b.source_id
		LEFT JOIN reading_progress rp ON rp.book_id = b.id
		WHERE b.kind = 'local' AND b.root_id = ? AND b.rel_path = ?
	`, rootID, relPath)
	b, err := scanBook(row)
	if errors.Is(err, sql.ErrNoRows) {
		return b, ErrNotFound
	}
	return b, err
}

func (s *Store) FindMissingLocalBookByHash(ctx context.Context, hash string) (Book, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT `+bookSelectCols+`
		FROM books b
		LEFT JOIN book_sources bs ON bs.id = b.source_id
		LEFT JOIN reading_progress rp ON rp.book_id = b.id
		WHERE b.kind = 'local' AND b.content_hash = ? AND b.missing = 1
		ORDER BY b.updated_at DESC LIMIT 1
	`, hash)
	b, err := scanBook(row)
	if errors.Is(err, sql.ErrNoRows) {
		return b, ErrNotFound
	}
	return b, err
}

func (s *Store) FindLocalBooksByHash(ctx context.Context, hash string) ([]Book, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT `+bookSelectCols+`
		FROM books b
		LEFT JOIN book_sources bs ON bs.id = b.source_id
		LEFT JOIN reading_progress rp ON rp.book_id = b.id
		WHERE b.kind = 'local' AND b.content_hash = ?
		ORDER BY b.missing DESC, b.updated_at DESC
	`, hash)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Book, 0)
	for rows.Next() {
		b, err := scanBook(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

func (s *Store) ListLocalBooksByRoot(ctx context.Context, rootID int64) ([]Book, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT `+bookSelectCols+`
		FROM books b
		LEFT JOIN book_sources bs ON bs.id = b.source_id
		LEFT JOIN reading_progress rp ON rp.book_id = b.id
		WHERE b.kind = 'local' AND b.root_id = ?
	`, rootID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Book, 0)
	for rows.Next() {
		b, err := scanBook(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// ListBooks queries books with filtering, sorting, and combined FTS5 + LIKE search.
func (s *Store) ListBooks(ctx context.Context, f BookFilter) ([]Book, int, error) {
	where := []string{"1=1"}
	args := make([]any, 0, 8)

	if f.Kind != "" {
		where = append(where, "b.kind = ?")
		args = append(args, f.Kind)
	}
	if f.Format != "" {
		where = append(where, "b.format = ?")
		args = append(args, f.Format)
	}
	if f.InShelf != nil {
		where = append(where, "b.in_shelf = ?")
		args = append(args, boolToInt(*f.InShelf))
	}
	if f.Missing != nil {
		where = append(where, "b.missing = ?")
		args = append(args, boolToInt(*f.Missing))
	}
	if f.ReadOnly {
		where = append(where, "b.last_read_at > 0")
	}

	if q := strings.TrimSpace(f.Query); q != "" {
		ftsIDs := s.searchFTSIDs(ctx, q)
		likePat := "%" + q + "%"
		if len(ftsIDs) > 0 {
			placeholders := strings.TrimRight(strings.Repeat("?,", len(ftsIDs)), ",")
			where = append(where, fmt.Sprintf("(b.id IN (%s) OR b.title LIKE ? OR b.author LIKE ? OR b.intro LIKE ? OR b.rel_path LIKE ?)", placeholders))
			for _, id := range ftsIDs {
				args = append(args, id)
			}
			args = append(args, likePat, likePat, likePat, likePat)
		} else {
			where = append(where, "(b.title LIKE ? OR b.author LIKE ? OR b.intro LIKE ? OR b.rel_path LIKE ?)")
			args = append(args, likePat, likePat, likePat, likePat)
		}
	}

	whereClause := strings.Join(where, " AND ")
	var total int
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM books b WHERE "+whereClause, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	orderBy := "CASE WHEN b.last_read_at > 0 THEN 0 ELSE 1 END, b.last_read_at DESC, b.updated_at DESC, b.id DESC"
	switch f.Sort {
	case "added":
		orderBy = "b.added_at DESC, b.id DESC"
	case "title":
		orderBy = "b.title COLLATE NOCASE ASC, b.id ASC"
	case "author":
		orderBy = "b.author COLLATE NOCASE ASC, b.title COLLATE NOCASE ASC"
	case "format":
		orderBy = "b.format ASC, b.title COLLATE NOCASE ASC"
	}

	limit := f.Limit
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	offset := f.Offset
	if offset < 0 {
		offset = 0
	}

	query := fmt.Sprintf(`
		SELECT %s
		FROM books b
		LEFT JOIN book_sources bs ON bs.id = b.source_id
		LEFT JOIN reading_progress rp ON rp.book_id = b.id
		WHERE %s
		ORDER BY %s
		LIMIT ? OFFSET ?
	`, bookSelectCols, whereClause, orderBy)
	queryArgs := append(append([]any{}, args...), limit, offset)

	rows, err := s.db.QueryContext(ctx, query, queryArgs...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	out := make([]Book, 0)
	for rows.Next() {
		b, err := scanBook(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, b)
	}
	return out, total, rows.Err()
}

func (s *Store) searchFTSIDs(ctx context.Context, raw string) []int64 {
	// Quote tokens safely for FTS5 prefix search.
	fields := strings.Fields(raw)
	if len(fields) == 0 {
		return nil
	}
	parts := make([]string, 0, len(fields))
	for _, tok := range fields {
		tok = strings.ReplaceAll(tok, `"`, "")
		if tok == "" {
			continue
		}
		parts = append(parts, `"`+tok+`"*`)
	}
	if len(parts) == 0 {
		return nil
	}
	match := strings.Join(parts, " AND ")
	rows, err := s.db.QueryContext(ctx, `SELECT rowid FROM books_fts WHERE books_fts MATCH ? LIMIT 200`, match)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err == nil {
			ids = append(ids, id)
		}
	}
	return ids
}

// UpsertLocalBookWithChapters inserts or updates a local book (or relocates an existing ID) and replaces its chapters.
func (s *Store) UpsertLocalBookWithChapters(ctx context.Context, b Book, chapters []Chapter) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	now := nowMillis()
	if b.ID > 0 {
		var oldTitle, oldAuthor, oldIntro, oldRel string
		if err := tx.QueryRowContext(ctx, `SELECT title, author, intro, rel_path FROM books WHERE id = ?`, b.ID).
			Scan(&oldTitle, &oldAuthor, &oldIntro, &oldRel); err == nil {
			deleteBookFTS(ctx, tx, b.ID, oldTitle, oldAuthor, oldIntro, oldRel)
		}
		_, err = tx.ExecContext(ctx, `
			UPDATE books SET
				format = ?, title = ?, author = ?, intro = ?, cover_path = ?,
				root_id = ?, rel_path = ?, file_size = ?, mtime_ns = ?, content_hash = ?,
				encoding = ?, chapter_rule = ?, missing = 0, chapter_count = ?, updated_at = ?
			WHERE id = ?
		`, b.Format, b.Title, b.Author, b.Intro, b.CoverPath,
			b.RootID, b.RelPath, b.FileSize, b.MtimeNS, b.ContentHash,
			b.Encoding, b.ChapterRule, len(chapters), now, b.ID)
		if err != nil {
			return 0, err
		}
	} else {
		res, err := tx.ExecContext(ctx, `
			INSERT INTO books(
				kind, format, title, author, intro, cover_path,
				root_id, rel_path, file_size, mtime_ns, content_hash,
				encoding, chapter_rule, in_shelf, missing, chapter_count,
				added_at, updated_at
			) VALUES('local', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?, ?)
		`, b.Format, b.Title, b.Author, b.Intro, b.CoverPath,
			b.RootID, b.RelPath, b.FileSize, b.MtimeNS, b.ContentHash,
			b.Encoding, b.ChapterRule, boolToInt(b.InShelf), len(chapters), now, now)
		if err != nil {
			return 0, err
		}
		b.ID, err = res.LastInsertId()
		if err != nil {
			return 0, err
		}
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM chapters WHERE book_id = ?`, b.ID); err != nil {
		return 0, err
	}
	stmt, err := tx.PrepareContext(ctx, `
		INSERT INTO chapters(book_id, idx, title, depth, start_offset, end_offset, href, fragment, url, cached_at)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, 0)
	`)
	if err != nil {
		return 0, err
	}
	defer stmt.Close()
	for i, ch := range chapters {
		if _, err := stmt.ExecContext(ctx, b.ID, i, ch.Title, ch.Depth, ch.StartOffset, ch.EndOffset, ch.Href, ch.Fragment, ch.URL); err != nil {
			return 0, err
		}
	}

	_ = upsertBookFTS(ctx, tx, b.ID, b.Title, b.Author, b.Intro, b.RelPath)

	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return b.ID, nil
}

// UpsertOnlineBook inserts or updates an online sourced book without forcing it onto the shelf
// unless b.InShelf is true (existing books keep their current in_shelf state when previewed again).
func (s *Store) UpsertOnlineBook(ctx context.Context, b Book, chapters []Chapter) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	now := nowMillis()
	var existingID int64
	err = tx.QueryRowContext(ctx, `SELECT id FROM books WHERE kind='online' AND source_id = ? AND book_url = ?`,
		b.SourceID, b.BookURL).Scan(&existingID)
	if err == nil {
		b.ID = existingID
		var oldTitle, oldAuthor, oldIntro, oldRel string
		if err := tx.QueryRowContext(ctx, `SELECT title, author, intro, rel_path FROM books WHERE id = ?`, b.ID).
			Scan(&oldTitle, &oldAuthor, &oldIntro, &oldRel); err == nil {
			deleteBookFTS(ctx, tx, b.ID, oldTitle, oldAuthor, oldIntro, oldRel)
		}
		if b.InShelf {
			_, err = tx.ExecContext(ctx, `
				UPDATE books SET
					title = ?, author = ?, intro = ?, cover_url = ?, toc_url = ?,
					latest_chapter = ?, in_shelf = 1, chapter_count = ?, updated_at = ?
				WHERE id = ?
			`, b.Title, b.Author, b.Intro, b.CoverURL, b.TocURL, b.LatestChapter, len(chapters), now, b.ID)
		} else {
			_, err = tx.ExecContext(ctx, `
				UPDATE books SET
					title = ?, author = ?, intro = ?, cover_url = ?, toc_url = ?,
					latest_chapter = ?, chapter_count = ?, updated_at = ?
				WHERE id = ?
			`, b.Title, b.Author, b.Intro, b.CoverURL, b.TocURL, b.LatestChapter, len(chapters), now, b.ID)
		}
		if err != nil {
			return 0, err
		}
	} else {
		res, err := tx.ExecContext(ctx, `
			INSERT INTO books(
				kind, format, title, author, intro, cover_url,
				source_id, book_url, toc_url, latest_chapter,
				in_shelf, missing, chapter_count, added_at, updated_at
			) VALUES('online', 'online', ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?, ?)
		`, b.Title, b.Author, b.Intro, b.CoverURL,
			b.SourceID, b.BookURL, b.TocURL, b.LatestChapter, boolToInt(b.InShelf), len(chapters), now, now)
		if err != nil {
			return 0, err
		}
		b.ID, err = res.LastInsertId()
		if err != nil {
			return 0, err
		}
	}

	if len(chapters) > 0 {
		if err := replaceOnlineChaptersTx(ctx, tx, b.ID, chapters); err != nil {
			return 0, err
		}
	}
	_ = upsertBookFTS(ctx, tx, b.ID, b.Title, b.Author, b.Intro, b.BookURL)

	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return b.ID, nil
}

// ReplaceBookChapters replaces chapters for an online book, preserving cached content for matching URLs.
func (s *Store) ReplaceBookChapters(ctx context.Context, bookID int64, chapters []Chapter, latestChapter string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := replaceOnlineChaptersTx(ctx, tx, bookID, chapters); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE books SET chapter_count = ?, latest_chapter = ?, updated_at = ? WHERE id = ?`,
		len(chapters), latestChapter, nowMillis(), bookID)
	if err != nil {
		return err
	}
	return tx.Commit()
}

func replaceOnlineChaptersTx(ctx context.Context, tx *sql.Tx, bookID int64, chapters []Chapter) error {
	cached := make(map[string]struct {
		content string
		at      int64
	})
	rows, err := tx.QueryContext(ctx, `SELECT url, cached_content, cached_at FROM chapters WHERE book_id = ? AND cached_content IS NOT NULL`, bookID)
	if err == nil {
		for rows.Next() {
			var u, c string
			var at int64
			if err := rows.Scan(&u, &c, &at); err == nil && u != "" {
				cached[u] = struct {
					content string
					at      int64
				}{content: c, at: at}
			}
		}
		_ = rows.Close()
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM chapters WHERE book_id = ?`, bookID); err != nil {
		return err
	}
	stmt, err := tx.PrepareContext(ctx, `
		INSERT INTO chapters(book_id, idx, title, depth, url, cached_content, cached_at)
		VALUES(?, ?, ?, ?, ?, ?, ?)
	`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for i, ch := range chapters {
		var cc any
		var at int64
		if prev, ok := cached[ch.URL]; ok {
			cc = prev.content
			at = prev.at
		}
		if _, err := stmt.ExecContext(ctx, bookID, i, ch.Title, ch.Depth, ch.URL, cc, at); err != nil {
			return err
		}
	}
	return nil
}

// SwitchOnlineBookSource updates a book's source, book/toc URLs, chapters, and remapped progress atomically.
func (s *Store) SwitchOnlineBookSource(ctx context.Context, bookID, sourceID int64, bookURL, tocURL, latestChapter string, chapters []Chapter, newChapterIdx int) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	now := nowMillis()
	if _, err := tx.ExecContext(ctx, `
		UPDATE books SET source_id = ?, book_url = ?, toc_url = ?, latest_chapter = ?, chapter_count = ?, updated_at = ?
		WHERE id = ?
	`, sourceID, bookURL, tocURL, latestChapter, len(chapters), now, bookID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM chapters WHERE book_id = ?`, bookID); err != nil {
		return err
	}
	stmt, err := tx.PrepareContext(ctx, `
		INSERT INTO chapters(book_id, idx, title, depth, url, cached_at)
		VALUES(?, ?, ?, ?, ?, 0)
	`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for i, ch := range chapters {
		if _, err := stmt.ExecContext(ctx, bookID, i, ch.Title, ch.Depth, ch.URL); err != nil {
			return err
		}
	}
	if newChapterIdx >= 0 && newChapterIdx < len(chapters) {
		pct := float64(newChapterIdx+1) / float64(len(chapters)) * 100
		_, err = tx.ExecContext(ctx, `
			INSERT INTO reading_progress(book_id, chapter_index, paragraph_index, char_offset, percent, chapter_title, version, updated_at)
			VALUES(?, ?, 0, 0, ?, ?, 1, ?)
			ON CONFLICT(book_id) DO UPDATE SET
				chapter_index = excluded.chapter_index,
				paragraph_index = 0,
				char_offset = 0,
				percent = excluded.percent,
				chapter_title = excluded.chapter_title,
				version = reading_progress.version + 1,
				updated_at = excluded.updated_at
		`, bookID, newChapterIdx, pct, chapters[newChapterIdx].Title, now)
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) MarkLocalBookMissing(ctx context.Context, id int64, missing bool) error {
	_, err := s.db.ExecContext(ctx, `UPDATE books SET missing = ?, updated_at = ? WHERE id = ?`, boolToInt(missing), nowMillis(), id)
	return err
}

func (s *Store) UpdateBookMeta(ctx context.Context, id int64, title, author, intro *string, inShelf *bool) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var curTitle, curAuthor, curIntro, curRel string
	var curShelf int
	err = tx.QueryRowContext(ctx, `SELECT title, author, intro, rel_path, in_shelf FROM books WHERE id = ?`, id).
		Scan(&curTitle, &curAuthor, &curIntro, &curRel, &curShelf)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	newTitle, newAuthor, newIntro, newShelf := curTitle, curAuthor, curIntro, curShelf
	if title != nil {
		newTitle = strings.TrimSpace(*title)
	}
	if author != nil {
		newAuthor = strings.TrimSpace(*author)
	}
	if intro != nil {
		newIntro = strings.TrimSpace(*intro)
	}
	if inShelf != nil {
		newShelf = boolToInt(*inShelf)
	}
	deleteBookFTS(ctx, tx, id, curTitle, curAuthor, curIntro, curRel)
	_, err = tx.ExecContext(ctx, `
		UPDATE books SET title = ?, author = ?, intro = ?, in_shelf = ?, updated_at = ? WHERE id = ?
	`, newTitle, newAuthor, newIntro, newShelf, nowMillis(), id)
	if err != nil {
		return err
	}
	_ = upsertBookFTS(ctx, tx, id, newTitle, newAuthor, newIntro, curRel)
	return tx.Commit()
}

func (s *Store) DeleteBook(ctx context.Context, id int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var title, author, intro, rel string
	if err := tx.QueryRowContext(ctx, `SELECT title, author, intro, rel_path FROM books WHERE id = ?`, id).
		Scan(&title, &author, &intro, &rel); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	deleteBookFTS(ctx, tx, id, title, author, intro, rel)
	if _, err := tx.ExecContext(ctx, `DELETE FROM books WHERE id = ?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) CleanupMissingBooks(ctx context.Context) (int64, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, title, author, intro, rel_path FROM books WHERE missing = 1`)
	if err != nil {
		return 0, err
	}
	type ftsEntry struct {
		id                         int64
		title, author, intro, rel  string
	}
	var entries []ftsEntry
	for rows.Next() {
		var e ftsEntry
		if err := rows.Scan(&e.id, &e.title, &e.author, &e.intro, &e.rel); err == nil {
			entries = append(entries, e)
		}
	}
	_ = rows.Close()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	for _, e := range entries {
		deleteBookFTS(ctx, tx, e.id, e.title, e.author, e.intro, e.rel)
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM books WHERE missing = 1`)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, tx.Commit()
}

// CleanupTrialOnlineBooks removes online preview books that were never added to the bookshelf.
// Local files and books with in_shelf = 1 are never touched.
func (s *Store) CleanupTrialOnlineBooks(ctx context.Context) (int64, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, title, author, intro, rel_path FROM books WHERE kind = 'online' AND in_shelf = 0`)
	if err != nil {
		return 0, err
	}
	type ftsEntry struct {
		id                        int64
		title, author, intro, rel string
	}
	var entries []ftsEntry
	for rows.Next() {
		var e ftsEntry
		if err := rows.Scan(&e.id, &e.title, &e.author, &e.intro, &e.rel); err == nil {
			entries = append(entries, e)
		}
	}
	_ = rows.Close()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	for _, e := range entries {
		deleteBookFTS(ctx, tx, e.id, e.title, e.author, e.intro, e.rel)
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM books WHERE kind = 'online' AND in_shelf = 0`)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, tx.Commit()
}

// --- Chapters ---

func (s *Store) ListChapters(ctx context.Context, bookID int64) ([]Chapter, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, book_id, idx, title, depth, start_offset, end_offset, href, fragment, url, cached_at
		FROM chapters WHERE book_id = ? ORDER BY idx ASC
	`, bookID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Chapter, 0)
	for rows.Next() {
		var c Chapter
		if err := rows.Scan(&c.ID, &c.BookID, &c.Idx, &c.Title, &c.Depth, &c.StartOffset, &c.EndOffset, &c.Href, &c.Fragment, &c.URL, &c.CachedAt); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) GetChapter(ctx context.Context, bookID int64, idx int) (Chapter, error) {
	var c Chapter
	var cc sql.NullString
	err := s.db.QueryRowContext(ctx, `
		SELECT id, book_id, idx, title, depth, start_offset, end_offset, href, fragment, url, cached_content, cached_at
		FROM chapters WHERE book_id = ? AND idx = ?
	`, bookID, idx).Scan(&c.ID, &c.BookID, &c.Idx, &c.Title, &c.Depth, &c.StartOffset, &c.EndOffset, &c.Href, &c.Fragment, &c.URL, &cc, &c.CachedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return c, ErrNotFound
	}
	if cc.Valid {
		v := cc.String
		c.CachedContent = &v
	}
	return c, err
}

func (s *Store) CacheChapterContent(ctx context.Context, bookID int64, idx int, content string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE chapters SET cached_content = ?, cached_at = ? WHERE book_id = ? AND idx = ?`,
		content, nowMillis(), bookID, idx)
	return err
}

func (s *Store) BookHasOversizedChapters(ctx context.Context, bookID int64, maxBytes int64) (bool, error) {
	var exists int
	err := s.db.QueryRowContext(ctx, `
		SELECT EXISTS(SELECT 1 FROM chapters WHERE book_id = ? AND (end_offset - start_offset) > ?)
	`, bookID, maxBytes).Scan(&exists)
	return exists != 0, err
}

// RemapProgress updates reading_progress chapter mapping without bumping updated_at out of order.
func (s *Store) RemapProgress(ctx context.Context, bookID int64, chapterIdx, paragraphIdx, charOffset int, percent float64, title string) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE reading_progress
		SET chapter_index = ?, paragraph_index = ?, char_offset = ?, percent = ?, chapter_title = ?, version = version + 1
		WHERE book_id = ?
	`, chapterIdx, paragraphIdx, charOffset, percent, title, bookID)
	return err
}

// --- Progress & Bookmarks ---

func (s *Store) GetProgress(ctx context.Context, bookID int64) (ReadingProgress, error) {
	var p ReadingProgress
	err := s.db.QueryRowContext(ctx, `
		SELECT book_id, chapter_index, paragraph_index, char_offset, percent, chapter_title, device_name, version, updated_at
		FROM reading_progress WHERE book_id = ?
	`, bookID).Scan(&p.BookID, &p.ChapterIndex, &p.ParagraphIndex, &p.CharOffset, &p.Percent, &p.ChapterTitle, &p.DeviceName, &p.Version, &p.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return ReadingProgress{BookID: bookID}, nil
	}
	return p, err
}

// SaveProgress updates reading progress using last-write-wins by updated_at (if incoming ts is newer or zero).
func (s *Store) SaveProgress(ctx context.Context, p ReadingProgress) (ReadingProgress, bool, error) {
	now := nowMillis()
	if p.UpdatedAt <= 0 {
		p.UpdatedAt = now
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return p, false, err
	}
	defer func() { _ = tx.Rollback() }()

	var curUpdated, curVersion int64
	err = tx.QueryRowContext(ctx, `SELECT updated_at, version FROM reading_progress WHERE book_id = ?`, p.BookID).
		Scan(&curUpdated, &curVersion)
	if err == nil && p.UpdatedAt < curUpdated {
		// Stale client update: keep server state and report updated=false.
		var cur ReadingProgress
		_ = tx.QueryRowContext(ctx, `
			SELECT book_id, chapter_index, paragraph_index, char_offset, percent, chapter_title, device_name, version, updated_at
			FROM reading_progress WHERE book_id = ?
		`, p.BookID).Scan(&cur.BookID, &cur.ChapterIndex, &cur.ParagraphIndex, &cur.CharOffset, &cur.Percent, &cur.ChapterTitle, &cur.DeviceName, &cur.Version, &cur.UpdatedAt)
		return cur, false, nil
	}

	nextVersion := curVersion + 1
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return p, false, err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO reading_progress(book_id, chapter_index, paragraph_index, char_offset, percent, chapter_title, device_name, version, updated_at)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(book_id) DO UPDATE SET
			chapter_index = excluded.chapter_index,
			paragraph_index = excluded.paragraph_index,
			char_offset = excluded.char_offset,
			percent = excluded.percent,
			chapter_title = excluded.chapter_title,
			device_name = excluded.device_name,
			version = excluded.version,
			updated_at = excluded.updated_at
	`, p.BookID, p.ChapterIndex, p.ParagraphIndex, p.CharOffset, p.Percent, p.ChapterTitle, p.DeviceName, nextVersion, p.UpdatedAt); err != nil {
		return p, false, err
	}
	_, _ = tx.ExecContext(ctx, `UPDATE books SET last_read_at = MAX(last_read_at, ?), updated_at = ? WHERE id = ?`, p.UpdatedAt, now, p.BookID)
	p.Version = nextVersion
	return p, true, tx.Commit()
}

func (s *Store) ListBookmarks(ctx context.Context, bookID int64) ([]Bookmark, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, book_id, chapter_index, paragraph_index, excerpt, note, created_at
		FROM bookmarks WHERE book_id = ? ORDER BY chapter_index ASC, paragraph_index ASC, created_at DESC
	`, bookID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Bookmark, 0)
	for rows.Next() {
		var bm Bookmark
		if err := rows.Scan(&bm.ID, &bm.BookID, &bm.ChapterIndex, &bm.ParagraphIndex, &bm.Excerpt, &bm.Note, &bm.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, bm)
	}
	return out, rows.Err()
}

func (s *Store) AddBookmark(ctx context.Context, bm Bookmark) (Bookmark, error) {
	bm.CreatedAt = nowMillis()
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO bookmarks(book_id, chapter_index, paragraph_index, excerpt, note, created_at)
		VALUES(?, ?, ?, ?, ?, ?)
	`, bm.BookID, bm.ChapterIndex, bm.ParagraphIndex, bm.Excerpt, bm.Note, bm.CreatedAt)
	if err != nil {
		return bm, err
	}
	bm.ID, err = res.LastInsertId()
	return bm, err
}

func (s *Store) DeleteBookmark(ctx context.Context, bookID, bmID int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM bookmarks WHERE id = ? AND book_id = ?`, bmID, bookID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// --- Settings ---

func (s *Store) GetSetting(ctx context.Context, key string) (string, int64, error) {
	var val string
	var ts int64
	err := s.db.QueryRowContext(ctx, `SELECT value_json, updated_at FROM settings WHERE key = ?`, key).Scan(&val, &ts)
	if errors.Is(err, sql.ErrNoRows) {
		return "", 0, ErrNotFound
	}
	return val, ts, err
}

func (s *Store) SetSetting(ctx context.Context, key, valueJSON string) (int64, error) {
	now := nowMillis()
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO settings(key, value_json, updated_at) VALUES(?, ?, ?)
		ON CONFLICT(key) DO UPDATE SET value_json = excluded.value_json, updated_at = excluded.updated_at
	`, key, valueJSON, now)
	return now, err
}

// --- Custom Fonts ---

func (s *Store) ListCustomFonts(ctx context.Context) ([]CustomFont, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, name, family, filename, format, file_size, created_at
		FROM custom_fonts ORDER BY id ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]CustomFont, 0)
	for rows.Next() {
		var f CustomFont
		if err := rows.Scan(&f.ID, &f.Name, &f.Family, &f.Filename, &f.Format, &f.FileSize, &f.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func (s *Store) GetCustomFont(ctx context.Context, id int64) (CustomFont, error) {
	var f CustomFont
	err := s.db.QueryRowContext(ctx, `
		SELECT id, name, family, filename, format, file_size, created_at
		FROM custom_fonts WHERE id = ?
	`, id).Scan(&f.ID, &f.Name, &f.Family, &f.Filename, &f.Format, &f.FileSize, &f.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return f, ErrNotFound
	}
	return f, err
}

func (s *Store) AddCustomFont(ctx context.Context, f CustomFont) (CustomFont, error) {
	f.CreatedAt = nowMillis()
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO custom_fonts(name, family, filename, format, file_size, created_at)
		VALUES(?, ?, ?, ?, ?, ?)
	`, f.Name, f.Family, f.Filename, f.Format, f.FileSize, f.CreatedAt)
	if err != nil {
		return f, err
	}
	f.ID, err = res.LastInsertId()
	return f, err
}

func (s *Store) DeleteCustomFont(ctx context.Context, id int64) (CustomFont, error) {
	f, err := s.GetCustomFont(ctx, id)
	if err != nil {
		return f, err
	}
	_, err = s.db.ExecContext(ctx, `DELETE FROM custom_fonts WHERE id = ?`, id)
	return f, err
}

// --- Reading Stats ---

func (s *Store) AddReadingSeconds(ctx context.Context, day string, delta int64) error {
	if delta <= 0 {
		return nil
	}
	if delta > 300 {
		delta = 300
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO reading_stats(day, seconds, updated_at) VALUES(?, ?, ?)
		ON CONFLICT(day) DO UPDATE SET seconds = reading_stats.seconds + excluded.seconds, updated_at = excluded.updated_at
	`, day, delta, nowMillis())
	return err
}

func (s *Store) ListReadingStats(ctx context.Context, days int) ([]DailyStat, int64, error) {
	if days <= 0 {
		days = 30
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT day, seconds, updated_at FROM reading_stats ORDER BY day DESC LIMIT ?
	`, days)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := make([]DailyStat, 0)
	for rows.Next() {
		var d DailyStat
		if err := rows.Scan(&d.Day, &d.Seconds, &d.UpdatedAt); err != nil {
			return nil, 0, err
		}
		out = append(out, d)
	}
	var total int64
	_ = s.db.QueryRowContext(ctx, `SELECT COALESCE(SUM(seconds), 0) FROM reading_stats`).Scan(&total)
	return out, total, rows.Err()
}

// --- Book Sources ---

func (s *Store) UpsertBookSource(ctx context.Context, rec BookSourceRecord) (BookSourceRecord, bool, error) {
	reasonsJSON, _ := json.Marshal(rec.UnsupportedReasons)
	if len(rec.UnsupportedReasons) == 0 {
		reasonsJSON = []byte("[]")
	}
	now := nowMillis()
	var existingID int64
	err := s.db.QueryRowContext(ctx, `SELECT id FROM book_sources WHERE source_url = ?`, rec.SourceURL).Scan(&existingID)
	if err == nil {
		rec.ID = existingID
		_, err = s.db.ExecContext(ctx, `
			UPDATE book_sources SET
				name = ?, source_group = ?, source_type = ?, enabled = ?,
				supported = ?, unsupported_reasons = ?, raw_json = ?, weight = ?, updated_at = ?
			WHERE id = ?
		`, rec.Name, rec.SourceGroup, rec.SourceType, boolToInt(rec.Enabled),
			boolToInt(rec.Supported), string(reasonsJSON), rec.RawJSON, rec.Weight, now, rec.ID)
		rec.UpdatedAt = now
		return rec, false, err
	}
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO book_sources(
			source_url, name, source_group, source_type, enabled,
			supported, unsupported_reasons, raw_json, weight, created_at, updated_at
		) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, rec.SourceURL, rec.Name, rec.SourceGroup, rec.SourceType, boolToInt(rec.Enabled),
		boolToInt(rec.Supported), string(reasonsJSON), rec.RawJSON, rec.Weight, now, now)
	if err != nil {
		return rec, false, err
	}
	rec.ID, err = res.LastInsertId()
	rec.CreatedAt = now
	rec.UpdatedAt = now
	return rec, true, err
}

func scanBookSource(scanner interface{ Scan(...any) error }) (BookSourceRecord, error) {
	var r BookSourceRecord
	var enabled, supported int
	var reasonsStr string
	err := scanner.Scan(&r.ID, &r.SourceURL, &r.Name, &r.SourceGroup, &r.SourceType, &enabled, &supported,
		&reasonsStr, &r.RawJSON, &r.Weight, &r.LastCheckStatus, &r.LastCheckAt, &r.CreatedAt, &r.UpdatedAt)
	r.Enabled = enabled != 0
	r.Supported = supported != 0
	_ = json.Unmarshal([]byte(reasonsStr), &r.UnsupportedReasons)
	if r.UnsupportedReasons == nil {
		r.UnsupportedReasons = []string{}
	}
	return r, err
}

func (s *Store) ListBookSources(ctx context.Context, onlyEnabledSupported bool) ([]BookSourceRecord, error) {
	q := `SELECT id, source_url, name, source_group, source_type, enabled, supported, unsupported_reasons, raw_json, weight, last_check_status, last_check_at, created_at, updated_at FROM book_sources`
	if onlyEnabledSupported {
		q += ` WHERE enabled = 1 AND supported = 1`
	}
	q += ` ORDER BY weight DESC, id ASC`
	rows, err := s.db.QueryContext(ctx, q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]BookSourceRecord, 0)
	for rows.Next() {
		r, err := scanBookSource(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) GetBookSource(ctx context.Context, id int64) (BookSourceRecord, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT id, source_url, name, source_group, source_type, enabled, supported, unsupported_reasons, raw_json, weight, last_check_status, last_check_at, created_at, updated_at
		FROM book_sources WHERE id = ?
	`, id)
	r, err := scanBookSource(row)
	if errors.Is(err, sql.ErrNoRows) {
		return r, ErrNotFound
	}
	return r, err
}

func (s *Store) UpdateBookSourceState(ctx context.Context, id int64, enabled *bool, weight *int, group *string) error {
	src, err := s.GetBookSource(ctx, id)
	if err != nil {
		return err
	}
	en := src.Enabled
	wt := src.Weight
	gp := src.SourceGroup
	if enabled != nil {
		// Prevent enabling unsupported sources.
		if *enabled && !src.Supported {
			return fmt.Errorf("cannot enable unsupported source")
		}
		en = *enabled
	}
	if weight != nil {
		wt = *weight
	}
	if group != nil {
		gp = strings.TrimSpace(*group)
	}
	_, err = s.db.ExecContext(ctx, `UPDATE book_sources SET enabled = ?, weight = ?, source_group = ?, updated_at = ? WHERE id = ?`,
		boolToInt(en), wt, gp, nowMillis(), id)
	return err
}

func (s *Store) UpdateBookSourceCheck(ctx context.Context, id int64, status string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE book_sources SET last_check_status = ?, last_check_at = ? WHERE id = ?`,
		status, nowMillis(), id)
	return err
}

func (s *Store) UpdateBookSourceSupport(ctx context.Context, id int64, supported bool, reasons []string) error {
	reasonsJSON, _ := json.Marshal(reasons)
	if len(reasons) == 0 {
		reasonsJSON = []byte("[]")
	}
	enabledClause := ""
	if !supported {
		enabledClause = ", enabled = 0"
	}
	_, err := s.db.ExecContext(ctx, `UPDATE book_sources SET supported = ?, unsupported_reasons = ?, updated_at = ?`+enabledClause+` WHERE id = ?`,
		boolToInt(supported), string(reasonsJSON), nowMillis(), id)
	return err
}

func (s *Store) EnableAllSupportedSources(ctx context.Context) (int64, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE book_sources SET enabled = 1, updated_at = ? WHERE supported = 1 AND enabled = 0`, nowMillis())
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (s *Store) DeleteBookSource(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM book_sources WHERE id = ?`, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// --- Purify Rules ---

func (s *Store) ListPurifyRules(ctx context.Context, onlyEnabled bool) ([]PurifyRuleRecord, error) {
	q := `SELECT id, name, group_name, pattern, replacement, is_regex, scope_title, scope_content, enabled, order_idx, created_at FROM purify_rules`
	if onlyEnabled {
		q += ` WHERE enabled = 1`
	}
	q += ` ORDER BY order_idx ASC, id ASC`
	rows, err := s.db.QueryContext(ctx, q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]PurifyRuleRecord, 0)
	for rows.Next() {
		var r PurifyRuleRecord
		var isRe, scTitle, scContent, enabled int
		if err := rows.Scan(&r.ID, &r.Name, &r.GroupName, &r.Pattern, &r.Replacement, &isRe, &scTitle, &scContent, &enabled, &r.OrderIdx, &r.CreatedAt); err != nil {
			return nil, err
		}
		r.IsRegex = isRe != 0
		r.ScopeTitle = scTitle != 0
		r.ScopeContent = scContent != 0
		r.Enabled = enabled != 0
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) AddPurifyRule(ctx context.Context, r PurifyRuleRecord) (PurifyRuleRecord, error) {
	r.CreatedAt = nowMillis()
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO purify_rules(name, group_name, pattern, replacement, is_regex, scope_title, scope_content, enabled, order_idx, created_at)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, r.Name, r.GroupName, r.Pattern, r.Replacement, boolToInt(r.IsRegex), boolToInt(r.ScopeTitle), boolToInt(r.ScopeContent), boolToInt(r.Enabled), r.OrderIdx, r.CreatedAt)
	if err != nil {
		return r, err
	}
	r.ID, err = res.LastInsertId()
	return r, err
}

func (s *Store) UpdatePurifyRule(ctx context.Context, r PurifyRuleRecord) error {
	res, err := s.db.ExecContext(ctx, `
		UPDATE purify_rules SET
			name = ?, group_name = ?, pattern = ?, replacement = ?,
			is_regex = ?, scope_title = ?, scope_content = ?, enabled = ?, order_idx = ?
		WHERE id = ?
	`, r.Name, r.GroupName, r.Pattern, r.Replacement, boolToInt(r.IsRegex), boolToInt(r.ScopeTitle), boolToInt(r.ScopeContent), boolToInt(r.Enabled), r.OrderIdx, r.ID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) DeletePurifyRule(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM purify_rules WHERE id = ?`, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

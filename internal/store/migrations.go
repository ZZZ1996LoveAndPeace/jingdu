package store

const schemaSQL = `
CREATE TABLE IF NOT EXISTS library_roots (
	id           INTEGER PRIMARY KEY AUTOINCREMENT,
	name         TEXT NOT NULL,
	path         TEXT NOT NULL UNIQUE,
	enabled      INTEGER NOT NULL DEFAULT 1,
	last_scan_at INTEGER NOT NULL DEFAULT 0,
	created_at   INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS book_sources (
	id                  INTEGER PRIMARY KEY AUTOINCREMENT,
	source_url          TEXT NOT NULL UNIQUE,
	name                TEXT NOT NULL,
	source_group        TEXT NOT NULL DEFAULT '',
	source_type         INTEGER NOT NULL DEFAULT 0,
	enabled             INTEGER NOT NULL DEFAULT 1,
	supported           INTEGER NOT NULL DEFAULT 1,
	unsupported_reasons TEXT NOT NULL DEFAULT '[]',
	raw_json            TEXT NOT NULL,
	weight              INTEGER NOT NULL DEFAULT 0,
	last_check_status   TEXT NOT NULL DEFAULT '',
	last_check_at       INTEGER NOT NULL DEFAULT 0,
	created_at          INTEGER NOT NULL,
	updated_at          INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS books (
	id             INTEGER PRIMARY KEY AUTOINCREMENT,
	kind           TEXT NOT NULL,
	format         TEXT NOT NULL,
	title          TEXT NOT NULL,
	author         TEXT NOT NULL DEFAULT '',
	intro          TEXT NOT NULL DEFAULT '',
	cover_path     TEXT NOT NULL DEFAULT '',
	cover_url      TEXT NOT NULL DEFAULT '',
	root_id        INTEGER REFERENCES library_roots(id) ON DELETE SET NULL,
	rel_path       TEXT NOT NULL DEFAULT '',
	file_size      INTEGER NOT NULL DEFAULT 0,
	mtime_ns       INTEGER NOT NULL DEFAULT 0,
	content_hash   TEXT NOT NULL DEFAULT '',
	encoding       TEXT NOT NULL DEFAULT '',
	chapter_rule   TEXT NOT NULL DEFAULT '',
	source_id      INTEGER REFERENCES book_sources(id) ON DELETE SET NULL,
	book_url       TEXT NOT NULL DEFAULT '',
	toc_url        TEXT NOT NULL DEFAULT '',
	latest_chapter TEXT NOT NULL DEFAULT '',
	in_shelf       INTEGER NOT NULL DEFAULT 0,
	missing        INTEGER NOT NULL DEFAULT 0,
	chapter_count  INTEGER NOT NULL DEFAULT 0,
	last_read_at   INTEGER NOT NULL DEFAULT 0,
	added_at       INTEGER NOT NULL,
	updated_at     INTEGER NOT NULL
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_books_local_path
	ON books(root_id, rel_path) WHERE kind = 'local';

CREATE UNIQUE INDEX IF NOT EXISTS idx_books_online_url
	ON books(source_id, book_url) WHERE kind = 'online';

CREATE INDEX IF NOT EXISTS idx_books_hash
	ON books(content_hash) WHERE content_hash != '';

CREATE INDEX IF NOT EXISTS idx_books_shelf_recent
	ON books(in_shelf, last_read_at DESC);

CREATE TABLE IF NOT EXISTS chapters (
	id             INTEGER PRIMARY KEY AUTOINCREMENT,
	book_id        INTEGER NOT NULL REFERENCES books(id) ON DELETE CASCADE,
	idx            INTEGER NOT NULL,
	title          TEXT NOT NULL,
	depth          INTEGER NOT NULL DEFAULT 0,
	start_offset   INTEGER NOT NULL DEFAULT 0,
	end_offset     INTEGER NOT NULL DEFAULT 0,
	href           TEXT NOT NULL DEFAULT '',
	fragment       TEXT NOT NULL DEFAULT '',
	url            TEXT NOT NULL DEFAULT '',
	cached_content TEXT,
	cached_at      INTEGER NOT NULL DEFAULT 0,
	UNIQUE(book_id, idx)
);

CREATE INDEX IF NOT EXISTS idx_chapters_book_idx ON chapters(book_id, idx);

CREATE TABLE IF NOT EXISTS reading_progress (
	book_id         INTEGER PRIMARY KEY REFERENCES books(id) ON DELETE CASCADE,
	chapter_index   INTEGER NOT NULL DEFAULT 0,
	paragraph_index INTEGER NOT NULL DEFAULT 0,
	char_offset     INTEGER NOT NULL DEFAULT 0,
	percent         REAL NOT NULL DEFAULT 0,
	chapter_title   TEXT NOT NULL DEFAULT '',
	device_name     TEXT NOT NULL DEFAULT '',
	version         INTEGER NOT NULL DEFAULT 1,
	updated_at      INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS bookmarks (
	id              INTEGER PRIMARY KEY AUTOINCREMENT,
	book_id         INTEGER NOT NULL REFERENCES books(id) ON DELETE CASCADE,
	chapter_index   INTEGER NOT NULL,
	paragraph_index INTEGER NOT NULL DEFAULT 0,
	excerpt         TEXT NOT NULL,
	note            TEXT NOT NULL DEFAULT '',
	created_at      INTEGER NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_bookmarks_book ON bookmarks(book_id, created_at DESC);

CREATE TABLE IF NOT EXISTS settings (
	key        TEXT PRIMARY KEY,
	value_json TEXT NOT NULL,
	updated_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS custom_fonts (
	id         INTEGER PRIMARY KEY AUTOINCREMENT,
	name       TEXT NOT NULL,
	family     TEXT NOT NULL UNIQUE,
	filename   TEXT NOT NULL,
	format     TEXT NOT NULL,
	file_size  INTEGER NOT NULL,
	created_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS reading_stats (
	day        TEXT PRIMARY KEY,
	seconds    INTEGER NOT NULL DEFAULT 0,
	updated_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS purify_rules (
	id            INTEGER PRIMARY KEY AUTOINCREMENT,
	name          TEXT NOT NULL,
	group_name    TEXT NOT NULL DEFAULT '',
	pattern       TEXT NOT NULL,
	replacement   TEXT NOT NULL DEFAULT '',
	is_regex      INTEGER NOT NULL DEFAULT 1,
	scope_title   INTEGER NOT NULL DEFAULT 0,
	scope_content INTEGER NOT NULL DEFAULT 1,
	enabled       INTEGER NOT NULL DEFAULT 1,
	order_idx     INTEGER NOT NULL DEFAULT 0,
	created_at    INTEGER NOT NULL
);

CREATE VIRTUAL TABLE IF NOT EXISTS books_fts USING fts5(
	title,
	author,
	intro,
	rel_path,
	content='',
	tokenize='unicode61'
);
`

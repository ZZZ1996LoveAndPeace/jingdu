package store

// LibraryRoot represents a configured local book directory.
type LibraryRoot struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	Path       string `json:"path"`
	Enabled    bool   `json:"enabled"`
	LastScanAt int64  `json:"last_scan_at"`
	CreatedAt  int64  `json:"created_at"`
}

// Book represents either a local file (TXT/EPUB) or an online sourced novel.
type Book struct {
	ID            int64  `json:"id"`
	Kind          string `json:"kind"`   // "local" | "online"
	Format        string `json:"format"` // "txt" | "epub" | "online"
	Title         string `json:"title"`
	Author        string `json:"author"`
	Intro         string `json:"intro"`
	CoverPath     string `json:"cover_path"`
	CoverURL      string `json:"cover_url"`
	RootID        *int64 `json:"root_id,omitempty"`
	RelPath       string `json:"rel_path"`
	FileSize      int64  `json:"file_size"`
	MtimeNS       int64  `json:"mtime_ns"`
	ContentHash   string `json:"content_hash"`
	Encoding      string `json:"encoding"`
	ChapterRule   string `json:"chapter_rule"`
	SourceID      *int64 `json:"source_id,omitempty"`
	SourceName    string `json:"source_name,omitempty"`
	BookURL       string `json:"book_url"`
	TocURL        string `json:"toc_url"`
	LatestChapter string `json:"latest_chapter"`
	InShelf       bool   `json:"in_shelf"`
	Missing       bool   `json:"missing"`
	ChapterCount  int    `json:"chapter_count"`
	LastReadAt    int64  `json:"last_read_at"`
	AddedAt       int64  `json:"added_at"`
	UpdatedAt     int64  `json:"updated_at"`

	// Optional joined progress summary for bookshelf/library cards.
	ProgressPercent      float64 `json:"progress_percent"`
	ProgressChapterIndex int     `json:"progress_chapter_index"`
	ProgressChapterTitle string  `json:"progress_chapter_title"`
	ProgressUpdatedAt    int64   `json:"progress_updated_at"`
}

// Chapter represents a single indexed chapter in a book.
type Chapter struct {
	ID            int64   `json:"id"`
	BookID        int64   `json:"book_id"`
	Idx           int     `json:"idx"`
	Title         string  `json:"title"`
	Depth         int     `json:"depth"`
	StartOffset   int64   `json:"start_offset"`
	EndOffset     int64   `json:"end_offset"`
	Href          string  `json:"href"`
	Fragment      string  `json:"fragment"`
	URL           string  `json:"url"`
	CachedContent *string `json:"-"`
	CachedAt      int64   `json:"cached_at"`
}

// ReadingProgress tracks cross-device reading position using semantic anchors.
type ReadingProgress struct {
	BookID         int64   `json:"book_id"`
	ChapterIndex   int     `json:"chapter_index"`
	ParagraphIndex int     `json:"paragraph_index"`
	CharOffset     int     `json:"char_offset"`
	Percent        float64 `json:"percent"`
	ChapterTitle   string  `json:"chapter_title"`
	DeviceName     string  `json:"device_name"`
	Version        int64   `json:"version"`
	UpdatedAt      int64   `json:"updated_at"`
}

// Bookmark represents a saved highlight/note at a book position.
type Bookmark struct {
	ID             int64  `json:"id"`
	BookID         int64  `json:"book_id"`
	ChapterIndex   int    `json:"chapter_index"`
	ParagraphIndex int    `json:"paragraph_index"`
	Excerpt        string `json:"excerpt"`
	Note           string `json:"note"`
	CreatedAt      int64  `json:"created_at"`
}

// CustomFont represents an uploaded font file synced across devices.
type CustomFont struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Family    string `json:"family"`
	Filename  string `json:"filename"`
	Format    string `json:"format"`
	FileSize  int64  `json:"file_size"`
	CreatedAt int64  `json:"created_at"`
}

// DailyStat records reading seconds per YYYY-MM-DD day.
type DailyStat struct {
	Day       string `json:"day"`
	Seconds   int64  `json:"seconds"`
	UpdatedAt int64  `json:"updated_at"`
}

// BookSourceRecord stores an imported Legado book source JSON and compatibility metadata.
type BookSourceRecord struct {
	ID                 int64    `json:"id"`
	SourceURL          string   `json:"source_url"`
	Name               string   `json:"name"`
	SourceGroup        string   `json:"source_group"`
	SourceType         int      `json:"source_type"`
	Enabled            bool     `json:"enabled"`
	Supported          bool     `json:"supported"`
	UnsupportedReasons []string `json:"unsupported_reasons"`
	RawJSON            string   `json:"raw_json"`
	Weight             int      `json:"weight"`
	LastCheckStatus    string   `json:"last_check_status"`
	LastCheckAt        int64    `json:"last_check_at"`
	CreatedAt          int64    `json:"created_at"`
	UpdatedAt          int64    `json:"updated_at"`
}

// PurifyRuleRecord stores a text replacement/purification rule.
type PurifyRuleRecord struct {
	ID           int64  `json:"id"`
	Name         string `json:"name"`
	GroupName    string `json:"group_name"`
	Pattern      string `json:"pattern"`
	Replacement  string `json:"replacement"`
	IsRegex      bool   `json:"is_regex"`
	ScopeTitle   bool   `json:"scope_title"`
	ScopeContent bool   `json:"scope_content"`
	Enabled      bool   `json:"enabled"`
	OrderIdx     int    `json:"order_idx"`
	CreatedAt    int64  `json:"created_at"`
}

// BookFilter defines query parameters for listing books.
type BookFilter struct {
	Kind     string // "", "local", "online"
	Format   string // "", "txt", "epub", "online"
	InShelf  *bool
	Missing  *bool
	ReadOnly bool
	Query    string
	Sort     string // "recent", "added", "title", "author", "format"
	Limit    int
	Offset   int
}

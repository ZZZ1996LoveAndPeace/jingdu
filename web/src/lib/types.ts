export interface LibraryRoot {
  id: number;
  name: string;
  path: string;
  enabled: boolean;
  last_scan_at: number;
  created_at: number;
}

export interface ScanStatus {
  running: boolean;
  total_files: number;
  processed: number;
  added: number;
  updated: number;
  skipped: number;
  relocated: number;
  missing: number;
  errors: number;
  last_error?: string;
  started_at: number;
  finished_at: number;
}

export interface Book {
  id: number;
  kind: 'local' | 'online';
  format: 'txt' | 'epub' | 'online';
  title: string;
  author: string;
  intro: string;
  cover_path: string;
  cover_url: string;
  root_id?: number;
  rel_path: string;
  file_size: number;
  mtime_ns: number;
  encoding: string;
  chapter_rule: string;
  source_id?: number;
  source_name?: string;
  book_url: string;
  toc_url: string;
  latest_chapter: string;
  in_shelf: boolean;
  missing: boolean;
  chapter_count: number;
  last_read_at: number;
  added_at: number;
  updated_at: number;
  progress_percent: number;
  progress_chapter_index: number;
  progress_chapter_title: string;
  progress_updated_at: number;
}

export interface ChapterMeta {
  id: number;
  book_id: number;
  idx: number;
  title: string;
  depth: number;
  href: string;
  fragment: string;
  url: string;
  cached_at: number;
}

export interface ChapterPayload {
  book_id: number;
  format: 'txt' | 'epub' | 'online';
  chapter_index: number;
  chapter_count: number;
  title: string;
  encoding?: string;
  href?: string;
  fragment?: string;
  paragraphs?: string[];
  html?: string;
  cached?: boolean;
}

export interface ReadingProgress {
  book_id: number;
  chapter_index: number;
  paragraph_index: number;
  char_offset: number;
  percent: number;
  chapter_title: string;
  device_name: string;
  version: number;
  updated_at: number;
}

export interface Bookmark {
  id: number;
  book_id: number;
  chapter_index: number;
  paragraph_index: number;
  excerpt: string;
  note: string;
  created_at: number;
}

export type ReaderTheme = 'light' | 'sepia' | 'green' | 'dark' | 'oled';

export interface ReaderSettings {
  theme: ReaderTheme;
  fontFamily: string;
  fontSize: number;
  lineHeight: number;
  paragraphSpacing: number;
  marginX: number;
  maxWidth: number;
  readingMode: 'scroll' | 'paginated';
  epubOverrideStyle: boolean;
}

export interface CustomFont {
  id: number;
  name: string;
  family: string;
  filename: string;
  format: string;
  file_size: number;
  created_at: number;
}

export interface DailyStat {
  day: string;
  seconds: number;
  updated_at: number;
}

export interface ReadingStatsResponse {
  today_seconds: number;
  week_seconds: number;
  total_seconds: number;
  days: DailyStat[];
}

export interface BookSourceRecord {
  id: number;
  source_url: string;
  name: string;
  source_group: string;
  source_type: number;
  enabled: boolean;
  supported: boolean;
  unsupported_reasons: string[];
  raw_json: string;
  weight: number;
  last_check_status: string;
  last_check_at: number;
  created_at: number;
  updated_at: number;
}

export interface SearchResultItem {
  source_id: number;
  source_name: string;
  title: string;
  author: string;
  intro: string;
  kind: string;
  latest_chapter: string;
  cover_url: string;
  book_url: string;
}

export interface DiagnosticStep {
  step: string;
  ok: boolean;
  duration_ms: number;
  summary?: string;
  error?: string;
}

export interface PurifyRule {
  id: number;
  name: string;
  group_name: string;
  pattern: string;
  replacement: string;
  is_regex: boolean;
  scope_title: boolean;
  scope_content: boolean;
  enabled: boolean;
  order_idx: number;
  created_at: number;
}

export interface SearchHit {
  chapter_index: number;
  chapter_title: string;
  paragraph_index: number;
  snippet: string;
  book_id?: number;
  book_title?: string;
  format?: string;
}

export const DEFAULT_SETTINGS: ReaderSettings = {
  theme: 'sepia',
  fontFamily: 'system',
  fontSize: 18,
  lineHeight: 1.85,
  paragraphSpacing: 1.0,
  marginX: 24,
  maxWidth: 760,
  readingMode: 'scroll',
  epubOverrideStyle: true,
};

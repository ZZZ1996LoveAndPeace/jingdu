import type {
  Book,
  BookSourceRecord,
  Bookmark,
  ChapterMeta,
  ChapterPayload,
  CustomFont,
  DiagnosticStep,
  LibraryRoot,
  PurifyRule,
  ReaderSettings,
  ReadingProgress,
  ReadingStatsResponse,
  ScanStatus,
  SearchHit,
  SearchResultItem,
} from './types';

export class APIError extends Error {
  status: number;
  constructor(message: string, status: number) {
    super(message);
    this.status = status;
  }
}

let onAuthExpired: (() => void) | null = null;
export function setAuthExpiredHandler(fn: () => void) {
  onAuthExpired = fn;
}

export function getBasePath(): string {
  const meta = document.querySelector('meta[name="reader-base"]');
  const raw = (meta?.getAttribute('content') || '').trim();
  if (!raw || raw === '/') return '';
  return '/' + raw.replace(/^\/+|\/+$/g, '');
}

export function apiUrl(path: string): string {
  const base = getBasePath();
  if (path.startsWith('/')) return `${base}${path}`;
  return `${base}/${path}`;
}

async function req<T>(path: string, init?: RequestInit): Promise<T> {
  const headers = new Headers(init?.headers || {});
  if (init?.body && !(init.body instanceof FormData) && !headers.has('Content-Type')) {
    headers.set('Content-Type', 'application/json');
  }
  const url = apiUrl(path);
  const resp = await fetch(url, { ...init, headers, credentials: 'same-origin' });

  // Detect Cloudflare Access session expiration (redirect or 200 HTML login page).
  // Do NOT misclassify gateway 502/504/500 HTML error pages as auth expiry!
  const ct = (resp.headers.get('content-type') || '').toLowerCase();
  if (resp.redirected || (resp.ok && ct.includes('text/html') && path.startsWith('/api/'))) {
    onAuthExpired?.();
    throw new APIError('登录状态已过期，请刷新页面重试', 401);
  }
  if (resp.status === 401) {
    onAuthExpired?.();
    throw new APIError('登录状态已过期，请刷新页面重试', 401);
  }
  if (ct.includes('text/html') && !resp.ok) {
    if (resp.status === 504) {
      throw new APIError('请求超时，请稍后重试', 504);
    }
    if (resp.status === 502 || resp.status === 503) {
      throw new APIError(`服务暂时不可用（${resp.status}）`, resp.status);
    }
    throw new APIError(`请求失败（${resp.status}）`, resp.status);
  }
  if (resp.status === 204) {
    return undefined as unknown as T;
  }
  const data = await resp.json().catch(() => null);
  if (!resp.ok) {
    throw new APIError(data?.error || `请求失败 (${resp.status})`, resp.status);
  }
  return data as T;
}

export const api = {
  health: () => req<{ ok: boolean; scanning: boolean }>('/api/health'),

  // Libraries
  listLibraries: () => req<{ libraries: LibraryRoot[]; scan: ScanStatus }>('/api/libraries'),
  addLibrary: (name: string, path: string) =>
    req<LibraryRoot>('/api/libraries', { method: 'POST', body: JSON.stringify({ name, path }) }),
  deleteLibrary: (id: number) => req<{ ok: boolean }>(`/api/libraries/${id}`, { method: 'DELETE' }),
  triggerScan: () => req<ScanStatus>('/api/libraries/scan', { method: 'POST' }),
  scanStatus: () => req<ScanStatus>('/api/libraries/scan/status'),

  // Books
  listBooks: (params: Record<string, string | number | boolean | undefined> = {}) => {
    const usp = new URLSearchParams();
    for (const [k, v] of Object.entries(params)) {
      if (v !== undefined && v !== '') usp.set(k, String(v));
    }
    const qs = usp.toString();
    return req<{ books: Book[]; total: number }>(`/api/books${qs ? '?' + qs : ''}`);
  },
  getBook: (id: number) => req<{ book: Book; progress: ReadingProgress }>(`/api/books/${id}`),
  patchBook: (id: number, patch: { title?: string; author?: string; intro?: string; in_shelf?: boolean }) =>
    req<Book>(`/api/books/${id}`, { method: 'PATCH', body: JSON.stringify(patch) }),
  deleteBook: (id: number) => req<{ ok: boolean }>(`/api/books/${id}`, { method: 'DELETE' }),
  cleanupMissing: () => req<{ deleted: number }>('/api/books/cleanup-missing', { method: 'POST' }),
  cleanupTrialOnline: () => req<{ deleted: number }>('/api/books/cleanup-trial', { method: 'POST' }),

  // Chapters & Reading
  listChapters: (bookId: number) => req<{ book: Book; chapters: ChapterMeta[] }>(`/api/books/${bookId}/chapters`),
  getChapter: (bookId: number, idx: number, refresh = false) =>
    req<ChapterPayload>(`/api/books/${bookId}/chapters/${idx}${refresh ? '?refresh=1' : ''}`),
  overrideEncoding: (bookId: number, encoding: string) =>
    req<{ encoding: string; chapter_count: number }>(`/api/books/${bookId}/encoding`, {
      method: 'PUT',
      body: JSON.stringify({ encoding }),
    }),
  overrideChapterRule: (bookId: number, chapter_rule: string) =>
    req<{ chapter_rule: string; chapter_count: number }>(`/api/books/${bookId}/chapter-rule`, {
      method: 'PUT',
      body: JSON.stringify({ chapter_rule }),
    }),
  searchInBook: (bookId: number, q: string) =>
    req<{ hits: SearchHit[] }>(`/api/books/${bookId}/search?q=${encodeURIComponent(q)}`),
  globalSearch: (q: string, content = false) =>
    req<{ books: Book[]; in_book_hits: SearchHit[] }>(
      `/api/search?q=${encodeURIComponent(q)}${content ? '&content=1' : ''}`
    ),

  // Progress & Bookmarks
  getProgress: (bookId: number) => req<ReadingProgress>(`/api/books/${bookId}/progress`),
  putProgress: (bookId: number, progress: Partial<ReadingProgress>) =>
    req<{ progress: ReadingProgress; updated: boolean }>(`/api/books/${bookId}/progress`, {
      method: 'PUT',
      body: JSON.stringify(progress),
    }),
  listBookmarks: (bookId: number) => req<{ bookmarks: Bookmark[] }>(`/api/books/${bookId}/bookmarks`),
  addBookmark: (bookId: number, bm: { chapter_index: number; paragraph_index: number; excerpt: string; note?: string }) =>
    req<Bookmark>(`/api/books/${bookId}/bookmarks`, { method: 'POST', body: JSON.stringify(bm) }),
  deleteBookmark: (bookId: number, bmId: number) =>
    req<{ ok: boolean }>(`/api/books/${bookId}/bookmarks/${bmId}`, { method: 'DELETE' }),

  // Settings & Stats
  getSettings: () => req<{ settings: ReaderSettings; updated_at: number }>('/api/settings'),
  putSettings: (settings: ReaderSettings) =>
    req<{ settings: ReaderSettings; updated_at: number }>('/api/settings', {
      method: 'PUT',
      body: JSON.stringify({ settings }),
    }),
  getStats: () => req<ReadingStatsResponse>('/api/stats'),
  statsHeartbeat: (seconds: number) =>
    req<{ ok: boolean }>('/api/stats/heartbeat', { method: 'POST', body: JSON.stringify({ seconds }) }),

  // Fonts
  listFonts: () => req<{ fonts: CustomFont[] }>('/api/fonts'),
  uploadFont: (file: File, name?: string) => {
    const fd = new FormData();
    fd.append('file', file);
    if (name) fd.append('name', name);
    return req<CustomFont>('/api/fonts', { method: 'POST', body: fd });
  },
  deleteFont: (id: number) => req<{ ok: boolean }>(`/api/fonts/${id}`, { method: 'DELETE' }),

  // Book Sources (P1)
  listSources: () => req<{ sources: BookSourceRecord[] }>('/api/sources'),
  reanalyzeSources: () =>
    req<{ total: number; supported: number; unlocked: number }>('/api/sources/reanalyze', { method: 'POST' }),
  enableSupportedSources: () =>
    req<{ enabled: number }>('/api/sources/enable-supported', { method: 'POST' }),
  importSourcesJSON: (json: string) =>
    req<{ total_parsed: number; added: number; updated: number; unsupported: number }>('/api/sources/import', {
      method: 'POST',
      body: JSON.stringify({ json }),
    }),
  importSourcesURL: (url: string) =>
    req<{ total_parsed: number; added: number; updated: number; unsupported: number }>('/api/sources/import', {
      method: 'POST',
      body: JSON.stringify({ url }),
    }),
  importSourcesFile: (file: File) => {
    const fd = new FormData();
    fd.append('file', file);
    return req<{ total_parsed: number; added: number; updated: number; unsupported: number }>('/api/sources/import', {
      method: 'POST',
      body: fd,
    });
  },
  patchSource: (id: number, patch: { enabled?: boolean; weight?: number; source_group?: string }) =>
    req<BookSourceRecord>(`/api/sources/${id}`, { method: 'PATCH', body: JSON.stringify(patch) }),
  deleteSource: (id: number) => req<{ ok: boolean }>(`/api/sources/${id}`, { method: 'DELETE' }),
  testSource: (id: number, keyword?: string) =>
    req<{ status: string; steps: DiagnosticStep[] }>(`/api/sources/${id}/test`, {
      method: 'POST',
      body: JSON.stringify({ keyword: keyword || '' }),
    }),
  searchSources: (q: string, page = 1) =>
    req<{ results: SearchResultItem[]; errors: string[] }>(
      `/api/sources/search?q=${encodeURIComponent(q)}&page=${page}`
    ),
  addOnlineBook: (item: Partial<SearchResultItem> & { source_id: number; book_url: string; in_shelf?: boolean }) =>
    req<Book>('/api/sources/books/add', { method: 'POST', body: JSON.stringify(item) }),
  refreshTOC: (bookId: number) =>
    req<{ chapter_count: number; latest_chapter: string }>(`/api/books/${bookId}/refresh-toc`, { method: 'POST' }),
  switchSourcesCandidates: (bookId: number) =>
    req<{ candidates: SearchResultItem[]; errors: string[] }>(`/api/books/${bookId}/switch-sources`),
  applySwitchSource: (bookId: number, source_id: number, book_url: string) =>
    req<{ ok: boolean; chapter_count: number; mapped_index: number }>(`/api/books/${bookId}/switch-source`, {
      method: 'POST',
      body: JSON.stringify({ source_id, book_url }),
    }),

  // Purify Rules
  listPurifyRules: () => req<{ rules: PurifyRule[] }>('/api/purify-rules'),
  addPurifyRule: (rule: Omit<PurifyRule, 'id' | 'created_at'>) =>
    req<PurifyRule>('/api/purify-rules', { method: 'POST', body: JSON.stringify(rule) }),
  importPurifyRules: (json: string) =>
    req<{ added: number }>('/api/purify-rules/import', { method: 'POST', body: JSON.stringify({ json }) }),
  updatePurifyRule: (rule: PurifyRule) =>
    req<PurifyRule>(`/api/purify-rules/${rule.id}`, { method: 'PUT', body: JSON.stringify(rule) }),
  deletePurifyRule: (id: number) => req<{ ok: boolean }>(`/api/purify-rules/${id}`, { method: 'DELETE' }),
};

export function detectDeviceName(): string {
  const ua = navigator.userAgent;
  if (/iPhone/i.test(ua)) return 'iPhone';
  if (/iPad/i.test(ua)) return 'iPad';
  if (/Android/i.test(ua)) return 'Android';
  if (/Mac/i.test(ua)) return 'Mac';
  if (/Win/i.test(ua)) return 'Windows';
  return 'Web';
}

export function formatDuration(seconds: number): string {
  if (!seconds || seconds < 60) return `${Math.max(0, Math.round(seconds))} 秒`;
  const h = Math.floor(seconds / 3600);
  const m = Math.floor((seconds % 3600) / 60);
  if (h > 0) return `${h} 小时 ${m} 分钟`;
  return `${m} 分钟`;
}

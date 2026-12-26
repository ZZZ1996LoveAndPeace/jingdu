import { useEffect, useMemo, useRef, useState } from 'react';
import { BookOpen, ChevronDown, ChevronUp, Search, Square, X } from 'lucide-react';
import { api, apiUrl } from '../lib/api';
import type { Book, SearchResultItem } from '../lib/types';

interface Props {
  onOpenBook: (book: Book) => void;
  toast: (msg: string) => void;
}

interface DiscoverCache {
  keyword: string;
  activeQuery: string;
  results: SearchResultItem[];
  errors: string[];
  progress: { done: number; total: number } | null;
}

interface BookGroup {
  groupKey: string;
  primary: SearchResultItem;
  items: SearchResultItem[];
  isExact: boolean;
}

const DISCOVER_CACHE_KEY = 'jingdu_discover_state_v1';
const FANFIC_MARKERS = ['之', '：', ':', '开局', '穿越', '重生', '签到', '系统', '同人', '无限', '我在', '从'];
const CLOTH_PALETTES = ['#2F3E3B', '#4A3B31', '#323C4A', '#543436', '#3D4536', '#463E4D'];

function normalizeTerm(s: string): string {
  return (s || '')
    .toLowerCase()
    .trim()
    .replace(/[《》\s　\t]/g, '');
}

function pickCloth(title: string): string {
  let h = 0;
  for (let i = 0; i < title.length; i++) {
    h = (h * 31 + title.charCodeAt(i)) >>> 0;
  }
  return CLOTH_PALETTES[h % CLOTH_PALETTES.length];
}

function relevanceScore(r: SearchResultItem, keyword: string): number {
  const q = normalizeTerm(keyword);
  if (!q) return 0;
  const title = normalizeTerm(r.title);
  const author = normalizeTerm(r.author);
  const qLen = [...q].length;
  const tLen = [...title].length;

  let score = 0;
  if (title === q) {
    score = 1000;
  } else if (author === q) {
    score = 600;
  } else if (title.startsWith(q)) {
    score = 320 - Math.min(220, Math.max(0, tLen - qLen) * 8);
    const rest = title.slice(q.length);
    if (FANFIC_MARKERS.some((m) => rest.includes(m))) {
      score -= 120;
    }
  } else if (title.includes(q)) {
    score = 180 - Math.min(140, Math.max(0, tLen - qLen) * 4);
    if (FANFIC_MARKERS.some((m) => title.includes(m) && !q.includes(m))) {
      score -= 80;
    }
  } else if (author.includes(q)) {
    score = 120;
  }

  if (r.author?.trim()) score += 10;
  if (r.cover_url?.trim()) score += 5;
  if (r.latest_chapter?.trim()) score += 5;
  return score;
}

function sortByRelevance(items: SearchResultItem[], keyword: string): SearchResultItem[] {
  return [...items].sort((a, b) => {
    const sa = relevanceScore(a, keyword);
    const sb = relevanceScore(b, keyword);
    if (sa !== sb) return sb - sa;
    const la = [...(a.title || '')].length;
    const lb = [...(b.title || '')].length;
    if (la !== lb) return la - lb;
    return a.source_id - b.source_id;
  });
}

function loadDiscoverCache(): DiscoverCache {
  try {
    const raw = sessionStorage.getItem(DISCOVER_CACHE_KEY);
    if (!raw) return { keyword: '', activeQuery: '', results: [], errors: [], progress: null };
    const parsed = JSON.parse(raw) as Partial<DiscoverCache>;
    return {
      keyword: typeof parsed.keyword === 'string' ? parsed.keyword : '',
      activeQuery: typeof parsed.activeQuery === 'string' ? parsed.activeQuery : '',
      results: Array.isArray(parsed.results) ? parsed.results : [],
      errors: Array.isArray(parsed.errors) ? parsed.errors : [],
      progress: parsed.progress || null,
    };
  } catch {
    return { keyword: '', activeQuery: '', results: [], errors: [], progress: null };
  }
}

function saveDiscoverCache(state: DiscoverCache): void {
  try {
    // Cap stored results to keep sessionStorage fast and safely under quota.
    const trimmed: DiscoverCache = {
      ...state,
      results: state.results.slice(0, 200),
      errors: state.errors.slice(0, 20),
    };
    sessionStorage.setItem(DISCOVER_CACHE_KEY, JSON.stringify(trimmed));
  } catch {
    // ignore quota errors
  }
}

export function DiscoverPage({ onOpenBook, toast }: Props) {
  const initial = useMemo(() => loadDiscoverCache(), []);
  const [keyword, setKeyword] = useState(initial.keyword);
  const [activeQuery, setActiveQuery] = useState(initial.activeQuery);
  const [loading, setLoading] = useState(false);
  const [results, setResults] = useState<SearchResultItem[]>(initial.results);
  const [errors, setErrors] = useState<string[]>(initial.errors);
  const [progress, setProgress] = useState<{ done: number; total: number } | null>(initial.progress);
  const [openingKey, setOpeningKey] = useState('');
  const [expandedGroups, setExpandedGroups] = useState<Record<string, boolean>>({});
  const [failedCovers, setFailedCovers] = useState<Record<string, boolean>>({});
  const esRef = useRef<EventSource | null>(null);

  useEffect(() => {
    saveDiscoverCache({ keyword, activeQuery, results, errors, progress });
  }, [keyword, activeQuery, results, errors, progress]);

  const stopSearch = () => {
    if (esRef.current) {
      esRef.current.close();
      esRef.current = null;
    }
    setLoading(false);
  };

  useEffect(() => {
    return () => {
      esRef.current?.close();
    };
  }, []);

  const clearSearch = () => {
    stopSearch();
    setKeyword('');
    setActiveQuery('');
    setResults([]);
    setErrors([]);
    setProgress(null);
    setExpandedGroups({});
    try {
      sessionStorage.removeItem(DISCOVER_CACHE_KEY);
    } catch {
      // ignore
    }
  };

  const fallbackSearch = async (kw: string) => {
    try {
      const res = await api.searchSources(kw, 1);
      setResults(sortByRelevance(res.results || [], kw));
      setErrors(res.errors || []);
      if ((res.results || []).length === 0) toast('未搜到结果，可尝试换个关键词');
    } catch (err: any) {
      toast(err.message || '搜索失败，请稍后重试');
    } finally {
      setLoading(false);
    }
  };

  const doSearch = (e?: React.FormEvent) => {
    e?.preventDefault();
    const kw = keyword.trim();
    if (!kw) return;
    stopSearch();
    setActiveQuery(kw);
    setLoading(true);
    setResults([]);
    setErrors([]);
    setProgress(null);
    setExpandedGroups({});

    if (typeof EventSource === 'undefined') {
      fallbackSearch(kw);
      return;
    }

    let gotAnyEvent = false;
    const seen = new Set<string>();
    const url = apiUrl(`/api/sources/search/stream?q=${encodeURIComponent(kw)}&page=1`);
    const es = new EventSource(url, { withCredentials: true });
    esRef.current = es;

    es.addEventListener('start', (ev: MessageEvent) => {
      gotAnyEvent = true;
      try {
        const d = JSON.parse(ev.data);
        setProgress({ done: 0, total: d.total || 0 });
      } catch {
        // ignore
      }
    });

    es.addEventListener('result', (ev: MessageEvent) => {
      gotAnyEvent = true;
      try {
        const d = JSON.parse(ev.data);
        setProgress({ done: d.done || 0, total: d.total || 0 });
        const incoming: SearchResultItem[] = d.items || [];
        if (incoming.length > 0) {
          setResults((prev) => {
            const merged = [...prev];
            for (const it of incoming) {
              const k = `${it.source_id}:${it.book_url}`;
              if (!seen.has(k)) {
                seen.add(k);
                merged.push(it);
              }
            }
            return sortByRelevance(merged, kw);
          });
        }
      } catch {
        // ignore
      }
    });

    es.addEventListener('progress', (ev: MessageEvent) => {
      gotAnyEvent = true;
      try {
        const d = JSON.parse(ev.data);
        setProgress({ done: d.done || 0, total: d.total || 0 });
        if (d.error) {
          setErrors((prev) => (prev.length < 20 ? [...prev, d.error] : prev));
        }
      } catch {
        // ignore
      }
    });

    es.addEventListener('done', (ev: MessageEvent) => {
      gotAnyEvent = true;
      try {
        const d = JSON.parse(ev.data);
        setProgress({ done: d.done || 0, total: d.total || 0 });
        if ((d.hits || 0) === 0) {
          toast('未搜到结果，可检查书源是否有效');
        }
      } catch {
        // ignore
      }
      stopSearch();
    });

    es.onerror = () => {
      es.close();
      esRef.current = null;
      if (!gotAnyEvent) {
        fallbackSearch(kw);
      } else {
        setLoading(false);
      }
    };
  };

  // Open straight into Reader for trial reading WITHOUT auto-adding to bookshelf.
  const openToRead = async (item: SearchResultItem) => {
    const key = `${item.source_id}:${item.book_url}`;
    if (openingKey) return;
    setOpeningKey(key);
    try {
      const book = await api.addOnlineBook({ ...item, in_shelf: false });
      onOpenBook(book);
    } catch (err: any) {
      toast(err.message || '打开试读失败');
    } finally {
      setOpeningKey('');
    }
  };

  const normQ = normalizeTerm(activeQuery);

  // Fold identical (title + author) hits from different sources into a single card.
  const groups = useMemo<BookGroup[]>(() => {
    const map = new Map<string, BookGroup>();
    for (const item of results) {
      const nt = normalizeTerm(item.title);
      const na = normalizeTerm(item.author);
      const groupKey = `${nt}|${na || '__unknown__'}`;
      const existing = map.get(groupKey);
      if (existing) {
        existing.items.push(item);
        // Prefer richer metadata on the collapsed card while preserving best-ranked source as primary.
        if (!existing.primary.cover_url && item.cover_url) {
          existing.primary = { ...existing.primary, cover_url: item.cover_url };
        }
      } else {
        map.set(groupKey, {
          groupKey,
          primary: item,
          items: [item],
          isExact: normQ !== '' && nt === normQ,
        });
      }
    }
    return Array.from(map.values());
  }, [results, normQ]);

  const toggleExpand = (groupKey: string) => {
    setExpandedGroups((prev) => ({ ...prev, [groupKey]: !prev[groupKey] }));
  };

  return (
    <div>
      <div className="page-head">
        <div className="page-title-group">
          <h1 className="page-title">搜书</h1>
          <span className="page-count">按相关度排序 · 点击即试读</span>
        </div>
      </div>

      <form className="toolbar" onSubmit={doSearch}>
        <div className="search-underline">
          <Search size={15} strokeWidth={1.6} color="var(--ink-3)" />
          <input
            value={keyword}
            onChange={(e) => setKeyword(e.target.value)}
            placeholder="搜索书名或作者"
          />
          {(keyword || results.length > 0) && (
            <button
              type="button"
              className="btn btn-quiet btn-sm"
              style={{ padding: 2 }}
              onClick={clearSearch}
              title="清空"
            >
              <X size={14} strokeWidth={1.7} />
            </button>
          )}
        </div>
        {loading ? (
          <button type="button" className="btn btn-sm" onClick={stopSearch}>
            <Square size={12} strokeWidth={1.8} /> 停止
          </button>
        ) : (
          <button type="submit" className="btn btn-primary btn-sm">
            搜索
          </button>
        )}
      </form>

      {progress && (
        <div className="book-meta-line" style={{ marginBottom: 14 }}>
          {loading ? '正在搜索… ' : '搜索完成 · '}
          已完成 {progress.done} / {progress.total} 个书源 · 聚合成 {groups.length} 本（共 {results.length} 条）
          {errors.length > 0 ? ` · ${errors.length} 个无响应` : ''}
        </div>
      )}

      {!loading && errors.length > 0 && results.length === 0 && (
        <div className="diag-log" style={{ marginBottom: 18 }}>
          <div style={{ color: 'var(--warn)', marginBottom: 2 }}>部分书源未响应（{errors.length}）</div>
          <div style={{ color: 'var(--ink-2)' }}>{errors.slice(0, 5).join('；')}</div>
        </div>
      )}

      {!loading && groups.length === 0 ? (
        <div className="empty-state">
          <p style={{ margin: 0 }}>点击搜索结果即可直接试读，满意后在阅读界面点击星标加入书架。</p>
        </div>
      ) : (
        <div className="ed-list">
          {groups.map((group) => {
            const item = group.primary;
            const firstItem = group.items[0];
            const key = `${firstItem.source_id}:${firstItem.book_url}`;
            const expanded = Boolean(expandedGroups[group.groupKey]);
            const showImg = Boolean(item.cover_url && !failedCovers[item.cover_url]);
            return (
              <div key={group.groupKey} className="discover-group">
                <div
                  className="ed-row"
                  style={{ cursor: openingKey ? 'wait' : 'pointer' }}
                  onClick={() => openToRead(firstItem)}
                >
                  <div className="cover-frame" style={{ width: 44 }}>
                    {showImg ? (
                      <img
                        src={apiUrl(`/api/proxy/image?url=${encodeURIComponent(item.cover_url)}`)}
                        alt={item.title}
                        loading="lazy"
                        onError={() => setFailedCovers((prev) => ({ ...prev, [item.cover_url]: true }))}
                      />
                    ) : (
                      <div
                        className="cover-generated"
                        style={{ background: pickCloth(item.title), padding: 6, justifyContent: 'center', alignItems: 'center' }}
                      >
                        <span className="serif" style={{ fontSize: 12 }}>网</span>
                      </div>
                    )}
                  </div>
                  <div style={{ minWidth: 0 }}>
                    <div className="meta-inline">
                      <span className="ed-row-title">{item.title}</span>
                      {group.isExact && <span className="tag tag-accent">同名</span>}
                      <span className="tag">{firstItem.source_name}</span>
                      {group.items.length > 1 && (
                        <button
                          type="button"
                          className="tag"
                          style={{ background: 'transparent', cursor: 'pointer', gap: 2 }}
                          onClick={(e) => {
                            e.stopPropagation();
                            toggleExpand(group.groupKey);
                          }}
                        >
                          {group.items.length} 个源
                          {expanded ? <ChevronUp size={11} /> : <ChevronDown size={11} />}
                        </button>
                      )}
                    </div>
                    <div className="ed-row-meta">
                      {item.author || '佚名'}
                      {firstItem.latest_chapter ? ` · 最新：${firstItem.latest_chapter}` : ''}
                    </div>
                    {item.intro && (
                      <div style={{ fontSize: 12.5, color: 'var(--ink-3)', marginTop: 4, display: '-webkit-box', WebkitLineClamp: 2, WebkitBoxOrient: 'vertical', overflow: 'hidden' }}>
                        {item.intro}
                      </div>
                    )}
                  </div>
                  <button
                    className="btn btn-sm"
                    disabled={openingKey === key}
                    onClick={(e) => {
                      e.stopPropagation();
                      openToRead(firstItem);
                    }}
                  >
                    <BookOpen size={13} strokeWidth={1.7} /> {openingKey === key ? '打开中' : '试读'}
                  </button>
                </div>

                {expanded && group.items.length > 1 && (
                  <div className="discover-alt-list">
                    {group.items.map((alt) => {
                      const altKey = `${alt.source_id}:${alt.book_url}`;
                      return (
                        <div key={altKey} className="discover-alt-row">
                          <div style={{ minWidth: 0 }}>
                            <div style={{ fontWeight: 500, color: 'var(--ink)' }}>{alt.source_name}</div>
                            <div style={{ fontSize: 11.5, color: 'var(--ink-3)', whiteSpace: 'nowrap', overflow: 'hidden', textOverflow: 'ellipsis' }}>
                              {alt.latest_chapter || alt.author || '点击试读'}
                            </div>
                          </div>
                          <button
                            type="button"
                            className="btn btn-sm"
                            disabled={openingKey === altKey}
                            onClick={() => openToRead(alt)}
                          >
                            {openingKey === altKey ? '打开中' : '试读'}
                          </button>
                        </div>
                      );
                    })}
                  </div>
                )}
              </div>
            );
          })}
        </div>
      )}
    </div>
  );
}

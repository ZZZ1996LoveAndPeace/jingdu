import { useEffect, useRef, useState } from 'react';
import { BookOpen, Search, Square } from 'lucide-react';
import { api, apiUrl } from '../lib/api';
import type { Book, SearchResultItem } from '../lib/types';

interface Props {
  onOpenBook: (book: Book) => void;
  toast: (msg: string) => void;
}

const FANFIC_MARKERS = ['之', '：', ':', '开局', '穿越', '重生', '签到', '系统', '同人', '无限', '我在', '从'];

function normalizeTerm(s: string): string {
  return (s || '')
    .toLowerCase()
    .trim()
    .replace(/[《》\s　\t]/g, '');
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

export function DiscoverPage({ onOpenBook, toast }: Props) {
  const [keyword, setKeyword] = useState('');
  const [activeQuery, setActiveQuery] = useState('');
  const [loading, setLoading] = useState(false);
  const [results, setResults] = useState<SearchResultItem[]>([]);
  const [errors, setErrors] = useState<string[]>([]);
  const [progress, setProgress] = useState<{ done: number; total: number } | null>(null);
  const [openingKey, setOpeningKey] = useState('');
  const esRef = useRef<EventSource | null>(null);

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

  const fallbackSearch = async (kw: string) => {
    try {
      const res = await api.searchSources(kw, 1);
      setResults(sortByRelevance(res.results || [], kw));
      setErrors(res.errors || []);
      if ((res.results || []).length === 0) toast('未搜到结果，可尝试减少失效书源或换个关键词');
    } catch (err: any) {
      toast(err.message || '聚合搜索失败');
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
            placeholder="输入书名或作者，按相关度并发检索兼容书源"
          />
        </div>
        {loading ? (
          <button type="button" className="btn btn-sm" onClick={stopSearch}>
            <Square size={12} strokeWidth={1.8} /> 停止
          </button>
        ) : (
          <button type="submit" className="btn btn-primary btn-sm">
            聚合搜索
          </button>
        )}
      </form>

      {progress && (
        <div className="book-meta-line" style={{ marginBottom: 14 }}>
          {loading ? '正在并发检索（结果按相关度实时重排）… ' : '检索完成（已按相关度排序） · '}
          已响应 {progress.done} / {progress.total} 源 · 命中 {results.length} 条
          {errors.length > 0 ? ` · ${errors.length} 个源超时或出错` : ''}
        </div>
      )}

      {!loading && errors.length > 0 && results.length === 0 && (
        <div className="diag-log" style={{ marginBottom: 18 }}>
          <div style={{ color: 'var(--warn)', marginBottom: 2 }}>部分书源未响应（{errors.length}）</div>
          <div style={{ color: 'var(--ink-2)' }}>{errors.slice(0, 5).join('；')}</div>
        </div>
      )}

      {!loading && results.length === 0 ? (
        <div className="empty-state">
          <p style={{ margin: 0 }}>点击搜索结果即可直接试读，满意后在阅读界面点击星标加入书架。</p>
        </div>
      ) : (
        <div className="ed-list">
          {results.map((item, i) => {
            const key = `${item.source_id}:${item.book_url}`;
            const isExact = normQ !== '' && normalizeTerm(item.title) === normQ;
            return (
              <div
                key={key + i}
                className="ed-row"
                style={{ cursor: openingKey ? 'wait' : 'pointer' }}
                onClick={() => openToRead(item)}
              >
                <div className="cover-frame" style={{ width: 44 }}>
                  {item.cover_url ? (
                    <img
                      src={apiUrl(`/api/proxy/image?url=${encodeURIComponent(item.cover_url)}`)}
                      alt={item.title}
                      loading="lazy"
                      onError={(e) => ((e.target as HTMLImageElement).style.display = 'none')}
                    />
                  ) : (
                    <div className="cover-generated" style={{ background: '#4A3B31', padding: 6, justifyContent: 'center', alignItems: 'center' }}>
                      <span className="serif" style={{ fontSize: 12 }}>网</span>
                    </div>
                  )}
                </div>
                <div style={{ minWidth: 0 }}>
                  <div className="meta-inline">
                    <span className="ed-row-title">{item.title}</span>
                    {isExact && <span className="tag tag-accent">同名</span>}
                    <span className="tag">{item.source_name}</span>
                  </div>
                  <div className="ed-row-meta">
                    {item.author || '佚名'}
                    {item.latest_chapter ? ` · 最新：${item.latest_chapter}` : ''}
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
                    openToRead(item);
                  }}
                >
                  <BookOpen size={13} strokeWidth={1.7} /> {openingKey === key ? '打开中' : '试读'}
                </button>
              </div>
            );
          })}
        </div>
      )}
    </div>
  );
}

import { useEffect, useState } from 'react';
import { RefreshCw, Search, X } from 'lucide-react';
import { api } from '../lib/api';
import { loadLocalProgress } from '../lib/offline';
import type { Book, ScanStatus } from '../lib/types';
import { BookCover } from '../components/BookCover';

interface Props {
  onOpenBook: (book: Book) => void;
  onGoLibrary: () => void;
  toast: (msg: string) => void;
}

export function BookshelfPage({ onOpenBook, onGoLibrary, toast }: Props) {
  const [books, setBooks] = useState<Book[]>([]);
  const [loading, setLoading] = useState(true);
  const [query, setQuery] = useState('');
  const [sort, setSort] = useState('recent');
  const [scan, setScan] = useState<ScanStatus | null>(null);
  const [managing, setManaging] = useState(false);

  const load = async (q = query, s = sort) => {
    setLoading(true);
    try {
      // Bookshelf strictly displays books explicitly added to the shelf (in_shelf=true).
      const shelfRes = await api.listBooks({ in_shelf: true, q, sort: s, limit: 200 });
      const hydrated = (shelfRes.books || []).map((b) => {
        const lp = loadLocalProgress(b.id);
        if (lp && lp.updated_at > (b.progress_updated_at || 0)) {
          return {
            ...b,
            last_read_at: Math.max(b.last_read_at || 0, lp.updated_at),
            progress_percent: lp.percent,
            progress_chapter_index: lp.chapter_index,
            progress_chapter_title: lp.chapter_title || b.progress_chapter_title,
            progress_updated_at: lp.updated_at,
          };
        }
        return b;
      });
      setBooks(hydrated);
    } catch (e: any) {
      toast(e.message || '加载书架失败');
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    load();
    api.scanStatus().then(setScan).catch(() => {});
    const onPageShow = (e: PageTransitionEvent) => {
      if (e.persisted) load();
    };
    window.addEventListener('pageshow', onPageShow);
    return () => window.removeEventListener('pageshow', onPageShow);
  }, []);

  useEffect(() => {
    if (!scan?.running) return;
    const t = setInterval(async () => {
      try {
        const st = await api.scanStatus();
        setScan(st);
        if (!st.running) {
          clearInterval(t);
          toast(`扫描完成：新增 ${st.added} 本，更新 ${st.updated} 本`);
          load();
        }
      } catch {
        clearInterval(t);
      }
    }, 1000);
    return () => clearInterval(t);
  }, [scan?.running]);

  const handleScan = async () => {
    try {
      const st = await api.triggerScan();
      setScan(st);
      toast('正在扫描本地书库…');
    } catch (e: any) {
      toast(e.message || '触发扫描失败');
    }
  };

  const removeFromShelf = async (book: Book, e: React.MouseEvent) => {
    e.stopPropagation();
    try {
      await api.patchBook(book.id, { in_shelf: false });
      setBooks((prev) => prev.filter((b) => b.id !== book.id));
      toast(`已将《${book.title}》移出书架`);
    } catch (err: any) {
      toast(err.message || '操作失败');
    }
  };

  const heroBook = !query ? books.find((b) => b.last_read_at > 0) || books[0] : undefined;
  const gridBooks = heroBook && books.length > 1 ? books.filter((b) => b.id !== heroBook.id) : books;

  return (
    <div>
      <div className="page-head">
        <div className="page-title-group">
          <h1 className="page-title">书架</h1>
          <span className="page-count">{books.length} 册</span>
        </div>
        {books.length > 0 && (
          <button className={`btn btn-sm ${managing ? 'btn-accent' : ''}`} onClick={() => setManaging((v) => !v)}>
            {managing ? '完成' : '管理'}
          </button>
        )}
      </div>

      <div className="toolbar">
        <form
          className="search-underline"
          onSubmit={(e) => {
            e.preventDefault();
            load(query, sort);
          }}
        >
          <Search size={15} strokeWidth={1.6} color="var(--ink-3)" />
          <input
            value={query}
            onChange={(e) => {
              setQuery(e.target.value);
              if (!e.target.value) load('', sort);
            }}
            placeholder="检索架上书名或作者"
          />
        </form>
        <select
          className="select-inline"
          value={sort}
          onChange={(e) => {
            setSort(e.target.value);
            load(query, e.target.value);
          }}
        >
          <option value="recent">按最近阅读</option>
          <option value="added">按加入时间</option>
          <option value="title">按书名</option>
          <option value="author">按作者</option>
        </select>
      </div>

      {heroBook && (
        <article className="reading-feature" onClick={() => onOpenBook(heroBook)}>
          <BookCover book={heroBook} />
          <div style={{ minWidth: 0 }}>
            <div className="feature-eyebrow">
              {heroBook.last_read_at > 0 ? '正在阅读' : '架上选读'}
            </div>
            <h2 className="feature-title">{heroBook.title}</h2>
            <div className="feature-meta">
              {heroBook.author || '佚名'}
              {heroBook.progress_chapter_title
                ? ` · ${heroBook.progress_chapter_title}`
                : ` · 共 ${heroBook.chapter_count} 章`}
            </div>
            <div className="rule-progress">
              <div
                className="rule-progress-fill"
                style={{ width: `${Math.min(100, Math.max(0, heroBook.progress_percent || 0))}%` }}
              />
            </div>
            <div className="feature-foot">
              <span className="tabular mono">
                {heroBook.format.toUpperCase()} · {(heroBook.progress_percent || 0).toFixed(1)}%
              </span>
              {managing ? (
                <button className="btn btn-danger btn-sm" onClick={(e) => removeFromShelf(heroBook, e)}>
                  移出书架
                </button>
              ) : (
                <button
                  className="btn btn-accent btn-sm"
                  onClick={(e) => {
                    e.stopPropagation();
                    onOpenBook(heroBook);
                  }}
                >
                  {heroBook.last_read_at > 0 ? '继续阅读' : '翻开此书'}
                </button>
              )}
            </div>
          </div>
        </article>
      )}

      {loading ? (
        <div className="empty-state">翻检书架中…</div>
      ) : books.length === 0 ? (
        <div className="empty-state">
          <p>书架还是空的。可在「书库」点星标添加，或在「搜书」试读时点击「加入书架」。</p>
          <div style={{ display: 'flex', gap: 10, justifyContent: 'center', flexWrap: 'wrap' }}>
            <button className="btn btn-primary" onClick={onGoLibrary}>去书库挑选</button>
            <button className="btn" onClick={handleScan} disabled={scan?.running}>
              <RefreshCw size={13} strokeWidth={1.7} className={scan?.running ? 'spin' : ''} />
              {scan?.running ? `扫描 ${scan.processed}/${scan.total_files || '…'}` : '扫描本地目录'}
            </button>
          </div>
        </div>
      ) : (
        <>
          {heroBook && gridBooks.length > 0 && (
            <div className="shelf-section-label">架上藏书</div>
          )}
          <div className="book-grid">
            {gridBooks.map((book) => (
              <div key={book.id} className="book-card" onClick={() => onOpenBook(book)}>
                <button
                  type="button"
                  className={`book-card-remove${managing ? ' visible' : ''}`}
                  title="移出书架"
                  onClick={(e) => removeFromShelf(book, e)}
                >
                  <X size={13} strokeWidth={2} />
                </button>
                <BookCover book={book} />
                <div className="book-progress-bar">
                  <span style={{ width: `${Math.min(100, Math.max(0, book.progress_percent || 0))}%` }} />
                </div>
                <div className="book-title">{book.title}</div>
                <div className="book-meta-line">
                  {book.missing
                    ? '文件缺失'
                    : book.progress_percent > 0
                      ? `${book.format.toUpperCase()} · ${book.progress_percent.toFixed(0)}%`
                      : `${book.format.toUpperCase()} · ${book.author || `${book.chapter_count} 章`}`}
                </div>
              </div>
            ))}
          </div>
        </>
      )}
    </div>
  );
}

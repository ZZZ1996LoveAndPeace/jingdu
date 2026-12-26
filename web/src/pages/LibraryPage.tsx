import { useEffect, useState } from 'react';
import { RefreshCw, Search, Star, Trash2, Edit3, FolderPlus } from 'lucide-react';
import { api } from '../lib/api';
import type { Book, SearchHit } from '../lib/types';
import { BookCover } from '../components/BookCover';

interface Props {
  onOpenBook: (book: Book, chapterIdx?: number, paragraphIdx?: number) => void;
  toast: (msg: string) => void;
}

type FilterKey = 'all' | 'recent' | 'shelf' | 'txt' | 'epub' | 'online' | 'missing';

interface ConfirmState {
  title: string;
  body: string;
  confirmText: string;
  onConfirm: () => Promise<void>;
}

export function LibraryPage({ onOpenBook, toast }: Props) {
  const [books, setBooks] = useState<Book[]>([]);
  const [total, setTotal] = useState(0);
  const [filter, setFilter] = useState<FilterKey>('all');
  const [query, setQuery] = useState('');
  const [fullText, setFullText] = useState(false);
  const [contentHits, setContentHits] = useState<SearchHit[]>([]);
  const [loading, setLoading] = useState(true);
  const [editing, setEditing] = useState<Book | null>(null);
  const [editTitle, setEditTitle] = useState('');
  const [editAuthor, setEditAuthor] = useState('');
  const [showAddDir, setShowAddDir] = useState(false);
  const [dirPath, setDirPath] = useState('');
  const [dirName, setDirName] = useState('');
  const [confirmState, setConfirmState] = useState<ConfirmState | null>(null);

  const load = async (f = filter, q = query, ft = fullText) => {
    setLoading(true);
    setContentHits([]);
    try {
      if (q.trim() && ft) {
        const res = await api.globalSearch(q.trim(), true);
        setBooks(res.books);
        setTotal(res.books.length);
        setContentHits(res.in_book_hits || []);
      } else {
        const params: Record<string, string | number | boolean | undefined> = {
          q: q.trim(),
          limit: 300,
          sort: f === 'recent' ? 'recent' : 'title',
        };
        if (f === 'recent') params.read = true;
        else if (f === 'shelf') params.in_shelf = true;
        else if (f === 'txt' || f === 'epub' || f === 'online') params.format = f;
        else if (f === 'missing') params.missing = true;
        const res = await api.listBooks(params);
        setBooks(res.books);
        setTotal(res.total);
      }
    } catch (e: any) {
      toast(e.message || '加载书库失败');
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    load(filter, query, fullText);
  }, [filter]);

  useEffect(() => {
    const onPageShow = (e: PageTransitionEvent) => {
      if (e.persisted) load(filter, query, fullText);
    };
    window.addEventListener('pageshow', onPageShow);
    return () => window.removeEventListener('pageshow', onPageShow);
  }, [filter, query, fullText]);

  const toggleShelf = async (book: Book) => {
    try {
      const updated = await api.patchBook(book.id, { in_shelf: !book.in_shelf });
      setBooks((prev) => prev.map((b) => (b.id === book.id ? updated : b)));
      toast(updated.in_shelf ? '已收入书架' : '已移出书架');
    } catch (e: any) {
      toast(e.message);
    }
  };

  const saveEdit = async () => {
    if (!editing) return;
    try {
      const updated = await api.patchBook(editing.id, { title: editTitle, author: editAuthor });
      setBooks((prev) => prev.map((b) => (b.id === editing.id ? updated : b)));
      setEditing(null);
      toast('书籍信息已更新');
    } catch (e: any) {
      toast(e.message);
    }
  };

  const removeBook = (book: Book) => {
    setConfirmState({
      title: '移除书籍索引',
      body: `确定从书库索引中移除《${book.title}》？${book.kind === 'local' ? '磁盘上的原始文件不受影响。' : ''}`,
      confirmText: '移除',
      onConfirm: async () => {
        try {
          await api.deleteBook(book.id);
          setBooks((prev) => prev.filter((b) => b.id !== book.id));
          setTotal((t) => Math.max(0, t - 1));
          toast('已从索引移除');
        } catch (e: any) {
          toast(e.message);
        }
      },
    });
  };

  const cleanupTrialOnline = () => {
    setConfirmState({
      title: '清理未入架试读',
      body: '将移除所有尚未加入书架的在线试读记录，已加入书架的书籍和本地文件不受影响。',
      confirmText: '清理',
      onConfirm: async () => {
        try {
          const res = await api.cleanupTrialOnline();
          toast(`已清理 ${res.deleted} 条未入架试读记录`);
          load();
        } catch (e: any) {
          toast(e.message);
        }
      },
    });
  };

  const cleanupMissing = async () => {
    try {
      const res = await api.cleanupMissing();
      toast(`已清理 ${res.deleted} 条缺失记录`);
      load();
    } catch (e: any) {
      toast(e.message);
    }
  };

  const handleAddDir = async () => {
    if (!dirPath.trim()) return;
    try {
      await api.addLibrary(dirName.trim(), dirPath.trim());
      await api.triggerScan();
      setDirPath('');
      setDirName('');
      setShowAddDir(false);
      toast('已添加书库目录并触发扫描');
      setTimeout(() => load(), 1200);
    } catch (e: any) {
      toast(e.message);
    }
  };

  const formatBytes = (n: number) => {
    if (!n) return '';
    if (n > 1024 * 1024) return `${(n / 1024 / 1024).toFixed(1)} MB`;
    return `${Math.max(1, Math.round(n / 1024))} KB`;
  };

  return (
    <div>
      <div className="page-head">
        <div className="page-title-group">
          <h1 className="page-title">书库</h1>
          <span className="page-count">{total} 册</span>
        </div>
        <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap' }}>
          <button className="btn btn-sm" onClick={() => setShowAddDir((v) => !v)}>
            <FolderPlus size={13} strokeWidth={1.7} /> 添加目录
          </button>
          {filter === 'online' && (
            <button className="btn btn-sm btn-danger" onClick={cleanupTrialOnline}>
              <Trash2 size={13} strokeWidth={1.7} /> 清理未入架
            </button>
          )}
          {filter === 'missing' && (
            <button className="btn btn-sm btn-danger" onClick={cleanupMissing}>
              <Trash2 size={13} strokeWidth={1.7} /> 清理缺失
            </button>
          )}
          <button
            className="btn btn-sm"
            onClick={() => api.triggerScan().then(() => { toast('扫描已启动'); setTimeout(() => load(), 1500); })}
          >
            <RefreshCw size={13} strokeWidth={1.7} /> 扫描书库
          </button>
        </div>
      </div>

      {showAddDir && (
        <div className="panel-boxed">
          <div className="form-grid-lib">
            <input className="input" placeholder="名称（可选）" value={dirName} onChange={(e) => setDirName(e.target.value)} />
            <input className="input" placeholder="目录路径，例如 /vol1/1000/novels" value={dirPath} onChange={(e) => setDirPath(e.target.value)} />
            <button className="btn btn-primary" onClick={handleAddDir}>添加并扫描</button>
          </div>
        </div>
      )}

      <div className="toolbar">
        <form
          className="search-underline"
          onSubmit={(e) => {
            e.preventDefault();
            load(filter, query, fullText);
          }}
        >
          <Search size={15} strokeWidth={1.6} color="var(--ink-3)" />
          <input
            value={query}
            onChange={(e) => {
              setQuery(e.target.value);
              if (!e.target.value) load(filter, '', fullText);
            }}
            placeholder="检索书名、作者、路径或正文"
          />
        </form>
        <label style={{ display: 'inline-flex', alignItems: 'center', gap: 6, fontSize: 12.5, color: 'var(--ink-2)', cursor: 'pointer' }}>
          <input type="checkbox" checked={fullText} onChange={(e) => setFullText(e.target.checked)} />
          搜正文
        </label>
        <button className="btn btn-primary btn-sm" onClick={() => load(filter, query, fullText)}>搜索</button>
      </div>

      <div className="underline-tabs">
        {([
          ['all', '全部'],
          ['recent', '最近读过'],
          ['shelf', '书架'],
          ['txt', 'TXT'],
          ['epub', 'EPUB'],
          ['online', '网文'],
          ['missing', '缺失'],
        ] as [FilterKey, string][]).map(([k, label]) => (
          <button key={k} className={`tab-item ${filter === k ? 'active' : ''}`} onClick={() => setFilter(k)}>
            {label}
          </button>
        ))}
      </div>

      {contentHits.length > 0 && (
        <div className="panel">
          <div className="shelf-section-label">正文命中 · {contentHits.length}</div>
          <div className="ed-list">
            {contentHits.map((h, i) => (
              <button
                key={i}
                className="toc-item"
                style={{ flexDirection: 'column', alignItems: 'flex-start', padding: '10px 4px' }}
                onClick={() => {
                  const found = books.find((b) => b.id === h.book_id);
                  if (found) onOpenBook(found, h.chapter_index, h.paragraph_index);
                  else if (h.book_id) api.getBook(h.book_id).then((r) => onOpenBook(r.book, h.chapter_index, h.paragraph_index));
                }}
              >
                <div style={{ fontSize: 13.5, fontFamily: 'var(--font-display)', fontWeight: 600 }}>
                  《{h.book_title}》 · {h.chapter_title}
                </div>
                <div style={{ fontSize: 12.5, color: 'var(--ink-2)', marginTop: 3 }}>{h.snippet}</div>
              </button>
            ))}
          </div>
        </div>
      )}

      {loading ? (
        <div className="empty-state">加载中…</div>
      ) : books.length === 0 ? (
        <div className="empty-state">未找到匹配书籍。可在上方或“设置 → 本地书库”添加目录后扫描。</div>
      ) : (
        <div className="ed-list">
          {books.map((book) => (
            <div key={book.id} className="ed-row">
              <div style={{ cursor: 'pointer' }} onClick={() => onOpenBook(book)}>
                <BookCover book={book} />
              </div>
              <div style={{ minWidth: 0, cursor: 'pointer' }} onClick={() => onOpenBook(book)}>
                <div className="meta-inline">
                  <span className="ed-row-title">{book.title}</span>
                  <span className="tag">{book.format}</span>
                  {book.encoding && !/^utf-?8$/i.test(book.encoding) && <span className="tag">{book.encoding}</span>}
                  {book.missing && <span className="tag tag-danger">缺失</span>}
                </div>
                <div className="ed-row-meta">
                  {book.author || '佚名'} · {book.chapter_count} 章
                  {book.file_size > 0 ? ` · ${formatBytes(book.file_size)}` : ''}
                  {book.source_name ? ` · ${book.source_name}` : ''}
                  {book.progress_percent > 0 ? ` · 已读 ${book.progress_percent.toFixed(1)}%` : ''}
                </div>
              </div>
              <div className="ed-row-actions">
                <button className="btn btn-quiet btn-sm" title={book.in_shelf ? '移出书架' : '收入书架'} onClick={() => toggleShelf(book)}>
                  <Star
                    size={15}
                    strokeWidth={1.6}
                    fill={book.in_shelf ? 'var(--accent)' : 'none'}
                    color={book.in_shelf ? 'var(--accent)' : 'currentColor'}
                  />
                </button>
                <button
                  className="btn btn-quiet btn-sm"
                  title="编辑"
                  onClick={() => {
                    setEditing(book);
                    setEditTitle(book.title);
                    setEditAuthor(book.author);
                  }}
                >
                  <Edit3 size={14} strokeWidth={1.6} />
                </button>
                <button className="btn btn-quiet btn-sm" style={{ color: 'var(--danger)' }} title="移除索引" onClick={() => removeBook(book)}>
                  <Trash2 size={14} strokeWidth={1.6} />
                </button>
              </div>
            </div>
          ))}
        </div>
      )}

      {editing && (
        <div className="overlay-backdrop" onClick={() => setEditing(null)}>
          <div className="modal-center" onClick={(e) => e.stopPropagation()}>
            <h3 style={{ margin: '0 0 16px', fontFamily: 'var(--font-display)', fontSize: 18 }}>编辑书籍信息</h3>
            <div style={{ display: 'flex', flexDirection: 'column', gap: 10 }}>
              <label style={{ fontSize: 12.5, color: 'var(--ink-2)' }}>书名</label>
              <input className="input" value={editTitle} onChange={(e) => setEditTitle(e.target.value)} />
              <label style={{ fontSize: 12.5, color: 'var(--ink-2)' }}>作者</label>
              <input className="input" value={editAuthor} onChange={(e) => setEditAuthor(e.target.value)} />
              <div style={{ display: 'flex', justifyContent: 'flex-end', gap: 8, marginTop: 12 }}>
                <button className="btn" onClick={() => setEditing(null)}>取消</button>
                <button className="btn btn-primary" onClick={saveEdit}>保存</button>
              </div>
            </div>
          </div>
        </div>
      )}
      {confirmState && (
        <div className="overlay-backdrop" onClick={() => setConfirmState(null)}>
          <div className="modal-center" style={{ maxWidth: 380 }} onClick={(e) => e.stopPropagation()}>
            <h3 style={{ margin: '0 0 10px', fontFamily: 'var(--font-display)', fontSize: 18 }}>{confirmState.title}</h3>
            <p style={{ margin: '0 0 18px', fontSize: 13.5, color: 'var(--ink-2)', lineHeight: 1.6 }}>{confirmState.body}</p>
            <div style={{ display: 'flex', justifyContent: 'flex-end', gap: 8 }}>
              <button className="btn btn-sm" onClick={() => setConfirmState(null)}>取消</button>
              <button
                className="btn btn-sm btn-accent"
                onClick={async () => {
                  const fn = confirmState.onConfirm;
                  setConfirmState(null);
                  await fn();
                }}
              >
                {confirmState.confirmText}
              </button>
            </div>
          </div>
        </div>
      )}
    </div>
  );
}

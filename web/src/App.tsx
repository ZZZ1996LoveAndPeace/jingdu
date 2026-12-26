import { useCallback, useEffect, useState } from 'react';
import { BookMarked, Compass, Library, Settings } from 'lucide-react';
import { api, apiUrl, getBasePath, setAuthExpiredHandler } from './lib/api';
import { flushOfflineProgressQueue } from './lib/offline';
import { DEFAULT_SETTINGS, type Book, type CustomFont, type ReaderSettings } from './lib/types';
import { BookshelfPage } from './pages/BookshelfPage';
import { LibraryPage } from './pages/LibraryPage';
import { DiscoverPage } from './pages/DiscoverPage';
import { SettingsPage } from './pages/SettingsPage';
import { ReaderPage } from './pages/ReaderPage';

type Tab = 'shelf' | 'library' | 'discover' | 'settings';

const SETTINGS_CACHE_KEY = 'jingdu_reader_settings_v1';
const FROM_SHELF_FLAG = 'jingdu_nav_from_shelf';
const FROM_TAB_KEY = 'jingdu_nav_from_tab';

interface ParsedRoute {
  view: 'home' | 'reader';
  tab: Tab;
  bookId?: number;
  chapter?: number;
  paragraph?: number;
}

function isValidTab(v: string | null | undefined): v is Tab {
  return v === 'shelf' || v === 'library' || v === 'discover' || v === 'settings';
}

function homePath(tab: Tab = 'shelf'): string {
  const base = getBasePath();
  const root = base ? `${base}/` : '/';
  return tab === 'shelf' ? root : `${root}?tab=${tab}`;
}

function readerPath(bookId: number, chapter?: number, paragraph?: number): string {
  const base = getBasePath();
  const params = new URLSearchParams();
  if (chapter !== undefined && Number.isFinite(chapter) && chapter >= 0) {
    params.set('ch', String(chapter));
  }
  if (paragraph !== undefined && Number.isFinite(paragraph) && paragraph > 0) {
    params.set('p', String(paragraph));
  }
  const qs = params.toString();
  return `${base}/read/${bookId}${qs ? '?' + qs : ''}`;
}

function parseCurrentRoute(): ParsedRoute {
  const base = getBasePath();
  let rel = window.location.pathname || '/';
  if (base && rel.startsWith(base)) {
    rel = rel.slice(base.length) || '/';
  }
  const search = new URLSearchParams(window.location.search);

  // Match real path /read/:id (primary route for full WebView back-stack compatibility).
  const pathMatch = rel.match(/^\/read\/(\d+)\/?$/);
  // Also accept legacy #read/:id hash links gracefully.
  const hashMatch = (window.location.hash || '').match(/^#read\/(\d+)$/);
  const matched = pathMatch || hashMatch;

  if (matched) {
    const bookId = Number(matched[1]);
    const chRaw = search.get('ch');
    const pRaw = search.get('p');
    const ch = chRaw !== null && chRaw !== '' && Number.isFinite(Number(chRaw)) ? Number(chRaw) : undefined;
    const p = pRaw !== null && pRaw !== '' && Number.isFinite(Number(pRaw)) ? Number(pRaw) : undefined;
    return { view: 'reader', tab: 'shelf', bookId, chapter: ch, paragraph: p };
  }

  const tabParam = search.get('tab');
  const hashTab = (window.location.hash || '').match(/^#tab\/(shelf|library|discover|settings)$/)?.[1];
  const tab: Tab = isValidTab(tabParam) ? tabParam : isValidTab(hashTab) ? hashTab : 'shelf';
  return { view: 'home', tab };
}

function loadCachedSettings(): ReaderSettings {
  try {
    const raw = localStorage.getItem(SETTINGS_CACHE_KEY);
    if (!raw) return DEFAULT_SETTINGS;
    return { ...DEFAULT_SETTINGS, ...JSON.parse(raw) };
  } catch {
    return DEFAULT_SETTINGS;
  }
}

function cacheSettings(s: ReaderSettings): void {
  try {
    localStorage.setItem(SETTINGS_CACHE_KEY, JSON.stringify(s));
  } catch {
    // ignore storage quota errors
  }
}

function saveBookSnapshot(book: Book): void {
  const key = `jingdu_book_snap_${book.id}`;
  const raw = JSON.stringify(book);
  try {
    sessionStorage.setItem(key, raw);
  } catch {
    // ignore
  }
  try {
    localStorage.setItem(key, raw);
  } catch {
    // ignore
  }
}

function loadBookSnapshot(bookId: number): Book | null {
  const key = `jingdu_book_snap_${bookId}`;
  for (const store of [sessionStorage, localStorage]) {
    try {
      const raw = store.getItem(key);
      if (!raw) continue;
      const parsed = JSON.parse(raw) as Book;
      if (parsed && parsed.id === bookId) return parsed;
    } catch {
      // ignore
    }
  }
  return null;
}

export default function App() {
  const [route, setRoute] = useState<ParsedRoute>(() => parseCurrentRoute());
  const [tab, setTab] = useState<Tab>(() => parseCurrentRoute().tab);
  const [activeBook, setActiveBook] = useState<{ book: Book; chapter?: number; paragraph?: number } | null>(() => {
    const r = parseCurrentRoute();
    if (r.view === 'reader' && r.bookId) {
      const snap = loadBookSnapshot(r.bookId);
      if (snap) return { book: snap, chapter: r.chapter, paragraph: r.paragraph };
    }
    return null;
  });
  const [loadingRouteBook, setLoadingRouteBook] = useState<boolean>(() => {
    const r = parseCurrentRoute();
    return r.view === 'reader' && Boolean(r.bookId) && !loadBookSnapshot(r.bookId!);
  });
  const [settings, setSettings] = useState<ReaderSettings>(() => loadCachedSettings());
  const [fonts, setFonts] = useState<CustomFont[]>([]);
  const [toastMsg, setToastMsg] = useState('');

  const toast = useCallback((msg: string) => {
    setToastMsg(msg);
    window.clearTimeout((window as any).__readerToast);
    (window as any).__readerToast = window.setTimeout(() => setToastMsg(''), 2800);
  }, []);

  const loadFonts = useCallback(async () => {
    try {
      const res = await api.listFonts();
      const list = res.fonts || [];
      setFonts(list);
      const styleId = 'reader-custom-fonts';
      let el = document.getElementById(styleId) as HTMLStyleElement | null;
      if (!el) {
        el = document.createElement('style');
        el.id = styleId;
        document.head.appendChild(el);
      }
      el.textContent = list
        .map((f) => `@font-face { font-family: "${f.family}"; src: url("${apiUrl(`/api/fonts/${f.id}/file`)}"); font-display: swap; }`)
        .join('\n');
    } catch {
      // ignore offline
    }
  }, []);

  useEffect(() => {
    setAuthExpiredHandler(() => {
      toast('登录状态已过期，请刷新页面重试');
    });
    api
      .getSettings()
      .then((res) => {
        const merged = { ...DEFAULT_SETTINGS, ...(res.settings || {}) };
        setSettings(merged);
        cacheSettings(merged);
      })
      .catch(() => {});
    loadFonts();
    flushOfflineProgressQueue();

    const onOnline = () => {
      flushOfflineProgressQueue();
      toast('网络已恢复，离线进度已同步');
    };
    window.addEventListener('online', onOnline);
    return () => window.removeEventListener('online', onOnline);
  }, [loadFonts, toast]);

  // If landed directly on /read/:id without cached snapshot, fetch the book from API.
  useEffect(() => {
    if (route.view !== 'reader' || !route.bookId) {
      setActiveBook(null);
      setLoadingRouteBook(false);
      return;
    }
    const id = route.bookId;
    let cancelled = false;
    const snap = loadBookSnapshot(id);
    if (snap) {
      setActiveBook((cur) => (cur?.book.id === id ? cur : { book: snap, chapter: route.chapter, paragraph: route.paragraph }));
      setLoadingRouteBook(false);
    } else {
      setLoadingRouteBook(true);
    }
    api
      .getBook(id)
      .then((res) => {
        if (cancelled) return;
        saveBookSnapshot(res.book);
        setActiveBook((cur) =>
          cur?.book.id === id
            ? cur
            : { book: res.book, chapter: route.chapter, paragraph: route.paragraph }
        );
        setLoadingRouteBook(false);
      })
      .catch((e: any) => {
        if (cancelled) return;
        setLoadingRouteBook(false);
        if (!snap) {
          toast(e?.message || '无法打开该书籍');
          window.location.replace(homePath('shelf'));
        }
      });
    return () => {
      cancelled = true;
    };
  }, [route.view, route.bookId, route.chapter, route.paragraph, toast]);

  // Keep state aligned on browser popstate / hashchange (e.g. if BFCache or soft history triggers).
  useEffect(() => {
    const onRouteChange = () => {
      const next = parseCurrentRoute();
      setRoute(next);
      if (next.view === 'home') {
        setActiveBook(null);
        setTab(next.tab);
      }
    };
    window.addEventListener('popstate', onRouteChange);
    window.addEventListener('hashchange', onRouteChange);
    return () => {
      window.removeEventListener('popstate', onRouteChange);
      window.removeEventListener('hashchange', onRouteChange);
    };
  }, []);

  const switchTab = useCallback((nextTab: Tab) => {
    setTab(nextTab);
    try {
      // Replace (not push) so the WebView back stack stays strictly 2 levels: [selection -> reader].
      window.history.replaceState(null, '', homePath(nextTab));
    } catch {
      // ignore
    }
  }, []);

  const handleSettingsChange = (next: ReaderSettings) => {
    setSettings(next);
    cacheSettings(next);
    api.putSettings(next).catch(() => {});
  };

  // Use real full-document navigation (/read/:id) when entering Reader so Android/iOS/fnOS
  // Flutter InAppWebView triggers onLoadStart/onLoadStop & canGoBack() reliably.
  // Swiping inward from the screen edge will then go back cleanly to Bookshelf instead of exiting fnOS.
  const openBook = useCallback((book: Book, chapter?: number, paragraph?: number) => {
    saveBookSnapshot(book);
    try {
      sessionStorage.setItem(FROM_SHELF_FLAG, '1');
      sessionStorage.setItem(FROM_TAB_KEY, tab);
    } catch {
      // ignore
    }
    window.location.assign(readerPath(book.id, chapter, paragraph));
  }, [tab]);

  const closeBook = useCallback(() => {
    let fromShelf = false;
    let fromTab: Tab = 'shelf';
    try {
      fromShelf = sessionStorage.getItem(FROM_SHELF_FLAG) === '1';
      const rawTab = sessionStorage.getItem(FROM_TAB_KEY);
      if (isValidTab(rawTab)) fromTab = rawTab;
      sessionStorage.removeItem(FROM_SHELF_FLAG);
      sessionStorage.removeItem(FROM_TAB_KEY);
    } catch {
      // ignore
    }
    if (fromShelf && window.history.length > 1) {
      window.history.back();
      window.setTimeout(() => {
        if (parseCurrentRoute().view === 'reader') {
          window.location.replace(homePath(fromTab));
        }
      }, 280);
      return;
    }
    window.location.replace(homePath(fromTab));
  }, []);

  if (route.view === 'reader') {
    if (loadingRouteBook || !activeBook) {
      return (
        <div
          className="reader-root"
          data-reader-theme={settings.theme}
          style={{ alignItems: 'center', justifyContent: 'center', color: 'var(--r-muted)', fontSize: 14 }}
        >
          展卷中…
        </div>
      );
    }
    return (
      <>
        <ReaderPage
          book={activeBook.book}
          initialChapter={activeBook.chapter}
          initialParagraph={activeBook.paragraph}
          settings={settings}
          fonts={fonts}
          onSettingsChange={handleSettingsChange}
          onClose={closeBook}
          toast={toast}
        />
        {toastMsg && <div className="toast">{toastMsg}</div>}
      </>
    );
  }

  return (
    <div className="app-shell">
      <header className="topbar">
        <div className="topbar-inner">
          <button className="brand" onClick={() => switchTab('shelf')}>
            <span className="brand-seal">静</span>
            <span className="brand-name">静读</span>
            <span className="brand-sub">READER</span>
          </button>
          <nav className="nav-desktop">
            <button className={`nav-btn ${tab === 'shelf' ? 'active' : ''}`} onClick={() => switchTab('shelf')}>书架</button>
            <button className={`nav-btn ${tab === 'library' ? 'active' : ''}`} onClick={() => switchTab('library')}>书库</button>
            <button className={`nav-btn ${tab === 'discover' ? 'active' : ''}`} onClick={() => switchTab('discover')}>搜书</button>
            <button className={`nav-btn ${tab === 'settings' ? 'active' : ''}`} onClick={() => switchTab('settings')}>设置</button>
          </nav>
        </div>
      </header>

      <main className="app-main">
        {tab === 'shelf' && <BookshelfPage onOpenBook={openBook} onGoLibrary={() => switchTab('library')} toast={toast} />}
        {tab === 'library' && <LibraryPage onOpenBook={openBook} toast={toast} />}
        {tab === 'discover' && <DiscoverPage onOpenBook={openBook} toast={toast} />}
        {tab === 'settings' && <SettingsPage fonts={fonts} onFontsChanged={loadFonts} toast={toast} />}
      </main>

      <nav className="nav-mobile">
        <button className={tab === 'shelf' ? 'active' : ''} onClick={() => switchTab('shelf')}>
          <BookMarked size={19} strokeWidth={1.6} /><span>书架</span>
        </button>
        <button className={tab === 'library' ? 'active' : ''} onClick={() => switchTab('library')}>
          <Library size={19} strokeWidth={1.6} /><span>书库</span>
        </button>
        <button className={tab === 'discover' ? 'active' : ''} onClick={() => switchTab('discover')}>
          <Compass size={19} strokeWidth={1.6} /><span>搜书</span>
        </button>
        <button className={tab === 'settings' ? 'active' : ''} onClick={() => switchTab('settings')}>
          <Settings size={19} strokeWidth={1.6} /><span>设置</span>
        </button>
      </nav>

      {toastMsg && <div className="toast">{toastMsg}</div>}
    </div>
  );
}

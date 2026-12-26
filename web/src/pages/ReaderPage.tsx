import { memo, useCallback, useEffect, useLayoutEffect, useRef, useState } from 'react';
import {
  ArrowLeft,
  ArrowLeftRight,
  Bookmark as BookmarkIcon,
  ChevronLeft,
  ChevronRight,
  Download,
  List,
  MoreVertical,
  RefreshCw,
  Search,
  Settings,
  Star,
  X,
} from 'lucide-react';
import { api, apiUrl, detectDeviceName } from '../lib/api';
import {
  clearCachedChaptersForBook,
  countCachedChapters,
  getCachedChapter,
  loadLocalProgress,
  prefetchChapters,
  putCachedChapter,
  queueOfflineProgress,
  saveLocalProgress,
} from '../lib/offline';
import type {
  Book,
  Bookmark,
  ChapterMeta,
  ChapterPayload,
  CustomFont,
  ReaderSettings,
  ReaderTheme,
  ReadingProgress,
  SearchHit,
  SearchResultItem,
} from '../lib/types';

interface Props {
  book: Book;
  initialChapter?: number;
  initialParagraph?: number;
  settings: ReaderSettings;
  fonts: CustomFont[];
  onSettingsChange: (next: ReaderSettings) => void;
  onClose: () => void;
  toast: (msg: string) => void;
}

type RestoreTarget =
  | { kind: 'end'; shouldPersist: boolean }
  | { kind: 'pos'; paragraph: number; charOffset: number; fragment?: string | null; shouldPersist: boolean };

const COL_GAP = 44;
const EDGE_GUARD_PX = 24;
const PAGE_TRANSITION = 'transform 0.2s cubic-bezier(0.22, 1, 0.36, 1)';

const PAPERS: { key: ReaderTheme; label: string; bg: string; fg: string }[] = [
  { key: 'light', label: '道林', bg: '#FAF9F6', fg: '#1F1D1A' },
  { key: 'sepia', label: '宣纸', bg: '#F3ECD8', fg: '#2E261D' },
  { key: 'green', label: '竹青', bg: '#E5EDE0', fg: '#232E23' },
  { key: 'dark', label: '松烟', bg: '#18181A', fg: '#C8C4BC' },
  { key: 'oled', label: '墨黑', bg: '#000000', fg: '#B4B0A8' },
];

const ChapterBody = memo(function ChapterBody({
  loading,
  chapterData,
  chapterIdx,
  totalChapters,
}: {
  loading: boolean;
  chapterData: ChapterPayload | null;
  chapterIdx: number;
  totalChapters: number;
}) {
  if (loading && !chapterData) {
    return <div style={{ padding: '72px 0', textAlign: 'center', color: 'var(--r-muted)' }}>展卷中…</div>;
  }
  if (!chapterData) {
    return <div style={{ padding: '72px 0', textAlign: 'center', color: 'var(--r-muted)' }}>暂无内容</div>;
  }
  const opener = (
    <header className="reader-chapter-opener">
      <div className="reader-chapter-index">
        第 {chapterIdx + 1} / {Math.max(1, totalChapters)} 章
      </div>
      <h1 className="reader-chapter-heading">{chapterData.title}</h1>
      <div className="reader-chapter-rule" />
    </header>
  );
  if (chapterData.format === 'epub') {
    return (
      <>
        {opener}
        <div dangerouslySetInnerHTML={{ __html: chapterData.html || '' }} />
      </>
    );
  }
  return (
    <>
      {opener}
      {(chapterData.paragraphs || []).map((p, i) => (
        <p key={i} data-p={i}>{p}</p>
      ))}
    </>
  );
});

function roundPct(pct: number): number {
  const clamped = Math.min(100, Math.max(0, pct));
  return Math.round(clamped * 10) / 10;
}

function findPagedParagraphAt(colEl: HTMLElement, targetPageIdx: number, step: number): number {
  if (step <= 0) return 0;
  const nodes = colEl.querySelectorAll<HTMLElement>('[data-p]');
  const n = nodes.length;
  if (n === 0) return 0;

  const colLeft = colEl.getBoundingClientRect().left;
  const pageOf = (el: HTMLElement): { start: number; end: number } => {
    const rects = el.getClientRects();
    const first = rects.length > 0 ? rects[0] : el.getBoundingClientRect();
    const last = rects.length > 0 ? rects[rects.length - 1] : first;
    const s = Math.max(0, Math.floor((first.left - colLeft + 4) / step));
    const e = Math.max(s, Math.floor((last.left - colLeft + 4) / step));
    return { start: s, end: e };
  };

  // Binary search for the first paragraph whose start column >= targetPageIdx.
  let lo = 0;
  let hi = n - 1;
  let ans = n;
  while (lo <= hi) {
    const mid = (lo + hi) >> 1;
    const p = pageOf(nodes[mid]);
    if (p.start >= targetPageIdx) {
      ans = mid;
      hi = mid - 1;
    } else {
      lo = mid + 1;
    }
  }

  if (ans < n) {
    const p = pageOf(nodes[ans]);
    if (p.start === targetPageIdx) {
      return Number(nodes[ans].dataset.p || '0');
    }
  }
  // If no paragraph starts on targetPageIdx (e.g., a long paragraph spans across this page),
  // pick the preceding paragraph whose span covers this page.
  if (ans > 0) {
    return Number(nodes[ans - 1].dataset.p || '0');
  }
  return Number(nodes[0].dataset.p || '0');
}

function findScrollParagraphAt(vp: HTMLElement): number {
  const nodes = vp.querySelectorAll<HTMLElement>('[data-p]');
  const n = nodes.length;
  if (n === 0) return 0;
  const vpTop = vp.getBoundingClientRect().top - 16;

  let lo = 0;
  let hi = n - 1;
  let ans = n - 1;
  while (lo <= hi) {
    const mid = (lo + hi) >> 1;
    const top = nodes[mid].getBoundingClientRect().top;
    if (top >= vpTop) {
      ans = mid;
      hi = mid - 1;
    } else {
      lo = mid + 1;
    }
  }
  return Number(nodes[ans].dataset.p || '0');
}

export function ReaderPage({
  book: initialBook,
  initialChapter,
  initialParagraph,
  settings,
  fonts,
  onSettingsChange,
  onClose,
  toast,
}: Props) {
  const initialLocalProg = useRef<ReadingProgress | null>(loadLocalProgress(initialBook.id));
  const initialGuessChapter = (() => {
    if (initialChapter !== undefined) return initialChapter;
    const lp = initialLocalProg.current;
    if (lp && lp.updated_at >= (initialBook.progress_updated_at || 0)) {
      return Math.max(0, lp.chapter_index || 0);
    }
    return Math.max(0, initialBook.progress_chapter_index || 0);
  })();

  const [book, setBook] = useState<Book>(initialBook);
  const [chapters, setChapters] = useState<ChapterMeta[]>([]);
  const [chapterIdx, setChapterIdx] = useState<number>(initialGuessChapter);
  const [chapterData, setChapterData] = useState<ChapterPayload | null>(null);
  const [loading, setLoading] = useState(true);
  const [showHUD, setShowHUD] = useState(false);
  const [activePanel, setActivePanel] = useState<'none' | 'toc' | 'bookmarks' | 'settings' | 'search' | 'more' | 'switch'>('none');
  const [displayPercent, setDisplayPercent] = useState<number>(() => {
    const lp = initialLocalProg.current;
    if (lp && lp.updated_at >= (initialBook.progress_updated_at || 0)) {
      return lp.percent || 0;
    }
    return initialBook.progress_percent || 0;
  });

  // Pagination state & layout refs
  const [pageIdx, setPageIdx] = useState(0);
  const [pageCount, setPageCount] = useState(1);
  const [pagedStep, setPagedStep] = useState(0);
  const pagedViewportRef = useRef<HTMLDivElement>(null);
  const pagedClipRef = useRef<HTMLDivElement>(null);
  const pagedColRef = useRef<HTMLDivElement>(null);
  const scrollRef = useRef<HTMLDivElement>(null);
  const tocListRef = useRef<HTMLDivElement>(null);

  // Mutable refs for 60fps zero-react-render touch dragging & accurate async callbacks
  const pageIdxRef = useRef(0);
  const pageCountRef = useRef(1);
  const pagedStepRef = useRef(0);
  const chapterIdxRef = useRef(initialGuessChapter);
  const chaptersRef = useRef<ChapterMeta[]>([]);
  const chapterDataRef = useRef<ChapterPayload | null>(null);
  const bookRef = useRef<Book>(initialBook);
  const showHUDRef = useRef(false);
  const activePanelRef = useRef(activePanel);
  const lightboxRef = useRef<string | null>(null);
  const suppressClickUntilRef = useRef(0);
  const isDraggingRef = useRef(false);
  const bootstrappedRef = useRef(false);
  const readyToSaveRef = useRef(false);
  const loadedChapterKeyRef = useRef<string>('');
  const [restoreVersion, setRestoreVersion] = useState(0);

  const pendingRestoreRef = useRef<RestoreTarget | null>({
    kind: 'pos',
    paragraph:
      initialParagraph !== undefined
        ? initialParagraph
        : initialLocalProg.current && initialLocalProg.current.updated_at >= (initialBook.progress_updated_at || 0)
          ? initialLocalProg.current.paragraph_index || 0
          : 0,
    charOffset:
      initialParagraph !== undefined
        ? 0
        : initialLocalProg.current && initialLocalProg.current.updated_at >= (initialBook.progress_updated_at || 0)
          ? initialLocalProg.current.char_offset || 0
          : 0,
    shouldPersist: false,
  });

  const progressRef = useRef<ReadingProgress>({
    book_id: initialBook.id,
    chapter_index: initialGuessChapter,
    paragraph_index: pendingRestoreRef.current?.kind === 'pos' ? pendingRestoreRef.current.paragraph : 0,
    char_offset: pendingRestoreRef.current?.kind === 'pos' ? pendingRestoreRef.current.charOffset : 0,
    percent: displayPercent,
    chapter_title:
      (initialLocalProg.current && initialLocalProg.current.updated_at >= (initialBook.progress_updated_at || 0)
        ? initialLocalProg.current.chapter_title
        : initialBook.progress_chapter_title) || '',
    device_name: detectDeviceName(),
    version: 0,
    updated_at:
      initialLocalProg.current && initialLocalProg.current.updated_at >= (initialBook.progress_updated_at || 0)
        ? initialLocalProg.current.updated_at
        : initialBook.progress_updated_at || 0,
  });
  const saveTimerRef = useRef<number | null>(null);
  const scrollSaveThrottleRef = useRef(0);

  const [tocFilter, setTocFilter] = useState('');
  const [tocDesc, setTocDesc] = useState(false);
  const [bookmarks, setBookmarks] = useState<Bookmark[]>([]);
  const [bmNote, setBmNote] = useState('');
  const [searchQ, setSearchQ] = useState('');
  const [searchHits, setSearchHits] = useState<SearchHit[]>([]);
  const [encodingChoice, setEncodingChoice] = useState(initialBook.encoding || 'UTF-8');
  const [customRule, setCustomRule] = useState(initialBook.chapter_rule || '');
  const [cachedCount, setCachedCount] = useState(0);
  const [cachingMsg, setCachingMsg] = useState('');
  const [lightboxSrc, setLightboxSrc] = useState<string | null>(null);
  const [switchCandidates, setSwitchCandidates] = useState<SearchResultItem[]>([]);
  const [switchLoading, setSwitchLoading] = useState(false);

  // Sync latest values into refs
  pageIdxRef.current = pageIdx;
  pageCountRef.current = pageCount;
  pagedStepRef.current = pagedStep;
  chapterIdxRef.current = chapterIdx;
  chaptersRef.current = chapters;
  chapterDataRef.current = chapterData;
  bookRef.current = book;
  showHUDRef.current = showHUD;
  activePanelRef.current = activePanel;
  lightboxRef.current = lightboxSrc;

  const fontStyleFamily =
    settings.fontFamily === 'system'
      ? 'var(--font-ui)'
      : settings.fontFamily === 'serif'
        ? 'var(--font-display)'
        : settings.fontFamily === 'kai'
          ? 'var(--font-kai)'
          : `"${settings.fontFamily}", var(--font-display)`;

  const persistProgress = useCallback(
    (override?: Partial<ReadingProgress>, immediate = false, delayMs = 350) => {
      const next: ReadingProgress = {
        ...progressRef.current,
        ...override,
        book_id: bookRef.current.id,
        device_name: detectDeviceName(),
        updated_at: Date.now(),
      };
      progressRef.current = next;
      if (typeof next.percent === 'number') setDisplayPercent(next.percent);
      // Synchronous local mirror ensures instant restore even if app/WebView is killed immediately.
      saveLocalProgress(next);

      const send = async () => {
        try {
          if (!navigator.onLine) {
            await queueOfflineProgress(next);
            return;
          }
          await api.putProgress(next.book_id, next);
        } catch {
          await queueOfflineProgress(next);
        }
      };

      if (saveTimerRef.current) window.clearTimeout(saveTimerRef.current);
      if (immediate) {
        void send();
      } else {
        saveTimerRef.current = window.setTimeout(() => {
          void send();
        }, delayMs);
      }
    },
    []
  );

  const flushProgressKeepalive = useCallback((useKeepaliveFetch = false) => {
    if (!bootstrappedRef.current || !readyToSaveRef.current) return;
    if (saveTimerRef.current) {
      window.clearTimeout(saveTimerRef.current);
      saveTimerRef.current = null;
    }
    const payloadObj: ReadingProgress = {
      ...progressRef.current,
      book_id: bookRef.current.id,
      device_name: detectDeviceName(),
      updated_at: Date.now(),
    };
    progressRef.current = payloadObj;
    saveLocalProgress(payloadObj);

    const json = JSON.stringify(payloadObj);
    if (!navigator.onLine) {
      void queueOfflineProgress(payloadObj);
      return;
    }
    if (useKeepaliveFetch) {
      try {
        void fetch(apiUrl(`/api/books/${payloadObj.book_id}/progress`), {
          method: 'PUT',
          headers: { 'Content-Type': 'application/json' },
          body: json,
          credentials: 'same-origin',
          keepalive: true,
        }).catch(() => {
          void queueOfflineProgress(payloadObj);
        });
        return;
      } catch {
        // fall through to sendBeacon
      }
    }
    const url = apiUrl(`/api/books/${payloadObj.book_id}/progress/beacon`);
    const sent = navigator.sendBeacon?.(url, new Blob([json], { type: 'application/json' }));
    if (!sent) {
      void api.putProgress(payloadObj.book_id, payloadObj).catch(() => queueOfflineProgress(payloadObj));
    }
  }, []);

  const scheduleAdjacentPrefetch = useCallback((bookId: number, idx: number, total: number) => {
    if (!navigator.onLine || total <= 1) return;
    window.setTimeout(() => {
      if (bookRef.current.id !== bookId || chapterIdxRef.current !== idx) return;
      const tasks: Promise<unknown>[] = [];
      if (idx + 1 < total) {
        tasks.push(prefetchChapters(bookId, idx + 1, 2, total));
      }
      if (idx > 0) {
        tasks.push(prefetchChapters(bookId, idx - 1, 1, total));
      }
      void Promise.all(tasks).then(() =>
        countCachedChapters(bookId).then((c) => {
          if (bookRef.current.id === bookId) setCachedCount(c);
        })
      );
    }, 320);
  }, []);

  // Fast non-waterfall bootstrap on mount:
  // 1) Try IndexedDB cache immediately for instant <5ms render.
  // 2) Fetch TOC + progress + initial chapter in ONE parallel round-trip.
  // 3) Load bookmarks independently in background.
  useEffect(() => {
    let cancelled = false;
    bootstrappedRef.current = false;
    readyToSaveRef.current = false;
    loadedChapterKeyRef.current = '';

    const bookId = initialBook.id;
    const guessIdx = initialGuessChapter;

    void api
      .listBookmarks(bookId)
      .then((res) => {
        if (!cancelled) setBookmarks(res.bookmarks || []);
      })
      .catch(() => {});

    (async () => {
      try {
        // Step 1: Check local chapter cache first (instant paint if fresh).
        const cached = await getCachedChapter(bookId, guessIdx, initialBook.chapter_count || undefined);
        if (cancelled) return;
        let preloadedPayload: ChapterPayload | null = null;
        if (cached && initialBook.kind === 'local') {
          preloadedPayload = cached;
          setChapterData(cached);
          setLoading(false);
        }

        // Step 2: Parallel fetch TOC + remote progress + chapter (if not already cached locally).
        const [tocRes, remoteProg, fetchedChapter] = await Promise.all([
          api.listChapters(bookId),
          api.getProgress(bookId),
          preloadedPayload
            ? Promise.resolve(preloadedPayload)
            : navigator.onLine
              ? api.getChapter(bookId, guessIdx).catch(() => cached)
              : Promise.resolve(cached),
        ]);
        if (cancelled) return;

        const freshBook = tocRes.book;
        const chs = tocRes.chapters || [];
        setBook(freshBook);
        setChapters(chs);
        setEncodingChoice(freshBook.encoding || 'UTF-8');
        setCustomRule(freshBook.chapter_rule || '');

        // Reconcile localStorage progress vs server progress (LWW by updated_at).
        const lp = loadLocalProgress(bookId);
        const useLocal =
          initialChapter === undefined &&
          lp !== null &&
          (lp.updated_at || 0) > (remoteProg.updated_at || 0) &&
          lp.chapter_index >= 0 &&
          lp.chapter_index < Math.max(1, chs.length);
        const authProg = useLocal ? lp! : remoteProg;

        if (useLocal && navigator.onLine) {
          void api.putProgress(bookId, lp!).catch(() => {});
        }

        const startIdx =
          initialChapter !== undefined
            ? Math.min(Math.max(0, initialChapter), Math.max(0, chs.length - 1))
            : Math.min(Math.max(0, authProg.chapter_index || 0), Math.max(0, chs.length - 1));
        const startPara = initialParagraph !== undefined ? initialParagraph : authProg.paragraph_index || 0;
        const startCharOff = initialParagraph !== undefined ? 0 : authProg.char_offset || 0;

        progressRef.current = {
          ...progressRef.current,
          ...authProg,
          book_id: bookId,
          chapter_index: startIdx,
          paragraph_index: startPara,
          char_offset: startCharOff,
          chapter_title: authProg.chapter_title || chs[startIdx]?.title || '',
        };
        if (typeof authProg.percent === 'number' && authProg.percent > 0) {
          setDisplayPercent(authProg.percent);
        } else if (chs.length > 0) {
          const calcPct = roundPct(((startIdx + startCharOff / 10000) / chs.length) * 100);
          setDisplayPercent(calcPct);
        }

        pendingRestoreRef.current = {
          kind: 'pos',
          paragraph: startPara,
          charOffset: startCharOff,
          shouldPersist: initialChapter !== undefined,
        };
        bootstrappedRef.current = true;

        const payloadValid =
          fetchedChapter !== null &&
          startIdx === guessIdx &&
          (freshBook.chapter_count === 0 || fetchedChapter.chapter_count === freshBook.chapter_count);

        if (payloadValid && fetchedChapter) {
          loadedChapterKeyRef.current = `${bookId}:${startIdx}:${freshBook.chapter_count}`;
          setChapterIdx(startIdx);
          setChapterData(fetchedChapter);
          setLoading(false);
          setRestoreVersion((v) => v + 1);
          // Background cache write — NEVER block rendering.
          void putCachedChapter(fetchedChapter);
          scheduleAdjacentPrefetch(bookId, startIdx, chs.length);
        } else {
          // Chapter index changed (e.g., synced from another device or book was re-split).
          loadedChapterKeyRef.current = '';
          setChapterData(null);
          setLoading(true);
          setChapterIdx(startIdx);
        }

        void countCachedChapters(bookId).then((c) => !cancelled && setCachedCount(c));
      } catch (e: any) {
        if (!cancelled) {
          toast(e.message || '加载目录失败');
          setLoading(false);
        }
      }
    })();

    return () => {
      cancelled = true;
    };
  }, [initialBook.id]);

  // Auto-scroll active chapter into view when opening TOC.
  useEffect(() => {
    if (activePanel !== 'toc') return;
    requestAnimationFrame(() => {
      const el = tocListRef.current?.querySelector('.toc-item.active');
      el?.scrollIntoView({ block: 'center' });
    });
  }, [activePanel]);

  // Load chapter on chapterIdx change (cache-first for local books, non-blocking IDB write).
  useEffect(() => {
    if (chapters.length === 0) return;
    const key = `${book.id}:${chapterIdx}:${book.chapter_count}`;
    if (loadedChapterKeyRef.current === key && chapterDataRef.current) {
      return;
    }

    let cancelled = false;
    (async () => {
      // Cache-first for local books makes chapter turns & reopens instant (0ms).
      let payload: ChapterPayload | null = null;
      if (book.kind === 'local') {
        payload = await getCachedChapter(book.id, chapterIdx, book.chapter_count || chapters.length);
      }

      if (!payload) {
        setLoading(true);
        try {
          if (navigator.onLine) {
            payload = await api.getChapter(book.id, chapterIdx);
          } else {
            payload = await getCachedChapter(book.id, chapterIdx);
          }
        } catch {
          payload = await getCachedChapter(book.id, chapterIdx);
        }
      }

      if (cancelled) return;
      if (!payload) {
        toast('章节加载失败（离线状态下请先缓存）');
        setLoading(false);
        return;
      }

      loadedChapterKeyRef.current = key;
      setChapterData(payload);
      setLoading(false);
      setRestoreVersion((v) => v + 1);

      // Write to IndexedDB in background after state update so paint is unblocked.
      void putCachedChapter(payload);
      scheduleAdjacentPrefetch(book.id, chapterIdx, chapters.length);
    })();

    return () => {
      cancelled = true;
    };
  }, [book.id, book.kind, book.chapter_count, chapterIdx, chapters.length, scheduleAdjacentPrefetch, toast]);

  // Helper to apply transform cleanly on paged columns
  const applyColumnTransform = useCallback((targetPage: number, step: number, animate: boolean) => {
    const colEl = pagedColRef.current;
    if (!colEl) return;
    colEl.style.transition = animate ? PAGE_TRANSITION : 'none';
    colEl.style.transform = `translate3d(${-targetPage * step}px, 0, 0)`;
  }, []);

  // Measure & persist current paginated page position (paragraph_index + char_offset + percent)
  const recordPaginatedPosition = useCallback(
    (targetPage: number, totalPages: number, step: number, immediate = false) => {
      const colEl = pagedColRef.current;
      const chs = chaptersRef.current;
      const curCh = chapterIdxRef.current;
      const para = colEl ? findPagedParagraphAt(colEl, targetPage, step) : 0;
      const inChFrac = totalPages > 1 ? targetPage / (totalPages - 1) : 0;
      const charOff = Math.min(10000, Math.max(0, Math.round(inChFrac * 10000)));
      const overallFrac = (curCh + (totalPages > 1 ? targetPage / (totalPages - 1) : 1)) / Math.max(1, chs.length);
      persistProgress(
        {
          chapter_index: curCh,
          paragraph_index: para,
          char_offset: charOff,
          percent: roundPct(overallFrac * 100),
          chapter_title: chapterDataRef.current?.title || chs[curCh]?.title || '',
        },
        immediate,
        350
      );
    },
    [persistProgress]
  );

  // Recalculate CSS multi-column page count & restore target page WITHOUT flash!
  const recalcPages = useCallback(() => {
    if (settings.readingMode !== 'paginated' || !pagedClipRef.current || !pagedColRef.current) return;
    const clipW = pagedClipRef.current.clientWidth;
    if (clipW <= 0) return;
    const step = clipW + COL_GAP;
    const colEl = pagedColRef.current;
    colEl.style.columnWidth = `${clipW}px`;
    const totalW = colEl.scrollWidth;
    const count = Math.max(1, Math.round((totalW + COL_GAP) / step));

    setPagedStep(step);
    pagedStepRef.current = step;
    setPageCount(count);
    pageCountRef.current = count;

    const pending = pendingRestoreRef.current;
    if (pending && chapterDataRef.current) {
      let targetPage = 0;
      if (pending.kind === 'end') {
        targetPage = count - 1;
      } else if (pending.fragment) {
        const fragEl = colEl.querySelector(`[id="${CSS.escape(pending.fragment)}"]`) as HTMLElement | null;
        if (fragEl) {
          const colLeft = colEl.getBoundingClientRect().left;
          const r = fragEl.getClientRects()[0] || fragEl.getBoundingClientRect();
          targetPage = Math.max(0, Math.min(count - 1, Math.floor((r.left - colLeft + 4) / step)));
        }
      } else {
        let matchedByPara = false;
        if (pending.paragraph > 0) {
          const paraEl = colEl.querySelector<HTMLElement>(`[data-p="${pending.paragraph}"]`);
          if (paraEl) {
            const colLeft = colEl.getBoundingClientRect().left;
            const rects = paraEl.getClientRects();
            const first = rects.length > 0 ? rects[0] : paraEl.getBoundingClientRect();
            const last = rects.length > 0 ? rects[rects.length - 1] : first;
            const pStart = Math.max(0, Math.min(count - 1, Math.floor((first.left - colLeft + 4) / step)));
            const pEnd = Math.max(pStart, Math.min(count - 1, Math.floor((last.left - colLeft + 4) / step)));
            if (pending.charOffset > 0 && pEnd > pStart && count > 1) {
              const ratioPage = Math.max(0, Math.min(count - 1, Math.round((pending.charOffset / 10000) * (count - 1))));
              targetPage = ratioPage >= pStart && ratioPage <= pEnd ? ratioPage : pStart;
            } else {
              targetPage = pStart;
            }
            matchedByPara = true;
          }
        }
        if (!matchedByPara && pending.charOffset > 0 && count > 1) {
          targetPage = Math.max(0, Math.min(count - 1, Math.round((pending.charOffset / 10000) * (count - 1))));
        }
      }

      applyColumnTransform(targetPage, step, false);
      pageIdxRef.current = targetPage;
      setPageIdx(targetPage);
      pendingRestoreRef.current = null;
      readyToSaveRef.current = true;

      if (pending.shouldPersist) {
        recordPaginatedPosition(targetPage, count, step, true);
      } else {
        // Keep progressRef aligned without clobbering saved updated_at unnecessarily.
        const chs = chaptersRef.current;
        const curCh = chapterIdxRef.current;
        const pct = roundPct(((curCh + (count > 1 ? targetPage / (count - 1) : 1)) / Math.max(1, chs.length)) * 100);
        setDisplayPercent(pct);
      }
      return;
    }

    // Normal resize / font-load reflow: clamp current page and re-apply exact transform.
    const clamped = Math.min(pageIdxRef.current, count - 1);
    if (clamped !== pageIdxRef.current) {
      pageIdxRef.current = clamped;
      setPageIdx(clamped);
    }
    if (!isDraggingRef.current) {
      applyColumnTransform(clamped, step, false);
    }
  }, [settings.readingMode, applyColumnTransform, recordPaginatedPosition]);

  // Run layout + restore synchronously after DOM commit so user NEVER sees a flash of page 1!
  useLayoutEffect(() => {
    if (settings.readingMode === 'paginated') {
      recalcPages();
      return;
    }
    // Scroll mode restore
    const pending = pendingRestoreRef.current;
    const vp = scrollRef.current;
    if (!pending || !vp || !chapterData) return;

    if (pending.kind === 'end') {
      vp.scrollTop = vp.scrollHeight;
    } else if (pending.fragment) {
      const el = vp.querySelector(`[id="${CSS.escape(pending.fragment)}"]`);
      if (el) el.scrollIntoView({ behavior: 'auto', block: 'start' });
      else vp.scrollTop = 0;
    } else if (pending.paragraph > 0) {
      const el = vp.querySelector(`[data-p="${pending.paragraph}"]`);
      if (el) el.scrollIntoView({ behavior: 'auto', block: 'start' });
      else if (pending.charOffset > 0) {
        vp.scrollTop = Math.round((pending.charOffset / 10000) * Math.max(0, vp.scrollHeight - vp.clientHeight));
      } else {
        vp.scrollTop = 0;
      }
    } else if (pending.charOffset > 0) {
      vp.scrollTop = Math.round((pending.charOffset / 10000) * Math.max(0, vp.scrollHeight - vp.clientHeight));
    } else {
      vp.scrollTop = 0;
    }

    pendingRestoreRef.current = null;
    readyToSaveRef.current = true;

    if (pending.shouldPersist) {
      const maxScroll = Math.max(1, vp.scrollHeight - vp.clientHeight);
      const frac = Math.min(1, Math.max(0, vp.scrollTop / maxScroll));
      const para = findScrollParagraphAt(vp);
      const pct = roundPct(((chapterIdx + frac) / Math.max(1, chapters.length)) * 100);
      persistProgress(
        {
          chapter_index: chapterIdx,
          paragraph_index: para,
          char_offset: Math.round(frac * 10000),
          percent: pct,
          chapter_title: chapterData.title,
        },
        true
      );
    }
  }, [
    chapterData,
    restoreVersion,
    settings.readingMode,
    settings.fontSize,
    settings.lineHeight,
    settings.paragraphSpacing,
    settings.marginX,
    settings.fontFamily,
    recalcPages,
    chapterIdx,
    chapters.length,
    persistProgress,
  ]);

  // Watch container resizes & webfont completion for paginated mode.
  useEffect(() => {
    if (settings.readingMode !== 'paginated') return;
    const clip = pagedClipRef.current;
    const ro = clip && typeof ResizeObserver !== 'undefined' ? new ResizeObserver(() => recalcPages()) : null;
    if (ro && clip) ro.observe(clip);
    window.addEventListener('resize', recalcPages);
    let active = true;
    document.fonts?.ready?.then(() => {
      if (active) recalcPages();
    });
    return () => {
      active = false;
      ro?.disconnect();
      window.removeEventListener('resize', recalcPages);
    };
  }, [settings.readingMode, recalcPages]);

  // Preserve exact paragraph when toggling readingMode or typography settings.
  const handleReaderSettingChange = useCallback(
    (next: ReaderSettings) => {
      if (
        readyToSaveRef.current &&
        (next.readingMode !== settings.readingMode ||
          next.fontSize !== settings.fontSize ||
          next.lineHeight !== settings.lineHeight ||
          next.paragraphSpacing !== settings.paragraphSpacing ||
          next.marginX !== settings.marginX ||
          next.fontFamily !== settings.fontFamily)
      ) {
        pendingRestoreRef.current = {
          kind: 'pos',
          paragraph: progressRef.current.paragraph_index || 0,
          charOffset: progressRef.current.char_offset || 0,
          shouldPersist: false,
        };
      }
      onSettingsChange(next);
    },
    [settings, onSettingsChange]
  );

  // Sync on hide/close via keepalive/sendBeacon + focus pull notification.
  useEffect(() => {
    const onVis = () => {
      if (document.visibilityState === 'hidden') {
        flushProgressKeepalive(false);
      } else if (document.visibilityState === 'visible') {
        api
          .getProgress(book.id)
          .then((remote) => {
            if (
              remote.updated_at > (progressRef.current.updated_at || 0) + 3000 &&
              remote.device_name !== detectDeviceName()
            ) {
              toast(`已在「${remote.device_name || '其他设备'}」读至：${remote.chapter_title}`);
            }
          })
          .catch(() => {});
      }
    };
    const onPageHide = () => flushProgressKeepalive(false);
    document.addEventListener('visibilitychange', onVis);
    window.addEventListener('pagehide', onPageHide);
    window.addEventListener('beforeunload', onPageHide);
    return () => {
      document.removeEventListener('visibilitychange', onVis);
      window.removeEventListener('pagehide', onPageHide);
      window.removeEventListener('beforeunload', onPageHide);
      flushProgressKeepalive(true);
    };
  }, [book.id, toast, flushProgressKeepalive]);

  useEffect(() => {
    const t = window.setInterval(() => {
      if (document.visibilityState === 'visible' && navigator.onLine) {
        api.statsHeartbeat(30).catch(() => {});
      }
    }, 30000);
    return () => window.clearInterval(t);
  }, []);

  const goChapter = useCallback((idx: number, para = 0, frag: string | null = null, goToEnd = false) => {
    const chs = chaptersRef.current;
    if (idx < 0 || idx >= chs.length) return;
    pendingRestoreRef.current = goToEnd
      ? { kind: 'end', shouldPersist: true }
      : { kind: 'pos', paragraph: para, charOffset: 0, fragment: frag, shouldPersist: true };
    loadedChapterKeyRef.current = '';
    setChapterIdx(idx);
    setActivePanel('none');
    setShowHUD(false);
  }, []);

  const commitPageChange = useCallback(
    (nextPage: number, animate = true) => {
      const total = pageCountRef.current;
      const step = pagedStepRef.current;
      const clamped = Math.max(0, Math.min(total - 1, nextPage));
      pageIdxRef.current = clamped;
      applyColumnTransform(clamped, step, animate);
      setPageIdx(clamped);
      recordPaginatedPosition(clamped, total, step, false);
    },
    [applyColumnTransform, recordPaginatedPosition]
  );

  const turnPage = useCallback(
    (dir: -1 | 1) => {
      if (settings.readingMode === 'paginated') {
        const cur = pageIdxRef.current;
        const total = pageCountRef.current;
        const curCh = chapterIdxRef.current;
        const chLen = chaptersRef.current.length;
        if (dir === 1) {
          if (cur + 1 < total) {
            commitPageChange(cur + 1, true);
          } else if (curCh + 1 < chLen) {
            goChapter(curCh + 1);
          } else {
            toast('已是最后一页');
          }
        } else {
          if (cur > 0) {
            commitPageChange(cur - 1, true);
          } else if (curCh > 0) {
            goChapter(curCh - 1, 0, null, true);
          } else {
            toast('已是第一页');
          }
        }
        return;
      }
      if (scrollRef.current) {
        scrollRef.current.scrollBy({
          top: dir * Math.round(scrollRef.current.clientHeight * 0.85),
          behavior: 'smooth',
        });
      }
    },
    [settings.readingMode, commitPageChange, goChapter, toast]
  );

  // Native non-passive touch listeners for true 60fps follow-finger paginated swipe.
  useEffect(() => {
    if (settings.readingMode !== 'paginated') return;
    const vp = pagedViewportRef.current;
    if (!vp) return;

    let active = false;
    let startX = 0;
    let startY = 0;
    let lastX = 0;
    let lastTime = 0;
    let prevX = 0;
    let prevTime = 0;
    let lock: 'none' | 'horizontal' | 'vertical' = 'none';

    const onTouchStart = (e: TouchEvent) => {
      if (e.touches.length !== 1) return;
      if (activePanelRef.current !== 'none' || lightboxRef.current || showHUDRef.current) return;
      const t = e.touches[0];
      // Leave extreme screen edges to OS edge-swipe back gesture so back returns to Bookshelf cleanly.
      if (t.clientX < EDGE_GUARD_PX || t.clientX > window.innerWidth - EDGE_GUARD_PX) {
        active = false;
        return;
      }
      active = true;
      lock = 'none';
      startX = lastX = prevX = t.clientX;
      startY = t.clientY;
      lastTime = prevTime = performance.now();
    };

    const onTouchMove = (e: TouchEvent) => {
      if (!active || e.touches.length !== 1) return;
      const t = e.touches[0];
      const dx = t.clientX - startX;
      const dy = t.clientY - startY;

      if (lock === 'none') {
        if (Math.hypot(dx, dy) < 6) return;
        if (Math.abs(dx) >= Math.abs(dy) * 0.85) {
          lock = 'horizontal';
          isDraggingRef.current = true;
        } else {
          lock = 'vertical';
          active = false;
          return;
        }
      }

      if (lock === 'horizontal') {
        e.preventDefault();
        const now = performance.now();
        if (now - lastTime >= 8) {
          prevX = lastX;
          prevTime = lastTime;
          lastX = t.clientX;
          lastTime = now;
        }
        const curPage = pageIdxRef.current;
        const total = pageCountRef.current;
        const step = pagedStepRef.current;
        const colEl = pagedColRef.current;
        if (!colEl || step <= 0) return;

        // Apply subtle rubber-band resistance only at chapter edges.
        let visualDx = dx;
        if ((curPage === 0 && dx > 0) || (curPage >= total - 1 && dx < 0)) {
          visualDx = dx * 0.34;
        }
        colEl.style.transition = 'none';
        colEl.style.transform = `translate3d(${-curPage * step + visualDx}px, 0, 0)`;
      }
    };

    const finishDrag = (cancelled: boolean, endClientX?: number) => {
      if (!active) return;
      active = false;
      const wasHorizontal = lock === 'horizontal';
      lock = 'none';
      isDraggingRef.current = false;

      if (!wasHorizontal) return;
      suppressClickUntilRef.current = Date.now() + 360;

      const curPage = pageIdxRef.current;
      const total = pageCountRef.current;
      const step = pagedStepRef.current;
      const clipW = pagedClipRef.current?.clientWidth || window.innerWidth;
      const finalX = endClientX ?? lastX;
      const dx = finalX - startX;
      const dt = Math.max(1, performance.now() - prevTime);
      const vx = (finalX - prevX) / dt; // px/ms

      if (cancelled) {
        applyColumnTransform(curPage, step, true);
        return;
      }

      const distThreshold = Math.min(clipW * 0.18, 64);
      const goNext = dx < -distThreshold || (dx < -16 && vx < -0.28);
      const goPrev = dx > distThreshold || (dx > 16 && vx > 0.28);

      if (goNext) {
        if (curPage + 1 < total) {
          commitPageChange(curPage + 1, true);
        } else if (chapterIdxRef.current + 1 < chaptersRef.current.length) {
          applyColumnTransform(curPage, step, true);
          goChapter(chapterIdxRef.current + 1);
        } else {
          applyColumnTransform(curPage, step, true);
          toast('已是最后一页');
        }
      } else if (goPrev) {
        if (curPage > 0) {
          commitPageChange(curPage - 1, true);
        } else if (chapterIdxRef.current > 0) {
          applyColumnTransform(curPage, step, true);
          goChapter(chapterIdxRef.current - 1, 0, null, true);
        } else {
          applyColumnTransform(curPage, step, true);
          toast('已是第一页');
        }
      } else {
        applyColumnTransform(curPage, step, true);
      }
    };

    const onTouchEnd = (e: TouchEvent) => {
      finishDrag(false, e.changedTouches[0]?.clientX);
    };
    const onTouchCancel = () => {
      finishDrag(true);
    };

    vp.addEventListener('touchstart', onTouchStart, { passive: true });
    vp.addEventListener('touchmove', onTouchMove, { passive: false });
    vp.addEventListener('touchend', onTouchEnd, { passive: true });
    vp.addEventListener('touchcancel', onTouchCancel, { passive: true });
    return () => {
      vp.removeEventListener('touchstart', onTouchStart);
      vp.removeEventListener('touchmove', onTouchMove);
      vp.removeEventListener('touchend', onTouchEnd);
      vp.removeEventListener('touchcancel', onTouchCancel);
    };
  }, [settings.readingMode, applyColumnTransform, commitPageChange, goChapter, toast]);

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.target instanceof HTMLInputElement || e.target instanceof HTMLTextAreaElement) return;
      if (e.key === 'Escape') {
        if (lightboxRef.current) setLightboxSrc(null);
        else if (activePanelRef.current !== 'none') setActivePanel('none');
        else if (showHUDRef.current) setShowHUD(false);
        return;
      }
      if (e.key === 'ArrowRight' || e.key === ' ' || e.key === 'j') {
        e.preventDefault();
        turnPage(1);
      } else if (e.key === 'ArrowLeft' || e.key === 'k') {
        e.preventDefault();
        turnPage(-1);
      } else if (e.key === ']') {
        goChapter(chapterIdxRef.current + 1);
      } else if (e.key === '[') {
        goChapter(chapterIdxRef.current - 1);
      } else if (e.key === 't' || e.key === 'T') {
        setActivePanel((p) => (p === 'toc' ? 'none' : 'toc'));
      }
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [turnPage, goChapter]);

  const handleScrollTrack = () => {
    if (!readyToSaveRef.current) return;
    const now = performance.now();
    if (now - scrollSaveThrottleRef.current < 160) return;
    scrollSaveThrottleRef.current = now;

    const vp = scrollRef.current;
    if (!vp) return;
    const visibleIdx = findScrollParagraphAt(vp);
    const maxScroll = Math.max(1, vp.scrollHeight - vp.clientHeight);
    const inChapterFrac = Math.min(1, Math.max(0, vp.scrollTop / maxScroll));
    const overallPct = roundPct(((chapterIdx + inChapterFrac) / Math.max(1, chapters.length)) * 100);
    persistProgress(
      {
        chapter_index: chapterIdx,
        paragraph_index: visibleIdx,
        char_offset: Math.round(inChapterFrac * 10000),
        percent: overallPct,
        chapter_title: chapterData?.title || chapters[chapterIdx]?.title || '',
      },
      false,
      500
    );
  };

  const handleContentClick = (e: React.MouseEvent) => {
    if (Date.now() < suppressClickUntilRef.current) return;
    const target = e.target as HTMLElement;
    if (target.tagName === 'IMG') {
      e.stopPropagation();
      setLightboxSrc((target as HTMLImageElement).src);
      return;
    }
    const anchor = target.closest('a[data-epub-href]') as HTMLAnchorElement | null;
    if (anchor) {
      e.preventDefault();
      e.stopPropagation();
      const raw = anchor.getAttribute('data-epub-href') || '';
      const [href, frag] = raw.split('#');
      const idx = chapters.findIndex((c) => c.href === href);
      if (idx >= 0) goChapter(idx, 0, frag || null);
      else if (frag) document.getElementById(frag)?.scrollIntoView({ behavior: 'smooth', block: 'start' });
      return;
    }
    if (target.closest('a[href^="http"]')) return;

    // If HUD is visible, tapping content area cleanly dismisses HUD instead of turning pages.
    if (showHUD) {
      setShowHUD(false);
      return;
    }

    const rect = (e.currentTarget as HTMLElement).getBoundingClientRect();
    const relX = (e.clientX - rect.left) / rect.width;
    if (settings.readingMode === 'paginated') {
      if (relX < 0.3) turnPage(-1);
      else if (relX > 0.7) turnPage(1);
      else setShowHUD(true);
    } else {
      setShowHUD(true);
    }
  };

  const addBookmarkHere = async () => {
    const para = progressRef.current.paragraph_index || 0;
    const excerpt =
      chapterData?.paragraphs?.[para]?.slice(0, 60) ||
      chapterData?.title ||
      `第 ${chapterIdx + 1} 章`;
    try {
      const bm = await api.addBookmark(book.id, {
        chapter_index: chapterIdx,
        paragraph_index: para,
        excerpt,
        note: bmNote.trim(),
      });
      setBookmarks((prev) => [bm, ...prev]);
      setBmNote('');
      toast('已夹入书签');
    } catch (e: any) {
      toast(e.message);
    }
  };

  const runBookSearch = async () => {
    if (!searchQ.trim()) return;
    try {
      const res = await api.searchInBook(book.id, searchQ.trim());
      setSearchHits(res.hits || []);
    } catch (e: any) {
      toast(e.message);
    }
  };

  const applyEncoding = async () => {
    try {
      const res = await api.overrideEncoding(book.id, encodingChoice);
      await clearCachedChaptersForBook(book.id);
      const chRes = await api.listChapters(book.id);
      setBook(chRes.book);
      setChapters(chRes.chapters);
      const targetIdx = Math.min(chapterIdx, Math.max(0, chRes.chapters.length - 1));
      const refreshed = await api.getChapter(book.id, targetIdx);
      loadedChapterKeyRef.current = `${book.id}:${targetIdx}:${chRes.book.chapter_count}`;
      pendingRestoreRef.current = { kind: 'pos', paragraph: 0, charOffset: 0, shouldPersist: true };
      setChapterIdx(targetIdx);
      setChapterData(refreshed);
      setRestoreVersion((v) => v + 1);
      toast(`已切换编码为 ${res.encoding}（${res.chapter_count} 章）`);
    } catch (e: any) {
      toast(e.message);
    }
  };

  const applyChapterRule = async () => {
    try {
      const res = await api.overrideChapterRule(book.id, customRule);
      await clearCachedChaptersForBook(book.id);
      const chRes = await api.listChapters(book.id);
      setBook(chRes.book);
      setChapters(chRes.chapters);
      loadedChapterKeyRef.current = '';
      pendingRestoreRef.current = { kind: 'pos', paragraph: 0, charOffset: 0, shouldPersist: true };
      setChapterIdx(0);
      toast(`已重切章节（共 ${res.chapter_count} 章）`);
    } catch (e: any) {
      toast(e.message);
    }
  };

  const toggleInShelf = async () => {
    try {
      const nextShelf = !book.in_shelf;
      const updated = await api.patchBook(book.id, { in_shelf: nextShelf });
      setBook(updated);
      try {
        const raw = JSON.stringify(updated);
        sessionStorage.setItem(`jingdu_book_snap_${updated.id}`, raw);
        localStorage.setItem(`jingdu_book_snap_${updated.id}`, raw);
      } catch {
        // ignore
      }
      toast(updated.in_shelf ? '已加入书架' : '已移出书架');
    } catch (e: any) {
      toast(e.message || '操作失败');
    }
  };

  const handleRefreshOnlineTOC = async () => {
    try {
      const res = await api.refreshTOC(book.id);
      const chRes = await api.listChapters(book.id);
      setBook(chRes.book);
      setChapters(chRes.chapters);
      toast(`目录已刷新：共 ${res.chapter_count} 章`);
    } catch (e: any) {
      toast(e.message);
    }
  };

  const openSwitchSource = async () => {
    setActivePanel('switch');
    setSwitchLoading(true);
    setSwitchCandidates([]);
    try {
      const res = await api.switchSourcesCandidates(book.id);
      setSwitchCandidates(res.candidates || []);
    } catch (e: any) {
      toast(e.message);
    } finally {
      setSwitchLoading(false);
    }
  };

  const applySwitch = async (cand: SearchResultItem) => {
    try {
      const res = await api.applySwitchSource(book.id, cand.source_id, cand.book_url);
      await clearCachedChaptersForBook(book.id);
      const chRes = await api.listChapters(book.id);
      setBook(chRes.book);
      setChapters(chRes.chapters);
      loadedChapterKeyRef.current = '';
      pendingRestoreRef.current = { kind: 'pos', paragraph: 0, charOffset: 0, shouldPersist: true };
      setChapterIdx(res.mapped_index);
      setActivePanel('none');
      toast(`已切换至「${cand.source_name}」，定位到第 ${res.mapped_index + 1} 章`);
    } catch (e: any) {
      toast(e.message);
    }
  };

  const cacheNext = async (count: number) => {
    setCachingMsg('缓存中…');
    const done = await prefetchChapters(book.id, chapterIdx, count, chapters.length, (d, t) => {
      setCachingMsg(`正在缓存 ${d}/${t}`);
    });
    const totalCached = await countCachedChapters(book.id);
    setCachedCount(totalCached);
    setCachingMsg(`已完成 ${done} 章（本机共 ${totalCached} 章）`);
  };

  const readerVars = {
    fontFamily: fontStyleFamily,
    ['--r-font-size' as any]: `${settings.fontSize}px`,
    ['--r-line-height' as any]: `${settings.lineHeight}`,
    ['--r-para-gap' as any]: `${settings.paragraphSpacing}em`,
    ['--r-margin-x' as any]: `${settings.marginX}px`,
    ['--r-max-width' as any]: `${settings.maxWidth}px`,
  };

  const epubCls = chapterData?.format === 'epub' ? `epub-content ${settings.epubOverrideStyle ? 'epub-override' : ''}` : '';
  const filteredTOC = (() => {
    const base = tocFilter.trim()
      ? chapters.filter((c) => c.title.toLowerCase().includes(tocFilter.trim().toLowerCase()))
      : chapters;
    return tocDesc ? [...base].reverse() : base;
  })();

  // Auto-scroll active chapter into view when TOC drawer opens or sort order flips.
  useEffect(() => {
    if (activePanel !== 'toc') return;
    const t = window.setTimeout(() => {
      const el = tocListRef.current?.querySelector('.toc-item.active') as HTMLElement | null;
      el?.scrollIntoView({ block: 'center' });
    }, 30);
    return () => window.clearTimeout(t);
  }, [activePanel, tocDesc, chapters.length]);

  return (
    <div className="reader-root" data-reader-theme={settings.theme} style={readerVars}>
      {settings.readingMode === 'scroll' ? (
        <div
          ref={scrollRef}
          className="reader-scroll-viewport"
          onScroll={handleScrollTrack}
          onClick={handleContentClick}
        >
          <article className={`reader-article ${epubCls}`}>
            <ChapterBody
              loading={loading}
              chapterData={chapterData}
              chapterIdx={chapterIdx}
              totalChapters={chapters.length || book.chapter_count}
            />
          </article>
          {!loading && (
            <div className="reader-nav-footer" onClick={(e) => e.stopPropagation()}>
              <button disabled={chapterIdx <= 0} onClick={() => goChapter(chapterIdx - 1)}>上一章</button>
              <button disabled={chapterIdx + 1 >= chapters.length} onClick={() => goChapter(chapterIdx + 1)}>下一章</button>
            </div>
          )}
        </div>
      ) : (
        <div
          ref={pagedViewportRef}
          className="reader-paged-viewport"
          onClick={handleContentClick}
        >
          <div ref={pagedClipRef} className="reader-paged-clip">
            <div
              ref={pagedColRef}
              className={`reader-paged-columns ${epubCls}`}
              style={{ transform: `translate3d(${-pageIdx * pagedStep}px, 0, 0)` }}
            >
              <ChapterBody
                loading={loading}
                chapterData={chapterData}
                chapterIdx={chapterIdx}
                totalChapters={chapters.length || book.chapter_count}
              />
            </div>
          </div>
        </div>
      )}

      {/* Whisper-quiet persistent bottom status bar */}
      {!showHUD && (
        <div className="reader-status-bar">
          <span>{chapterData?.title || chapters[chapterIdx]?.title || book.title}</span>
          <span>
            {settings.readingMode === 'paginated' ? `${pageIdx + 1}/${pageCount} · ` : ''}
            {displayPercent.toFixed(1)}%
          </span>
        </div>
      )}

      {/* Top HUD */}
      {showHUD && (
        <div className="reader-hud-top">
          <button
            className="hud-icon-btn"
            onClick={() => {
              flushProgressKeepalive(true);
              onClose();
            }}
            title="返回"
          >
            <ArrowLeft size={19} strokeWidth={1.7} />
          </button>
          <div className="reader-hud-title">
            <strong>{book.title}</strong>
            <span>{chapterData?.title || chapters[chapterIdx]?.title || ''}</span>
          </div>
          <button
            className="hud-icon-btn"
            onClick={toggleInShelf}
            title={book.in_shelf ? '移出书架' : '加入书架'}
          >
            <Star
              size={17}
              strokeWidth={1.7}
              fill={book.in_shelf ? 'var(--r-accent)' : 'none'}
              color={book.in_shelf ? 'var(--r-accent)' : 'currentColor'}
            />
          </button>
          <button className="hud-icon-btn" onClick={() => setActivePanel('search')} title="书内搜索">
            <Search size={17} strokeWidth={1.7} />
          </button>
          <button className="hud-icon-btn" onClick={addBookmarkHere} title="添加书签">
            <BookmarkIcon size={17} strokeWidth={1.7} />
          </button>
          <button className="hud-icon-btn" onClick={() => setActivePanel('more')} title="更多">
            <MoreVertical size={17} strokeWidth={1.7} />
          </button>
        </div>
      )}

      {/* Bottom HUD */}
      {showHUD && (
        <div className="reader-hud-bottom">
          <div className="hud-chapter-row">
            <button className="hud-icon-btn" disabled={chapterIdx <= 0} onClick={() => goChapter(chapterIdx - 1)}>
              <ChevronLeft size={19} strokeWidth={1.7} />
            </button>
            <input
              type="range"
              min={0}
              max={Math.max(0, chapters.length - 1)}
              value={chapterIdx}
              onChange={(e) => goChapter(Number(e.target.value))}
            />
            <button className="hud-icon-btn" disabled={chapterIdx + 1 >= chapters.length} onClick={() => goChapter(chapterIdx + 1)}>
              <ChevronRight size={19} strokeWidth={1.7} />
            </button>
          </div>
          <div className="hud-actions-row">
            <button onClick={() => setActivePanel('toc')}><List size={18} strokeWidth={1.6} />目录</button>
            <button onClick={() => setActivePanel('bookmarks')}><BookmarkIcon size={18} strokeWidth={1.6} />书签</button>
            <button onClick={() => setActivePanel('settings')}><Settings size={18} strokeWidth={1.6} />排版</button>
            {book.kind === 'online' && (
              <button onClick={openSwitchSource}><ArrowLeftRight size={18} strokeWidth={1.6} />换源</button>
            )}
          </div>
        </div>
      )}

      {/* TOC Drawer */}
      {activePanel === 'toc' && (
        <div className="overlay-backdrop" onClick={() => setActivePanel('none')}>
          <div className="drawer-left" onClick={(e) => e.stopPropagation()}>
            <div className="drawer-head">
              <span>目录（{chapters.length}）</span>
              <div style={{ display: 'flex', alignItems: 'center', gap: 6 }}>
                <button
                  className="btn btn-sm"
                  style={{ color: 'inherit', borderColor: 'var(--r-border)', padding: '3px 8px', fontSize: 11.5 }}
                  onClick={() => setTocDesc((v) => !v)}
                >
                  {tocDesc ? '正序' : '倒序'}
                </button>
                <button className="hud-icon-btn" onClick={() => setActivePanel('none')}><X size={17} strokeWidth={1.7} /></button>
              </div>
            </div>
            <div className="toc-filter">
              <input
                value={tocFilter}
                onChange={(e) => setTocFilter(e.target.value)}
                placeholder="筛选章节标题…"
              />
            </div>
            <div className="toc-list" ref={tocListRef}>
              {filteredTOC.map((ch) => (
                <button
                  key={ch.idx}
                  className={`toc-item ${ch.idx === chapterIdx ? 'active' : ''}`}
                  style={{ paddingLeft: (ch.idx === chapterIdx ? 14 : 16) + Math.min(3, ch.depth) * 14 }}
                  onClick={() => goChapter(ch.idx)}
                >
                  <span style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>{ch.title}</span>
                  {ch.cached_at > 0 && <span className="mono" style={{ fontSize: 10, opacity: 0.55 }}>缓存</span>}
                </button>
              ))}
            </div>
          </div>
        </div>
      )}

      {/* Bookmarks Drawer */}
      {activePanel === 'bookmarks' && (
        <div className="overlay-backdrop" onClick={() => setActivePanel('none')}>
          <div className="drawer-bottom" onClick={(e) => e.stopPropagation()}>
            <div className="drawer-head" style={{ padding: '0 0 12px', marginBottom: 14 }}>
              <span>书签与批注（{bookmarks.length}）</span>
              <button className="hud-icon-btn" onClick={() => setActivePanel('none')}><X size={17} strokeWidth={1.7} /></button>
            </div>
            <div style={{ display: 'flex', gap: 8, marginBottom: 16 }}>
              <input className="input" placeholder="记一句此刻的批注（可选）" value={bmNote} onChange={(e) => setBmNote(e.target.value)} />
              <button className="btn btn-accent" onClick={addBookmarkHere}>夹入书签</button>
            </div>
            {bookmarks.length === 0 ? (
              <div style={{ padding: 24, textAlign: 'center', opacity: 0.6 }}>暂无书签</div>
            ) : (
              bookmarks.map((bm) => (
                <div key={bm.id} className="toc-item" style={{ flexDirection: 'column', alignItems: 'stretch', gap: 4 }}>
                  <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: 8 }}>
                    <span style={{ fontWeight: 600, cursor: 'pointer' }} onClick={() => goChapter(bm.chapter_index, bm.paragraph_index)}>
                      第 {bm.chapter_index + 1} 章 · {bm.excerpt}
                    </span>
                    <button
                      className="btn btn-sm btn-danger"
                      onClick={() => api.deleteBookmark(book.id, bm.id).then(() => setBookmarks((p) => p.filter((x) => x.id !== bm.id)))}
                    >
                      移除
                    </button>
                  </div>
                  {bm.note && <div style={{ fontSize: 12.5, opacity: 0.78 }}>{bm.note}</div>}
                </div>
              ))
            )}
          </div>
        </div>
      )}

      {/* Typography & Paper Settings */}
      {activePanel === 'settings' && (
        <div className="overlay-backdrop" onClick={() => setActivePanel('none')}>
          <div className="drawer-bottom" onClick={(e) => e.stopPropagation()}>
            <div className="drawer-head" style={{ padding: '0 0 12px', marginBottom: 10 }}>
              <span>纸墨与排版</span>
              <button className="hud-icon-btn" onClick={() => setActivePanel('none')}><X size={17} strokeWidth={1.7} /></button>
            </div>

            <div className="setting-row">
              <span className="setting-label">纸色</span>
              <div className="paper-swatches">
                {PAPERS.map((p) => (
                  <button
                    key={p.key}
                    className={`paper-swatch ${settings.theme === p.key ? 'active' : ''}`}
                    style={{ background: p.bg, color: p.fg }}
                    onClick={() => handleReaderSettingChange({ ...settings, theme: p.key })}
                  >
                    字<span>{p.label}</span>
                  </button>
                ))}
              </div>
            </div>

            <div className="setting-row">
              <span className="setting-label">翻页</span>
              <div style={{ display: 'flex', gap: 8 }}>
                <button
                  className={`btn btn-sm ${settings.readingMode === 'scroll' ? 'btn-accent' : ''}`}
                  style={{ color: settings.readingMode === 'scroll' ? '#FCFBF8' : 'inherit', borderColor: settings.readingMode === 'scroll' ? 'var(--r-accent)' : 'var(--r-border)' }}
                  onClick={() => handleReaderSettingChange({ ...settings, readingMode: 'scroll' })}
                >
                  上下滚动
                </button>
                <button
                  className={`btn btn-sm ${settings.readingMode === 'paginated' ? 'btn-accent' : ''}`}
                  style={{ color: settings.readingMode === 'paginated' ? '#FCFBF8' : 'inherit', borderColor: settings.readingMode === 'paginated' ? 'var(--r-accent)' : 'var(--r-border)' }}
                  onClick={() => handleReaderSettingChange({ ...settings, readingMode: 'paginated' })}
                >
                  左右翻页
                </button>
              </div>
            </div>

            <div className="setting-row">
              <span className="setting-label">字体</span>
              <select
                className="select"
                style={{ width: 210, background: 'transparent', color: 'inherit', borderColor: 'var(--r-border)' }}
                value={settings.fontFamily}
                onChange={(e) => handleReaderSettingChange({ ...settings, fontFamily: e.target.value })}
              >
                <option value="system">系统无衬线</option>
                <option value="serif">衬线宋体</option>
                <option value="kai">优雅楷体</option>
                {fonts.map((f) => (
                  <option key={f.id} value={f.family}>{f.name}（自定义）</option>
                ))}
              </select>
            </div>

            <div className="setting-row">
              <span className="setting-label">字号 {settings.fontSize}</span>
              <div className="stepper-group">
                <button className="stepper-btn" onClick={() => handleReaderSettingChange({ ...settings, fontSize: Math.max(14, settings.fontSize - 1) })}>A-</button>
                <button className="stepper-btn" onClick={() => handleReaderSettingChange({ ...settings, fontSize: Math.min(30, settings.fontSize + 1) })}>A+</button>
              </div>
            </div>

            <div className="setting-row">
              <span className="setting-label">行距 {settings.lineHeight.toFixed(2)}</span>
              <input
                type="range"
                min={1.35}
                max={2.4}
                step={0.05}
                value={settings.lineHeight}
                onChange={(e) => handleReaderSettingChange({ ...settings, lineHeight: Number(e.target.value) })}
                style={{ flex: 1, maxWidth: 220, accentColor: 'var(--r-accent)' }}
              />
            </div>

            <div className="setting-row">
              <span className="setting-label">段距 {settings.paragraphSpacing.toFixed(1)}</span>
              <input
                type="range"
                min={0.4}
                max={2.0}
                step={0.1}
                value={settings.paragraphSpacing}
                onChange={(e) => handleReaderSettingChange({ ...settings, paragraphSpacing: Number(e.target.value) })}
                style={{ flex: 1, maxWidth: 220, accentColor: 'var(--r-accent)' }}
              />
            </div>

            <div className="setting-row">
              <span className="setting-label">留白 {settings.marginX}</span>
              <input
                type="range"
                min={14}
                max={68}
                step={2}
                value={settings.marginX}
                onChange={(e) => handleReaderSettingChange({ ...settings, marginX: Number(e.target.value) })}
                style={{ flex: 1, maxWidth: 220, accentColor: 'var(--r-accent)' }}
              />
            </div>

            {book.format === 'epub' && (
              <div className="setting-row">
                <span className="setting-label">原书版式</span>
                <label style={{ display: 'inline-flex', alignItems: 'center', gap: 6, fontSize: 13 }}>
                  <input
                    type="checkbox"
                    checked={settings.epubOverrideStyle}
                    onChange={(e) => handleReaderSettingChange({ ...settings, epubOverrideStyle: e.target.checked })}
                  />
                  统一使用当前字体和纸色
                </label>
              </div>
            )}
          </div>
        </div>
      )}

      {/* In-book Search Drawer */}
      {activePanel === 'search' && (
        <div className="overlay-backdrop" onClick={() => setActivePanel('none')}>
          <div className="drawer-bottom" onClick={(e) => e.stopPropagation()}>
            <div className="drawer-head" style={{ padding: '0 0 12px', marginBottom: 14 }}>
              <span>书内检索</span>
              <button className="hud-icon-btn" onClick={() => setActivePanel('none')}><X size={17} strokeWidth={1.7} /></button>
            </div>
            <div style={{ display: 'flex', gap: 8, marginBottom: 12 }}>
              <input
                className="input"
                placeholder="输入关键词…"
                value={searchQ}
                onChange={(e) => setSearchQ(e.target.value)}
                onKeyDown={(e) => e.key === 'Enter' && runBookSearch()}
              />
              <button className="btn btn-primary" onClick={runBookSearch}>检索</button>
            </div>
            <div>
              {searchHits.map((h, i) => (
                <button key={i} className="toc-item" style={{ flexDirection: 'column', alignItems: 'flex-start' }} onClick={() => goChapter(h.chapter_index, h.paragraph_index)}>
                  <strong style={{ fontSize: 13.5, fontFamily: 'var(--font-display)' }}>{h.chapter_title}</strong>
                  <span style={{ fontSize: 12, opacity: 0.78 }}>{h.snippet}</span>
                </button>
              ))}
            </div>
          </div>
        </div>
      )}

      {/* More Tools Drawer */}
      {activePanel === 'more' && (
        <div className="overlay-backdrop" onClick={() => setActivePanel('none')}>
          <div className="drawer-bottom" onClick={(e) => e.stopPropagation()}>
            <div className="drawer-head" style={{ padding: '0 0 12px', marginBottom: 12 }}>
              <span>更多工具</span>
              <button className="hud-icon-btn" onClick={() => setActivePanel('none')}><X size={17} strokeWidth={1.7} /></button>
            </div>

            <div className="setting-row" style={{ justifyContent: 'space-between' }}>
              <span className="setting-label">书架</span>
              <button
                className="btn btn-sm"
                style={{ color: book.in_shelf ? 'var(--r-accent)' : 'inherit', borderColor: book.in_shelf ? 'var(--r-accent)' : 'var(--r-border)' }}
                onClick={toggleInShelf}
              >
                <Star size={13} fill={book.in_shelf ? 'var(--r-accent)' : 'none'} />
                {book.in_shelf ? '已在书架（点击移出）' : '加入书架'}
              </button>
            </div>

            {book.format === 'txt' && (
              <>
                <div className="setting-row">
                  <span className="setting-label">文本编码</span>
                  <div style={{ display: 'flex', gap: 8 }}>
                    <select className="select" style={{ background: 'transparent', color: 'inherit', borderColor: 'var(--r-border)' }} value={encodingChoice} onChange={(e) => setEncodingChoice(e.target.value)}>
                      <option value="UTF-8">UTF-8</option>
                      <option value="GB18030">GB18030 / GBK</option>
                      <option value="Big5">Big5</option>
                      <option value="UTF-16LE">UTF-16LE</option>
                      <option value="UTF-16BE">UTF-16BE</option>
                    </select>
                    <button className="btn btn-sm" style={{ color: 'inherit', borderColor: 'var(--r-border)' }} onClick={applyEncoding}>重解析</button>
                  </div>
                </div>
                <div className="setting-row" style={{ flexDirection: 'column', alignItems: 'stretch', gap: 8 }}>
                  <span className="setting-label">自定义章节规则（留空使用默认）</span>
                  <div style={{ display: 'flex', gap: 8 }}>
                    <input className="input" style={{ background: 'transparent', color: 'inherit', borderColor: 'var(--r-border)' }} value={customRule} placeholder="^第[0-9]+章.*" onChange={(e) => setCustomRule(e.target.value)} />
                    <button className="btn btn-sm" style={{ color: 'inherit', borderColor: 'var(--r-border)' }} onClick={applyChapterRule}>重切分</button>
                  </div>
                </div>
              </>
            )}

            {book.kind === 'online' && (
              <div className="setting-row" style={{ justifyContent: 'flex-start', gap: 8, flexWrap: 'wrap' }}>
                <button className="btn btn-sm" style={{ color: 'inherit', borderColor: 'var(--r-border)' }} onClick={handleRefreshOnlineTOC}><RefreshCw size={13} /> 刷新目录</button>
                <button className="btn btn-sm" style={{ color: 'inherit', borderColor: 'var(--r-border)' }} onClick={openSwitchSource}><ArrowLeftRight size={13} /> 换源</button>
              </div>
            )}

            <div className="setting-row" style={{ flexDirection: 'column', alignItems: 'stretch', gap: 8 }}>
              <span className="setting-label">离线阅读（已缓存 {cachedCount} 章）</span>
              <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap' }}>
                <button className="btn btn-sm" style={{ color: 'inherit', borderColor: 'var(--r-border)' }} onClick={() => cacheNext(20)}><Download size={13} /> 后续 20 章</button>
                <button className="btn btn-sm" style={{ color: 'inherit', borderColor: 'var(--r-border)' }} onClick={() => cacheNext(50)}><Download size={13} /> 后续 50 章</button>
                <button className="btn btn-sm" style={{ color: 'inherit', borderColor: 'var(--r-border)' }} onClick={() => cacheNext(chapters.length)}><Download size={13} /> 全部章节</button>
              </div>
              {cachingMsg && <div className="mono" style={{ fontSize: 11.5, opacity: 0.78 }}>{cachingMsg}</div>}
            </div>
          </div>
        </div>
      )}

      {/* Switch Source Modal */}
      {activePanel === 'switch' && (
        <div className="overlay-backdrop" onClick={() => setActivePanel('none')}>
          <div className="modal-center modal-reader" onClick={(e) => e.stopPropagation()}>
            <div className="drawer-head" style={{ padding: '0 0 12px', marginBottom: 12 }}>
              <span>为《{book.title}》换源</span>
              <button className="hud-icon-btn" onClick={() => setActivePanel('none')}><X size={17} strokeWidth={1.7} /></button>
            </div>
            {switchLoading ? (
              <div style={{ padding: 20, textAlign: 'center', color: 'var(--r-muted)' }}>正在查找其他书源…</div>
            ) : switchCandidates.length === 0 ? (
              <div style={{ padding: 20, textAlign: 'center', color: 'var(--r-muted)' }}>暂无其他书源命中同名书籍</div>
            ) : (
              <div className="ed-list">
                {switchCandidates.map((c, i) => (
                  <div key={i} className="ed-row ed-row-plain">
                    <div style={{ minWidth: 0 }}>
                      <div className="ed-row-title">{c.title}</div>
                      <div className="ed-row-meta">{c.source_name} · {c.latest_chapter || c.author}</div>
                    </div>
                    <button className="btn btn-primary btn-sm" onClick={() => applySwitch(c)}>切换</button>
                  </div>
                ))}
              </div>
            )}
          </div>
        </div>
      )}

      {lightboxSrc && (
        <div className="lightbox" onClick={() => setLightboxSrc(null)}>
          <img src={lightboxSrc} alt="插图预览" />
        </div>
      )}
    </div>
  );
}

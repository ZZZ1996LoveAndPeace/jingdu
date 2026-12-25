import { api } from './api';
import type { ChapterPayload, ReadingProgress } from './types';

const DB_NAME = 'reader-offline-v1';
const DB_VERSION = 1;
const STORE_CHAPTERS = 'chapters';
const STORE_PROGRESS_QUEUE = 'progress_queue';
const LOCAL_PROGRESS_PREFIX = 'jingdu_progress_v1_';

function openDB(): Promise<IDBDatabase> {
  return new Promise((resolve, reject) => {
    const req = indexedDB.open(DB_NAME, DB_VERSION);
    req.onupgradeneeded = () => {
      const db = req.result;
      if (!db.objectStoreNames.contains(STORE_CHAPTERS)) {
        const s = db.createObjectStore(STORE_CHAPTERS, { keyPath: 'key' });
        s.createIndex('book_id', 'book_id', { unique: false });
      }
      if (!db.objectStoreNames.contains(STORE_PROGRESS_QUEUE)) {
        db.createObjectStore(STORE_PROGRESS_QUEUE, { keyPath: 'book_id' });
      }
    };
    req.onsuccess = () => resolve(req.result);
    req.onerror = () => reject(req.error);
  });
}

function chapterKey(bookId: number, idx: number): string {
  return `${bookId}:${idx}`;
}

export function loadLocalProgress(bookId: number): ReadingProgress | null {
  try {
    const raw = window.localStorage.getItem(`${LOCAL_PROGRESS_PREFIX}${bookId}`);
    if (!raw) return null;
    const parsed = JSON.parse(raw) as ReadingProgress;
    if (!parsed || typeof parsed.chapter_index !== 'number') return null;
    return parsed;
  } catch {
    return null;
  }
}

export function saveLocalProgress(progress: ReadingProgress): void {
  try {
    window.localStorage.setItem(`${LOCAL_PROGRESS_PREFIX}${progress.book_id}`, JSON.stringify(progress));
  } catch {
    // ignore storage quota/privacy mode errors
  }
}

export async function getCachedChapter(
  bookId: number,
  idx: number,
  expectedChapterCount?: number
): Promise<ChapterPayload | null> {
  try {
    const db = await openDB();
    return await new Promise((resolve) => {
      const tx = db.transaction(STORE_CHAPTERS, 'readonly');
      const r = tx.objectStore(STORE_CHAPTERS).get(chapterKey(bookId, idx));
      r.onsuccess = () => {
        const payload = (r.result?.payload ?? null) as ChapterPayload | null;
        if (!payload) {
          resolve(null);
          return;
        }
        if (expectedChapterCount && expectedChapterCount > 0 && payload.chapter_count !== expectedChapterCount) {
          resolve(null);
          return;
        }
        resolve(payload);
      };
      r.onerror = () => resolve(null);
    });
  } catch {
    return null;
  }
}

export async function putCachedChapter(payload: ChapterPayload): Promise<void> {
  try {
    const db = await openDB();
    await new Promise<void>((resolve) => {
      const tx = db.transaction(STORE_CHAPTERS, 'readwrite');
      tx.objectStore(STORE_CHAPTERS).put({
        key: chapterKey(payload.book_id, payload.chapter_index),
        book_id: payload.book_id,
        saved_at: Date.now(),
        payload,
      });
      tx.oncomplete = () => resolve();
      tx.onerror = () => resolve();
    });
  } catch {
    // ignore storage quota errors gracefully
  }
}

export async function clearCachedChaptersForBook(bookId: number): Promise<void> {
  try {
    const db = await openDB();
    await new Promise<void>((resolve) => {
      const tx = db.transaction(STORE_CHAPTERS, 'readwrite');
      const store = tx.objectStore(STORE_CHAPTERS);
      const idx = store.index('book_id');
      const req = idx.openKeyCursor(IDBKeyRange.only(bookId));
      req.onsuccess = () => {
        const cursor = req.result;
        if (cursor) {
          store.delete(cursor.primaryKey);
          cursor.continue();
        }
      };
      tx.oncomplete = () => resolve();
      tx.onerror = () => resolve();
    });
  } catch {
    // ignore
  }
}

export async function countCachedChapters(bookId: number): Promise<number> {
  try {
    const db = await openDB();
    return await new Promise((resolve) => {
      const tx = db.transaction(STORE_CHAPTERS, 'readonly');
      const idx = tx.objectStore(STORE_CHAPTERS).index('book_id');
      const r = idx.count(IDBKeyRange.only(bookId));
      r.onsuccess = () => resolve(r.result || 0);
      r.onerror = () => resolve(0);
    });
  } catch {
    return 0;
  }
}

export async function queueOfflineProgress(progress: ReadingProgress): Promise<void> {
  try {
    const db = await openDB();
    await new Promise<void>((resolve) => {
      const tx = db.transaction(STORE_PROGRESS_QUEUE, 'readwrite');
      tx.objectStore(STORE_PROGRESS_QUEUE).put(progress);
      tx.oncomplete = () => resolve();
      tx.onerror = () => resolve();
    });
  } catch {
    // ignore
  }
}

export async function flushOfflineProgressQueue(): Promise<void> {
  if (!navigator.onLine) return;
  try {
    const db = await openDB();
    const items = await new Promise<ReadingProgress[]>((resolve) => {
      const tx = db.transaction(STORE_PROGRESS_QUEUE, 'readonly');
      const r = tx.objectStore(STORE_PROGRESS_QUEUE).getAll();
      r.onsuccess = () => resolve((r.result || []) as ReadingProgress[]);
      r.onerror = () => resolve([]);
    });
    for (const item of items) {
      try {
        await api.putProgress(item.book_id, item);
        await new Promise<void>((resolve) => {
          const tx = db.transaction(STORE_PROGRESS_QUEUE, 'readwrite');
          tx.objectStore(STORE_PROGRESS_QUEUE).delete(item.book_id);
          tx.oncomplete = () => resolve();
          tx.onerror = () => resolve();
        });
      } catch {
        // Keep in queue for next online retry.
      }
    }
  } catch {
    // ignore
  }
}

export async function prefetchChapters(
  bookId: number,
  fromIdx: number,
  count: number,
  chapterCount: number,
  onProgress?: (done: number, total: number) => void
): Promise<number> {
  const start = Math.max(0, fromIdx);
  const end = Math.min(chapterCount, start + count);
  const total = Math.max(0, end - start);
  let done = 0;
  for (let i = start; i < end; i++) {
    const existing = await getCachedChapter(bookId, i, chapterCount);
    if (!existing) {
      try {
        const ch = await api.getChapter(bookId, i);
        await putCachedChapter(ch);
      } catch {
        // stop quietly on offline error
        break;
      }
    }
    done++;
    onProgress?.(done, total);
  }
  return done;
}

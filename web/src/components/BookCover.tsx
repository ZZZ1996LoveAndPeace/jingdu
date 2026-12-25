import { useState } from 'react';
import { apiUrl } from '../lib/api';
import type { Book } from '../lib/types';

// Restrained cloth/paperback palettes matching 宣纸与松烟 aesthetic.
const CLOTH_PALETTES = [
  '#2F3E3B', // 黛青
  '#4A3B31', // 檀褐
  '#323C4A', // 藏蓝
  '#543436', // 绛紫
  '#3D4536', // 墨绿
  '#463E4D', // 烟灰紫
];

function pickCloth(title: string): string {
  let h = 0;
  for (let i = 0; i < title.length; i++) {
    h = (h * 31 + title.charCodeAt(i)) >>> 0;
  }
  return CLOTH_PALETTES[h % CLOTH_PALETTES.length];
}

export function BookCover({ book }: { book: Book }) {
  const [imgErr, setImgErr] = useState(false);
  const hasCover = Boolean(book.cover_path || book.cover_url);

  return (
    <div className={`cover-frame${book.missing ? ' is-missing' : ''}`}>
      {hasCover && !imgErr ? (
        <img
          src={apiUrl(`/api/books/${book.id}/cover`)}
          alt={book.title}
          loading="lazy"
          onError={() => setImgErr(true)}
        />
      ) : (
        <div className="cover-generated" style={{ background: pickCloth(book.title) }}>
          <div className="cover-inner-frame">
            <div>
              <div className="cover-gen-title">{book.title}</div>
              <div className="cover-gen-rule" />
            </div>
            <div className="cover-gen-author">
              {book.author || (book.kind === 'online' ? book.source_name || '在线书源' : book.format.toUpperCase())}
            </div>
          </div>
        </div>
      )}
    </div>
  );
}

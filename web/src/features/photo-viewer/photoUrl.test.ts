import { describe, expect, it } from 'vitest';
import type { CatalogPhoto } from '../../shared/api/gen/models';
import { photoUrl } from './photoUrl';

const photoWith = (sizes: unknown[], status: CatalogPhoto['sizes_status']): CatalogPhoto =>
  ({ id: 1, sizes, sizes_status: status }) as unknown as CatalogPhoto;

describe('photoUrl', () => {
  it('returns null without a photo or without any link', () => {
    expect(photoUrl(null)).toBeNull();
    expect(photoUrl(photoWith([{ label: 'Square', source: 'url_sq' }], 'provisional'))).toBeNull();
  });

  it('takes the largest listing size when sizes carry no dimensions', () => {
    const photo = photoWith(
      [
        { label: 'Square', url: 'https://img.test/s.jpg' },
        { label: 'Large 1024', url: 'https://img.test/b.jpg' },
        { label: 'Medium 500', url: 'https://img.test/m.jpg' },
      ],
      'provisional',
    );
    expect(photoUrl(photo)).toBe('https://img.test/b.jpg');
  });

  it('takes the largest area when dimensions are known and uses source for confirmed sizes', () => {
    const photo = photoWith(
      [
        { label: 'a', source: 'https://img.test/small', width: 100, height: 100 },
        { label: 'b', source: 'https://img.test/big', width: 2000, height: 1500 },
        { label: 'c', source: 'https://img.test/video', width: 4000, height: 3000, media: 'video' },
      ],
      'confirmed',
    );
    expect(photoUrl(photo)).toBe('https://img.test/big');
  });

  it('places a label that is not in the list after the known ones', () => {
    const photo = photoWith(
      [
        { label: 'Odd', url: 'https://img.test/odd.jpg' },
        { label: 'Thumbnail', url: 'https://img.test/t.jpg' },
      ],
      'provisional',
    );
    expect(photoUrl(photo)).toBe('https://img.test/t.jpg');
  });
});

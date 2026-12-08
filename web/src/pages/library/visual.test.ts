import { describe, expect, it } from 'vitest';
import type { CatalogPhoto } from '../../shared/api/gen/models';
import { visualFor } from './visual';

const photoWith = (sizes: unknown[], status: CatalogPhoto['sizes_status']): CatalogPhoto =>
  ({ id: 7, sizes, sizes_status: status }) as unknown as CatalogPhoto;

describe('visualFor', () => {
  it('shows an image for provisional sizes that carry only a label, a source and a url', () => {
    const photo = photoWith(
      [
        { label: 'Square', source: 'url_sq', url: 'https://img.test/s.jpg' },
        { label: 'Medium 500', source: 'url_m', url: 'https://img.test/m.jpg' },
        { label: 'Large 1024', source: 'url_l', url: 'https://img.test/l.jpg' },
      ],
      'provisional',
    );
    const visual = visualFor(photo);
    expect(visual.url).toBe('https://img.test/m.jpg');
    expect(visual.ratio).toBeCloseTo(4 / 3);
  });

  it('falls back to the first link when no preferred label is present', () => {
    const photo = photoWith(
      [{ label: 'Square', source: 'url_sq', url: 'https://img.test/s.jpg' }],
      'provisional',
    );
    expect(visualFor(photo).url).toBe('https://img.test/s.jpg');
  });

  it('keeps choosing the smallest size of at least 320 pixels when dimensions are known', () => {
    const photo = photoWith(
      [
        { label: 'Small', width: 240, height: 160, source: 'https://img.test/240' },
        { label: 'Medium', width: 500, height: 333, source: 'https://img.test/500' },
        { label: 'Large', width: 1024, height: 683, source: 'https://img.test/1024' },
      ],
      'confirmed',
    );
    const visual = visualFor(photo);
    expect(visual.url).toBe('https://img.test/500');
    expect(visual.ratio).toBeCloseTo(500 / 333);
  });

  it('prefers sizes with dimensions over sizes without them', () => {
    const photo = photoWith(
      [
        { label: 'Medium 500', source: 'url_m', url: 'https://img.test/nodims.jpg' },
        {
          label: 'Large 1024',
          source: 'url_l',
          url: 'https://img.test/dims.jpg',
          width: 1024,
          height: 768,
        },
      ],
      'provisional',
    );
    expect(visualFor(photo).url).toBe('https://img.test/dims.jpg');
  });

  it('has no url when no size has a link', () => {
    const photo = photoWith(
      [
        { label: 'Medium', source: 'url_m' },
        { label: 'x', url: '' },
      ],
      'provisional',
    );
    const visual = visualFor(photo);
    expect(visual.url).toBeUndefined();
    expect(visual.ratio).toBeCloseTo(4 / 3);
  });
});

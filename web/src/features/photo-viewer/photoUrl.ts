import type { CatalogPhoto } from '../../shared/api/gen/models';

// Largest first. Used when sizes carry no dimensions, as listings do.
const LARGEST_FIRST = [
  'Original',
  'Large 1024',
  'Medium 800',
  'Medium 640',
  'Medium 500',
  'Medium 320',
  'Small 240',
  'Small 150',
  'Thumbnail',
  'Square',
];

type Candidate = { url: string; label: string; area: number };

function rank(label: string): number {
  const index = LARGEST_FIRST.indexOf(label);
  return index === -1 ? LARGEST_FIRST.length : index;
}

function largestFirst(left: Candidate, right: Candidate): number {
  if (left.area > 0 && right.area > 0) return right.area - left.area;
  return rank(left.label) - rank(right.label);
}

/** The largest image link a photo carries, or null when it has none. */
export function photoUrl(photo: CatalogPhoto | null): string | null {
  if (!photo) return null;
  const confirmed = photo.sizes_status === 'confirmed';
  const candidates: Candidate[] = photo.sizes.flatMap((size) => {
    const url = confirmed ? size.source : size.url;
    const isPhoto = size.media === undefined || size.media === 'photo';
    return typeof url === 'string' && url.trim() !== '' && isPhoto
      ? [{ url, label: size.label, area: (size.width ?? 0) * (size.height ?? 0) }]
      : [];
  });
  return [...candidates].sort(largestFirst)[0]?.url ?? null;
}

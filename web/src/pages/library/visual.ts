import type { CatalogPhoto } from '../../shared/api/gen/models';

export type PhotoVisual = { id: number; photo: CatalogPhoto; url?: string; ratio: number };

const DEFAULT_RATIO = 4 / 3;
const MIN_WIDTH = 320;
// Provisional sizes from a listing may arrive without dimensions. Prefer a medium size for those.
const PREFERRED_LABELS = [
  'Medium 500',
  'Medium 640',
  'Medium 320',
  'Small 240',
  'Medium 800',
  'Large 1024',
];

type Candidate = { url: string; width: number; height: number };

/** Confirmed sizes carry their image link in `source`; provisional ones in `url`. */
function linksOf(
  photo: CatalogPhoto,
): Array<{ label: string; url: string; width: number; height: number }> {
  const confirmed = photo.sizes_status === 'confirmed';
  return photo.sizes.flatMap((size) => {
    const link = confirmed ? size.source : size.url;
    return link !== undefined && link !== ''
      ? [{ label: size.label, url: link, width: size.width ?? 0, height: size.height ?? 0 }]
      : [];
  });
}

function pickWithDimensions(candidates: Candidate[]): Candidate | undefined {
  const bySize = [...candidates].sort(
    (left, right) => left.width * left.height - right.width * right.height,
  );
  return bySize.find((candidate) => candidate.width >= MIN_WIDTH) ?? bySize[0];
}

/** Picks the image of a photo for the library grid and the ratio the layout reserves for it. */
export function visualFor(photo: CatalogPhoto): PhotoVisual {
  const links = linksOf(photo);
  const sized = links.filter((link) => link.width > 0 && link.height > 0);
  const size = pickWithDimensions(sized);
  if (size !== undefined) {
    return { id: photo.id, photo, url: size.url, ratio: size.width / size.height };
  }
  const preferred = PREFERRED_LABELS.map((label) =>
    links.find((link) => link.label === label),
  ).find((link) => link !== undefined);
  const fallback = preferred ?? links[0];
  return {
    id: photo.id,
    photo,
    ...(fallback === undefined ? {} : { url: fallback.url }),
    ratio: DEFAULT_RATIO,
  };
}

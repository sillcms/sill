import type { FocalPoint, Media, MediaUsage, MediaUse } from './media';

// "2.4 MB" from a byte count, in the units people read on a file manager.
export function formatBytes(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`;
  const units = ['KB', 'MB', 'GB', 'TB'];
  let value = bytes / 1024;
  let unit = 0;
  while (value >= 1024 && unit < units.length - 1) {
    value /= 1024;
    unit++;
  }
  return `${value >= 10 ? Math.round(value) : value.toFixed(1).replace(/\.0$/, '')} ${units[unit]}`;
}

export function isImage(item: Pick<Media, 'mime'>): boolean {
  return item.mime.startsWith('image/');
}

// The short type word a tile shows: "JPG", "PNG", "PDF".
export function typeLabel(item: Pick<Media, 'mime'>): string {
  const sub = item.mime.split('/')[1] ?? item.mime;
  return (sub === 'jpeg' ? 'jpg' : sub).toUpperCase();
}

// "1600 × 900" for an image with known dimensions, else "".
export function dimensions(item: Pick<Media, 'width' | 'height'>): string {
  return item.width && item.height ? `${item.width} × ${item.height}` : '';
}

// One line of facts under a tile: type, size and, for images, dimensions.
export function tileMeta(item: Pick<Media, 'mime' | 'size' | 'width' | 'height'>): string {
  return [typeLabel(item), formatBytes(item.size), dimensions(item)].filter(Boolean).join(' · ');
}

export function focalOf(item: Pick<Media, 'focal_x' | 'focal_y'>): FocalPoint {
  return item.focal_x != null && item.focal_y != null ? { x: item.focal_x, y: item.focal_y } : { x: 0.5, y: 0.5 };
}

// CSS object-position for a cropped thumbnail, so the grid shows the same part
// of the image the site keeps in view.
export function objectPosition(item: Pick<Media, 'focal_x' | 'focal_y'>): string {
  const { x, y } = focalOf(item);
  return `${Math.round(x * 100)}% ${Math.round(y * 100)}%`;
}

const clamp01 = (v: number) => Math.min(1, Math.max(0, v));
const round2 = (v: number) => Math.round(v * 100) / 100;

// The focal point under a pointer on the preview box, to two decimals.
export function focalFromPointer(
  box: { left: number; top: number; width: number; height: number },
  clientX: number,
  clientY: number,
): FocalPoint {
  if (box.width <= 0 || box.height <= 0) return { x: 0.5, y: 0.5 };
  return { x: round2(clamp01((clientX - box.left) / box.width)), y: round2(clamp01((clientY - box.top) / box.height)) };
}

// Arrow keys move the point 5% (Shift: 1%); null for any other key.
export function focalFromKey(point: FocalPoint, key: string, fine = false): FocalPoint | null {
  const step = fine ? 0.01 : 0.05;
  const moves: Record<string, [number, number]> = {
    ArrowLeft: [-step, 0],
    ArrowRight: [step, 0],
    ArrowUp: [0, -step],
    ArrowDown: [0, step],
  };
  const move = moves[key];
  if (!move) return null;
  return { x: round2(clamp01(point.x + move[0])), y: round2(clamp01(point.y + move[1])) };
}

export function isCentre(point: FocalPoint): boolean {
  return point.x === 0.5 && point.y === 0.5;
}

// "42% across, 30% down" for the focal point's screen-reader value.
export function focalText(point: FocalPoint): string {
  return isCentre(point) ? 'Centre' : `${Math.round(point.x * 100)}% across, ${Math.round(point.y * 100)}% down`;
}

const slotWords: Record<MediaUse['slot'], string> = { cover: 'Cover image', body: 'In the text', 'share image': 'Share image', field: 'Custom field' };

export function slotLabel(slot: MediaUse['slot']): string {
  return slotWords[slot];
}

// "Used in 3 places" / "Not used in any entry".
export function usageSummary(count: number): string {
  if (count === 0) return 'Not used in any entry';
  return `Used in ${count} ${count === 1 ? 'place' : 'places'}`;
}

// "The theme Business uses it (Logo)." for a file that theme options name, else "".
export function themeUses(usage: MediaUsage): string {
  return usage.themes.map(({ theme, option }) => `The theme ${theme} uses it (${option}).`).join(' ');
}

// "Settings use it (Site icon)." for a file a site setting names, else "".
export function settingsUses(usage: MediaUsage): string {
  return usage.settings.map((setting) => `Settings use it (${setting}).`).join(' ');
}

// A list row's usage from its use count: "Used in 2 places" / "Not used".
export function usedInLabel(count: number): string {
  return count === 0 ? 'Not used' : usageSummary(count);
}

// The usage the panel may trust: none while a fetch is in flight or after one
// failed, because the cached answer may predate an entry that now uses the file.
export function knownUsage(q: { data: MediaUsage | undefined; isFetching: boolean; isError: boolean }): MediaUsage | undefined {
  return q.isFetching || q.isError ? undefined : q.data;
}

// The delete confirmation's warning. Usage that is loading, refetching or
// failed is unknown (a cached answer may predate an entry that now uses the
// file), so it never reads as "no entry uses this file". Entries the editor
// may not open still count.
export function deleteWarning(usage: MediaUsage | undefined): string {
  if (!usage) return "Couldn't check which entries use this file. Any that do will show a broken image. This cannot be undone.";
  const outside = [themeUses(usage), settingsUses(usage)].filter(Boolean).join(' ');
  const count = usage.data.length + usage.hidden;
  if (count === 0) return outside ? `${outside} The site will show without it. This cannot be undone.` : 'No entry uses this file. This cannot be undone.';
  const live = usage.data.filter((u) => u.status === 'published').length;
  const hidden = usage.hidden ? `, ${usage.hidden} of them in entries you can't open` : '';
  return `${usageSummary(count)}${live ? `, ${live} of them published` : ''}${hidden}. Those entries will show a broken image.${outside && ` ${outside}`}`;
}

export type UploadState = { name: string; status: 'waiting' | 'uploading' | 'done' | 'failed'; error?: string };

// Progress over the files in one drop: finished files count, failed ones too,
// so the bar reaches the end when nothing is left to do.
export function uploadProgress(uploads: UploadState[]): { done: number; failed: number; total: number; percent: number } {
  const done = uploads.filter((u) => u.status === 'done').length;
  const failed = uploads.filter((u) => u.status === 'failed').length;
  const total = uploads.length;
  return { done, failed, total, percent: total === 0 ? 0 : Math.round(((done + failed) / total) * 100) };
}

// "48 files · 212 MB" under the page title.
export function libraryTotals(total: number, bytes: number): string {
  return `${total} ${total === 1 ? 'file' : 'files'} · ${formatBytes(bytes)}`;
}

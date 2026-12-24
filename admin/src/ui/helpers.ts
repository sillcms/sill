export function initials(name: string): string {
  const words = name.trim().split(/\s+/).filter(Boolean);
  const first = words[0] ?? '';
  const last = words.length > 1 ? (words[words.length - 1] ?? '') : '';
  return (Array.from(first)[0] ?? '').concat(Array.from(last)[0] ?? '').toLocaleUpperCase();
}

// The same name always gets the same of the five avatar tints.
export function avatarTone(name: string): 1 | 2 | 3 | 4 | 5 {
  let hash = 0;
  for (const ch of name) hash = (hash * 31 + (ch.codePointAt(0) ?? 0)) >>> 0;
  const tones: Array<1 | 2 | 3 | 4 | 5> = [1, 2, 3, 4, 5];
  return tones[hash % tones.length] ?? 1;
}

export function charCount(length: number, max: number, unit = 'characters'): string {
  return `${length} of ${max} ${unit}`;
}

// Whether a dialog or a popover is open. A message has the dialog role too, but
// it leaves the page in use.
export function dialogIsOpen(): boolean {
  return document.querySelector(':is([role="dialog"], [role="alertdialog"]):not(.ui-toast)') !== null;
}

export type PageItem = number | 'gap';

// First, last, and the current page with one neighbour each side; a gap stands for
// any hidden run, except a single hidden page, which is cheaper to show than "…".
export function pageItems(page: number, pageCount: number): PageItem[] {
  const shown = new Set([1, pageCount, page - 1, page, page + 1]);
  const pages = [...shown].filter((p) => p >= 1 && p <= pageCount).sort((a, b) => a - b);
  const items: PageItem[] = [];
  let prev = 0;
  for (const p of pages) {
    if (p - prev === 2) items.push(p - 1);
    else if (p - prev > 2) items.push('gap');
    items.push(p);
    prev = p;
  }
  return items;
}

export function rangeText(page: number, perPage: number, total: number): string {
  if (total === 0) return 'Showing 0 of 0';
  const from = (page - 1) * perPage + 1;
  const to = Math.min(page * perPage, total);
  return `Showing ${from}–${to} of ${total}`;
}

export interface CreateRow {
  create: string;
}

// The combobox offers "Create …" only when the query names nothing that exists yet.
export function withCreateRow<T>(items: readonly T[], query: string, label: (item: T) => string): Array<T | CreateRow> {
  const trimmed = query.trim();
  if (trimmed === '') return [...items];
  const key = trimmed.toLocaleLowerCase();
  if (items.some((item) => label(item).trim().toLocaleLowerCase() === key)) return [...items];
  return [...items, { create: trimmed }];
}

export function isCreateRow(item: unknown): item is CreateRow {
  return typeof item === 'object' && item !== null && 'create' in item;
}

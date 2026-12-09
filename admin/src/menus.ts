import { queryOptions } from '@tanstack/react-query';
import type { components } from '../../web/src/lib/api/admin-schema';
import { api, type Fetcher } from './api';
import type { Entry } from './entries';

export type Menu = components['schemas']['Menu'];
export type MenuItem = components['schemas']['MenuItem'];
export type MenuInput = components['schemas']['MenuInput'];
export type ItemKind = NonNullable<MenuItem['kind']>;

export const MAX_DEPTH = 3;
export const MAX_ITEMS = 200;

export const menuKeys = {
  all: ['menus'] as const,
  lists: () => [...menuKeys.all, 'list'] as const,
  detail: (id: string) => [...menuKeys.all, 'detail', id] as const,
  entrySearch: (lang: string, q: string) => [...menuKeys.all, 'entry-search', lang, q] as const,
};

export const menuListQuery = queryOptions({
  queryKey: menuKeys.lists(),
  queryFn: async ({ signal }) => (await api<{ data: Menu[] }>('/menus', { signal })).data,
});

export const menuQuery = (id: string) =>
  queryOptions({
    queryKey: menuKeys.detail(id),
    queryFn: async ({ signal }) => (await api<{ data: Menu }>(`/menus/${id}`, { signal })).data,
  });

export const PICKER_SIZE = 20;
const ENTRY_PAGE = 100;

export const entrySearchQuery = (lang: string, q: string) =>
  queryOptions({
    queryKey: menuKeys.entrySearch(lang, q),
    queryFn: ({ signal }) => searchEntries(lang, q, signal),
  });

// /entries lists trashed entries too, so pages are read until enough others
// are found or the list ends.
export async function searchEntries(lang: string, q: string, signal?: AbortSignal, fetcher?: Fetcher): Promise<Entry[]> {
  const found: Entry[] = [];
  for (let offset = 0; ; offset += ENTRY_PAGE) {
    const params = new URLSearchParams({ lang, limit: String(ENTRY_PAGE), offset: String(offset) });
    if (q) params.set('q', q);
    const { data } = await api<{ data: Entry[] }>(`/entries?${params}`, signal ? { signal } : {}, fetcher);
    found.push(...data.filter((e) => e.status !== 'trash'));
    if (found.length >= PICKER_SIZE || data.length < ENTRY_PAGE) return found.slice(0, PICKER_SIZE);
  }
}

// POST answers 409 when the location already has a menu in lang.
export function createMenu(location: string, lang: string, input: MenuInput) {
  return api<{ data: Menu }>(`/menus/${encodeURIComponent(location)}/${encodeURIComponent(lang)}`, {
    method: 'POST',
    body: JSON.stringify(input),
  }).then((r) => r.data);
}

// PUT creates or replaces the whole menu at location and lang.
export function putMenu(location: string, lang: string, input: MenuInput) {
  return api<{ data: Menu }>(`/menus/${encodeURIComponent(location)}/${encodeURIComponent(lang)}`, {
    method: 'PUT',
    body: JSON.stringify(input),
  }).then((r) => r.data);
}

export function copyMenu(location: string, lang: string, sourceLang: string) {
  const path = [location, lang, 'copy-from', sourceLang].map(encodeURIComponent).join('/');
  return api<{ data: Menu }>(`/menus/${path}`, { method: 'POST' }).then((r) => r.data);
}

export function deleteMenu(id: string) {
  return api<void>(`/menus/${id}`, { method: 'DELETE' });
}

// The editor keeps the tree as a flat list in depth-first order, each item
// naming its parent by key, so a subtree is always the item plus the run of
// deeper items after it.
export type FlatItem = {
  key: string;
  parent: string;
  kind: ItemKind;
  label: string;
  entry_id?: string | undefined;
  url: string;
  new_tab: boolean;
  entry?: MenuItem['entry'] | undefined;
  entry_deleted?: boolean | undefined;
};

export function flatten(items: readonly MenuItem[], parent = '', out: FlatItem[] = []): FlatItem[] {
  for (const item of items) {
    const key = item.id ?? newKey();
    out.push({
      key,
      parent,
      kind: item.kind ?? 'heading',
      label: item.label,
      entry_id: item.entry_id,
      url: item.url ?? '',
      new_tab: item.new_tab,
      entry: item.entry,
      entry_deleted: item.entry_deleted,
    });
    flatten(item.children, key, out);
  }
  return out;
}

export function toTree(flat: readonly FlatItem[]): MenuItem[] {
  const children = new Map<string, MenuItem[]>();
  for (const item of flat) {
    const node: MenuItem = { label: item.label, kind: item.kind, new_tab: item.new_tab, position: 0, children: [] };
    if (item.kind === 'entry' && item.entry_id) node.entry_id = item.entry_id;
    if (item.kind === 'url') node.url = item.url;
    if (item.kind === 'heading') node.new_tab = false;
    const siblings = children.get(item.parent) ?? [];
    node.position = siblings.length;
    siblings.push(node);
    children.set(item.parent, siblings);
    children.set(item.key, node.children);
  }
  return children.get('') ?? [];
}

export function newKey(): string {
  return `new-${crypto.randomUUID()}`;
}

export function depths(flat: readonly FlatItem[]): number[] {
  const depthOf = new Map<string, number>();
  return flat.map((item) => {
    const depth = (depthOf.get(item.parent) ?? 0) + 1;
    depthOf.set(item.key, depth);
    return depth;
  });
}

// End index (exclusive) of the subtree that starts at i.
export function subtreeEnd(flat: readonly FlatItem[], i: number): number {
  const d = depths(flat);
  let end = i + 1;
  while (end < flat.length && (d[end] ?? 0) > (d[i] ?? 0)) end++;
  return end;
}

export function removeItem(flat: readonly FlatItem[], i: number): FlatItem[] {
  return [...flat.slice(0, i), ...flat.slice(subtreeEnd(flat, i))];
}

// Swaps the item's subtree with its previous (-1) or next (+1) sibling's.
export function moveItem(flat: readonly FlatItem[], i: number, dir: -1 | 1): FlatItem[] {
  const item = flat[i];
  if (!item) return [...flat];
  const siblings = flat.map((f, index) => ({ f, index })).filter(({ f }) => f.parent === item.parent);
  const at = siblings.findIndex(({ index }) => index === i);
  const other = siblings[at + dir];
  if (!other) return [...flat];
  const [first, second] = dir === -1 ? [other.index, i] : [i, other.index];
  const firstEnd = subtreeEnd(flat, first);
  const secondEnd = subtreeEnd(flat, second);
  return [
    ...flat.slice(0, first),
    ...flat.slice(second, secondEnd),
    ...flat.slice(first, firstEnd),
    ...flat.slice(secondEnd),
  ];
}

// Items the item at i can move under: not itself or its descendants, and not
// so deep that its subtree would pass MAX_DEPTH. '' is the top level.
export function parentOptions(flat: readonly FlatItem[], i: number): string[] {
  const d = depths(flat);
  const end = subtreeEnd(flat, i);
  let height = 0;
  for (let j = i; j < end; j++) height = Math.max(height, (d[j] ?? 0) - (d[i] ?? 0) + 1);
  const options = [''];
  flat.forEach((f, j) => {
    if (j >= i && j < end) return;
    if ((d[j] ?? 0) + height <= MAX_DEPTH) options.push(f.key);
  });
  return options;
}

// Moves the item's subtree to the end of parent's children.
export function setParent(flat: readonly FlatItem[], i: number, parent: string): FlatItem[] {
  const item = flat[i];
  if (!item || item.parent === parent || !parentOptions(flat, i).includes(parent)) return [...flat];
  const end = subtreeEnd(flat, i);
  const block = [{ ...item, parent }, ...flat.slice(i + 1, end)];
  const rest = [...flat.slice(0, i), ...flat.slice(end)];
  const at = parent === '' ? rest.length : subtreeEnd(rest, rest.findIndex((f) => f.key === parent));
  return [...rest.slice(0, at), ...block, ...rest.slice(at)];
}

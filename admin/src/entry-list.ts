import { z } from 'zod';
import type { EntrySort, EntryStatus } from './entries';
import { formatMonthDay } from './format';

// The kit's stage colours: idea amber, draft blue, review violet, published
// green. Scheduled reads as waiting like review, private as set aside like an
// idea, and trash is neutral.
export type StageTone = 'idea' | 'draft' | 'review' | 'published' | 'trash';

export const STAGES: Record<EntryStatus, { label: string; tone: StageTone }> = {
  draft: { label: 'Draft', tone: 'draft' },
  scheduled: { label: 'Scheduled', tone: 'review' },
  published: { label: 'Published', tone: 'published' },
  private: { label: 'Private', tone: 'idea' },
  trash: { label: 'Trash', tone: 'trash' },
};

const MINUTE = 60_000;
const HOUR = 60 * MINUTE;

// "2 min ago", "3 h ago", "Yesterday", then a date: "Dec 5", or "Dec 5, 2025"
// in another year. A future publish date is always absolute.
export function relativeTime(iso: string, now: Date): string {
  const then = new Date(iso);
  const ago = now.getTime() - then.getTime();
  const date = () => formatMonthDay(then, then.getFullYear() !== now.getFullYear());
  if (ago < 0) return date();
  if (ago < MINUTE) return 'Just now';
  if (ago < HOUR) return `${Math.floor(ago / MINUTE)} min ago`;
  const startOfToday = new Date(now.getFullYear(), now.getMonth(), now.getDate()).getTime();
  if (ago < 24 * HOUR && then.getTime() >= startOfToday) return `${Math.floor(ago / HOUR)} h ago`;
  if (then.getTime() >= startOfToday - 24 * HOUR) return 'Yesterday';
  return date();
}

// What the trash purge does to a trashed entry, said when it is trashed.
export const TRASH_NOTICE = 'Moved to trash. It will be deleted for good in 30 days.';

// Whether trashing ids moves any entry into the trash. An entry already there
// keeps its first trashed_at, so trashing it again starts no new 30 days and
// TRASH_NOTICE would overstate the time it has left.
export function entersTrash(ids: readonly string[], statusOf: Readonly<Record<string, string>>): boolean {
  return ids.some((id) => statusOf[id] !== 'trash');
}

// "Deleted in 12 days" for a trashed entry purged at purgeAt, counting a part
// day as a whole one, so a just-trashed entry reads 30 days.
export function purgeLabel(purgeAt: string, now: Date): string {
  const days = Math.ceil((new Date(purgeAt).getTime() - now.getTime()) / (24 * HOUR));
  if (days <= 0) return 'Deleted today';
  return days === 1 ? 'Deleted in 1 day' : `Deleted in ${days} days`;
}

export function entryLanguages(contentLanguage: string | undefined, filter: string | undefined) {
  return { list: filter ?? contentLanguage, create: contentLanguage };
}

export function clampPage(page: number, total: number, perPage: number): number {
  return Math.min(page, Math.max(1, Math.ceil(total / perPage)));
}

export type SortField = 'updated_at' | 'created_at' | 'title' | 'publish_date';

export const SORT_FIELDS: Array<{ value: SortField; label: string }> = [
  { value: 'updated_at', label: 'Updated' },
  { value: 'created_at', label: 'Created' },
  { value: 'title', label: 'Name' },
  { value: 'publish_date', label: 'Publish date' },
];

export function splitSort(sort: EntrySort | undefined): { field: SortField; descending: boolean } {
  const value = sort ?? '-updated_at';
  const descending = value.startsWith('-');
  const field = SORT_FIELDS.find((f) => f.value === value.replace(/^-/, ''))?.value ?? 'updated_at';
  return { field, descending };
}

export function joinSort(field: SortField, descending: boolean): EntrySort {
  switch (field) {
    case 'updated_at':
      return descending ? '-updated_at' : 'updated_at';
    case 'created_at':
      return descending ? '-created_at' : 'created_at';
    case 'title':
      return descending ? '-title' : 'title';
    case 'publish_date':
      return descending ? '-publish_date' : 'publish_date';
  }
}

export const COLUMN_IDS = ['stage', 'author', 'note', 'by', 'updated', 'tags', 'categories', 'lang', 'published'] as const;
export type ColumnId = (typeof COLUMN_IDS)[number];

export const COLUMN_LABELS: Record<ColumnId, string> = {
  stage: 'Stage',
  author: 'Author',
  note: 'Revision note',
  by: 'Updated by',
  updated: 'Updated',
  tags: 'Tags',
  categories: 'Categories',
  lang: 'Language',
  published: 'Publish date',
};

const ColumnSchema = z.object({ id: z.enum(COLUMN_IDS), shown: z.boolean() });

export type Column = z.infer<typeof ColumnSchema>;

export const DEFAULT_COLUMNS: Column[] = COLUMN_IDS.map((id) => ({
  id,
  shown: id === 'stage' || id === 'author' || id === 'note' || id === 'by' || id === 'updated',
}));

// Saved column choices made whole: the saved order and visibility, minus
// anything unknown or repeated, with every column the choice lacks added at
// the end in its default state, so a column added later is never lost.
export function completeColumns(saved: readonly { id: string; shown: boolean }[] | undefined): Column[] {
  const out: Column[] = [];
  for (const c of saved ?? []) {
    const parsed = ColumnSchema.safeParse(c);
    if (parsed.success && !out.some((o) => o.id === parsed.data.id)) out.push(parsed.data);
  }
  for (const c of DEFAULT_COLUMNS) if (!out.some((o) => o.id === c.id)) out.push(c);
  return out;
}

export function moveColumn(columns: readonly Column[], id: ColumnId, by: -1 | 1): Column[] {
  const from = columns.findIndex((c) => c.id === id);
  const to = from + by;
  const next = [...columns];
  const moving = next[from];
  if (from < 0 || to < 0 || to >= next.length || !moving) return next;
  next.splice(from, 1);
  next.splice(to, 0, moving);
  return next;
}

// Drops the column `id` where `target` is, for drag and drop.
export function moveColumnTo(columns: readonly Column[], id: ColumnId, target: ColumnId): Column[] {
  const from = columns.findIndex((c) => c.id === id);
  const to = columns.findIndex((c) => c.id === target);
  const moving = columns[from];
  if (!moving || to < 0 || from === to) return [...columns];
  const next = [...columns];
  next.splice(from, 1);
  next.splice(to, 0, moving);
  return next;
}

// "48 entries", "1 entry".
export function entryCount(total: number): string {
  return `${total} ${total === 1 ? 'entry' : 'entries'}`;
}

// A new entry gets a placeholder slug the editor renames; the suffix keeps
// two quick "New" clicks from colliding.
export function untitledSlug(random: () => number = Math.random): string {
  return `untitled-${Math.floor(random() * 36 ** 6)
    .toString(36)
    .padStart(6, '0')}`;
}

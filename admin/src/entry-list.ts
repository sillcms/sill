import { z } from 'zod';
import type { ContentField, ContentType } from './content-model';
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

export type SortField = 'updated_at' | 'created_at' | 'title' | 'publish_date' | `fields.${string}`;

export const SORT_FIELDS: Array<{ value: SortField; label: string }> = [
  { value: 'updated_at', label: 'Updated' },
  { value: 'created_at', label: 'Created' },
  { value: 'title', label: 'Name' },
  { value: 'publish_date', label: 'Publish date' },
];

// SORT_FIELDS and the custom fields the content model marks sortable.
export function sortFields(fields: readonly ContentField[]): typeof SORT_FIELDS {
  return [...SORT_FIELDS, ...fields.filter((f) => f.sortable).map((f) => ({ value: `fields.${f.key}` as const, label: f.label }))];
}

const isFieldSort = (value: string): value is `fields.${string}` => value.startsWith('fields.');

// The custom field that sort names, or undefined for a built-in sort.
export function sortedField(sort: EntrySort | undefined): string | undefined {
  const value = sort?.replace(/^-/, '') ?? '';
  return isFieldSort(value) ? value.slice('fields.'.length) : undefined;
}

export function splitSort(sort: EntrySort | undefined): { field: SortField; descending: boolean } {
  const value = sort ?? '-updated_at';
  const name = value.replace(/^-/, '');
  const field = isFieldSort(name) ? name : (SORT_FIELDS.find((f) => f.value === name)?.value ?? 'updated_at');
  return { field, descending: value.startsWith('-') };
}

export function joinSort(field: SortField, descending: boolean): EntrySort {
  return descending ? `-${field}` : field;
}

// What the two directions of a sort are called, the descending one first.
export function sortWords(field: SortField, kind: ContentField['kind'] | undefined): [string, string] {
  switch (kind) {
    case undefined:
      return field === 'title' ? ['Z–A', 'A–Z'] : ['Newest', 'Oldest'];
    case 'text':
    case 'textarea':
    case 'url':
    case 'email':
      return ['Z–A', 'A–Z'];
    case 'date':
    case 'datetime':
      return ['Latest', 'Earliest'];
    case 'number':
      return ['Highest', 'Lowest'];
    default:
      return ['Descending', 'Ascending'];
  }
}

// The columns every list can show besides the name. A custom field is a column
// too, by its key, which is never one of these.
export const COLUMN_IDS = ['stage', 'author', 'note', 'by', 'updated', 'tags', 'categories', 'lang', 'published'] as const;
export type BuiltInColumn = (typeof COLUMN_IDS)[number];

export const COLUMN_LABELS: Record<BuiltInColumn, string> = {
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

export const isBuiltIn = (id: string): id is BuiltInColumn => COLUMN_IDS.some((c) => c === id);

export const Column = z.object({ id: z.string(), shown: z.boolean() });
export type Column = z.infer<typeof Column>;

export const DEFAULT_COLUMNS: Column[] = COLUMN_IDS.map((id) => ({
  id,
  shown: id === 'stage' || id === 'author' || id === 'note' || id === 'by' || id === 'updated',
}));

// The columns of one type's list before anyone chose: the ones the type
// declares in its order, then every other column it could show, hidden. The
// title is always the first column, so it is not one of them.
export function defaultColumns(type: ContentType | undefined, fields: readonly ContentField[]): Column[] {
  if (!type) return DEFAULT_COLUMNS;
  const known = [...COLUMN_IDS, ...fields.map((f) => f.key)];
  const declared = type.list_columns.filter((id) => known.includes(id));
  return [...declared.map((id) => ({ id, shown: true })), ...known.filter((id) => !declared.includes(id)).map((id) => ({ id, shown: false }))];
}

// Saved column choices made whole: the saved order and visibility, minus
// anything unknown or repeated, with every column the choice lacks added at
// the end in its default state, so a column added later is never lost.
export function completeColumns(saved: readonly Column[] | undefined, defaults: readonly Column[] = DEFAULT_COLUMNS): Column[] {
  const out: Column[] = [];
  for (const c of [...(saved ?? []), ...defaults]) {
    if (defaults.some((d) => d.id === c.id) && !out.some((o) => o.id === c.id)) out.push(c);
  }
  return out;
}

export function moveColumn(columns: readonly Column[], id: string, by: -1 | 1): Column[] {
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
export function moveColumnTo(columns: readonly Column[], id: string, target: string): Column[] {
  const from = columns.findIndex((c) => c.id === id);
  const to = columns.findIndex((c) => c.id === target);
  const moving = columns[from];
  if (!moving || to < 0 || from === to) return [...columns];
  const next = [...columns];
  next.splice(from, 1);
  next.splice(to, 0, moving);
  return next;
}

// "48 entries", or "1 event" in a list of one type.
export function entryCount(total: number, type?: Pick<ContentType, 'singular' | 'plural'>): string {
  return `${total} ${total === 1 ? (type?.singular ?? 'entry') : (type?.plural ?? 'entries')}`;
}

// Letter and digit in turn, as in "a1b2c3": nobody types that, so a slug that
// ends this way can be told from one somebody chose.
export function randomEnding(random: () => number = Math.random): string {
  const pair = () => `${String.fromCharCode(97 + Math.floor(random() * 26))}${Math.floor(random() * 10)}`;
  return pair() + pair() + pair();
}

// A new entry gets a placeholder slug the editor renames; the ending keeps
// two quick "New" clicks from colliding.
export const untitledSlug = (random?: () => number) => `untitled-${randomEnding(random)}`;

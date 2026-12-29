/// <reference types="bun" />
import { describe, expect, test } from 'bun:test';
import { entryListParams } from './entries';
import {
  clampPage,
  COLUMN_LABELS,
  completeColumns,
  DEFAULT_COLUMNS,
  defaultColumns,
  entersTrash,
  entryCount,
  entryLanguages,
  joinSort,
  moveColumn,
  moveColumnTo,
  purgeLabel,
  relativeTime,
  sortedField,
  sortFields,
  splitSort,
  untitledSlug,
} from './entry-list';
import { EVENT_FIELDS, EVENT_TYPE } from './test-content-model';

describe('relativeTime', () => {
  const now = new Date(2026, 11, 10, 15, 0, 0);
  const at = (d: Date) => d.toISOString();

  test('minutes, hours, yesterday, then a date', () => {
    expect(relativeTime(at(new Date(2026, 11, 10, 14, 59, 40)), now)).toBe('Just now');
    expect(relativeTime(at(new Date(2026, 11, 10, 14, 58)), now)).toBe('2 min ago');
    expect(relativeTime(at(new Date(2026, 11, 10, 12, 0)), now)).toBe('3 h ago');
    expect(relativeTime(at(new Date(2026, 11, 9, 23, 0)), now)).toBe('Yesterday');
    expect(relativeTime(at(new Date(2026, 11, 5, 9, 0)), now)).toBe('Dec 5');
    expect(relativeTime(at(new Date(2025, 11, 5, 9, 0)), now)).toBe('Dec 5, 2025');
  });

  test('an edit late last night is yesterday, not hours ago', () => {
    const morning = new Date(2026, 11, 10, 1, 0);
    expect(relativeTime(at(new Date(2026, 11, 9, 23, 0)), morning)).toBe('Yesterday');
  });

  test('a future publish date is a date, never just now', () => {
    expect(relativeTime(at(new Date(2026, 11, 17, 15, 0)), now)).toBe('Dec 17');
    expect(relativeTime(at(new Date(2027, 0, 5, 15, 0)), now)).toBe('Jan 5, 2027');
  });
});

describe('entryLanguages', () => {
  test('the filter overrides only the list language', () => {
    expect(entryLanguages('en', 'fr')).toEqual({ list: 'fr', create: 'en' });
    expect(entryLanguages('en', undefined)).toEqual({ list: 'en', create: 'en' });
    expect(entryLanguages(undefined, 'fr')).toEqual({ list: 'fr', create: undefined });
  });
});

describe('clampPage', () => {
  test('keeps a real page and brings an out-of-range page back to the last', () => {
    expect(clampPage(1, 50, 50)).toBe(1);
    expect(clampPage(999, 50, 50)).toBe(1);
    expect(clampPage(4, 101, 50)).toBe(3);
    expect(clampPage(2, 0, 50)).toBe(1);
  });
});

describe('sort', () => {
  test('splits and joins every server sort', () => {
    for (const sort of ['-updated_at', 'updated_at', '-created_at', 'created_at', 'title', '-title', '-publish_date', 'publish_date'] as const) {
      const { field, descending } = splitSort(sort);
      expect(joinSort(field, descending)).toBe(sort);
    }
  });

  test('no sort is newest edit first', () => {
    expect(splitSort(undefined)).toEqual({ field: 'updated_at', descending: true });
  });
});

describe('columns', () => {
  test('keeps a saved order and visibility', () => {
    const saved = moveColumn(DEFAULT_COLUMNS, 'tags', -1).map((c) => (c.id === 'note' ? { ...c, shown: false } : c));
    const parsed = completeColumns(saved);
    expect(parsed.map((c) => c.id)).toEqual(['stage', 'author', 'note', 'by', 'tags', 'updated', 'categories', 'lang', 'published']);
    expect(parsed.find((c) => c.id === 'note')?.shown).toBe(false);
  });

  test('adds a missing column last, and drops an unknown or repeated one', () => {
    expect(completeColumns(undefined)).toEqual(DEFAULT_COLUMNS);
    const partial = completeColumns([{ id: 'by', shown: true }, { id: 'password', shown: true }, { id: 'by', shown: false }]);
    expect(partial.map((c) => c.id)).toEqual(['by', 'stage', 'author', 'note', 'updated', 'tags', 'categories', 'lang', 'published']);
    expect(partial[0]).toEqual({ id: 'by', shown: true });
  });

  test('Updated by and Categories are choosable columns', () => {
    expect(COLUMN_LABELS.by).toBe('Updated by');
    expect(COLUMN_LABELS.categories).toBe('Categories');
    expect(DEFAULT_COLUMNS.find((c) => c.id === 'categories')?.shown).toBe(false);
  });

  test('dropping a column on another takes its place', () => {
    expect(moveColumnTo(DEFAULT_COLUMNS, 'by', 'stage').map((c) => c.id).slice(0, 3)).toEqual(['by', 'stage', 'author']);
    expect(moveColumnTo(DEFAULT_COLUMNS, 'stage', 'note').map((c) => c.id).slice(0, 3)).toEqual(['author', 'note', 'stage']);
    expect(moveColumnTo(DEFAULT_COLUMNS, 'stage', 'stage')).toEqual(DEFAULT_COLUMNS);
  });

  test('a move past either end changes nothing', () => {
    expect(moveColumn(DEFAULT_COLUMNS, 'stage', -1)).toEqual(DEFAULT_COLUMNS);
    expect(moveColumn(DEFAULT_COLUMNS, 'published', 1)).toEqual(DEFAULT_COLUMNS);
  });
});

describe('entryListParams', () => {
  test('sends the server filters, sort and page window', () => {
    const q = entryListParams({ page: 3, perPage: 25, lang: 'fr', status: 'draft', author: 'a1', tag: 't1', q: 'menu', sort: 'title' });
    expect(Object.fromEntries(q)).toEqual({
      limit: '25',
      offset: '50',
      lang: 'fr',
      status: 'draft',
      author: 'a1',
      tag: 't1',
      q: 'menu',
      sort: 'title',
    });
  });
});

describe('a declared type', () => {
  const shown = (columns: ReturnType<typeof completeColumns>) => columns.filter((c) => c.shown).map((c) => c.id);
  const defaults = defaultColumns({ ...EVENT_TYPE, list_columns: ['title', 'venue', 'gone', 'stage'] }, EVENT_FIELDS);

  test('starts with the columns its code declares and offers every other one', () => {
    expect(shown(defaults)).toEqual(['venue', 'stage']);
    expect(defaults.map((c) => c.id)).toContain('seats');
    expect(defaults.map((c) => c.id)).toContain('updated');
  });

  test('a saved choice wins, less a field the type no longer has', () => {
    const saved = [{ id: 'seats', shown: true }, { id: 'dress_code', shown: true }, { id: 'venue', shown: false }];
    expect(shown(completeColumns(saved, defaults))).toEqual(['seats', 'stage']);
  });

  test('sorts by the fields its code marks sortable', () => {
    expect(sortFields(EVENT_FIELDS).at(-1)).toEqual({ value: 'fields.starts_on', label: 'Starts on' });
    expect(sortFields(EVENT_FIELDS)).toHaveLength(5);
    expect(splitSort('-fields.starts_on')).toEqual({ field: 'fields.starts_on', descending: true });
    expect(joinSort('fields.starts_on', true)).toBe('-fields.starts_on');
    expect([sortedField('-fields.starts_on'), sortedField('-title'), sortedField(undefined)]).toEqual(['starts_on', undefined, undefined]);
  });
});

test('entryCount', () => {
  expect(entryCount(1)).toBe('1 entry');
  expect(entryCount(48)).toBe('48 entries');
  expect(entryCount(1, EVENT_TYPE)).toBe('1 event');
  expect(entryCount(0, EVENT_TYPE)).toBe('0 events');
});

test('untitledSlug is a valid slug', () => {
  expect(untitledSlug(() => 0)).toBe('untitled-a0a0a0');
  expect(untitledSlug(() => 0.999999)).toMatch(/^untitled-([a-z][0-9]){3}$/);
});

describe('purgeLabel', () => {
  const now = new Date(2026, 11, 10, 15, 0, 0);
  const inDays = (d: number) => new Date(now.getTime() + d * 24 * 3600_000).toISOString();

  test('counts whole days left, a part day as one', () => {
    expect(purgeLabel(inDays(30), now)).toBe('Deleted in 30 days');
    expect(purgeLabel(inDays(29.99), now)).toBe('Deleted in 30 days');
    expect(purgeLabel(inDays(0.5), now)).toBe('Deleted in 1 day');
    expect(purgeLabel(inDays(-0.1), now)).toBe('Deleted today');
  });
});

describe('entersTrash', () => {
  test('is false when every entry is already in the trash', () => {
    expect(entersTrash(['a', 'b'], { a: 'trash', b: 'trash' })).toBe(false);
  });
  test('is true when one entry is not in the trash yet', () => {
    expect(entersTrash(['a', 'b'], { a: 'trash', b: 'draft' })).toBe(true);
  });
  test('is true for an entry whose status is unknown', () => {
    expect(entersTrash(['a'], {})).toBe(true);
  });
});

/// <reference types="bun" />
import { expect, test } from 'bun:test';
import { fieldText } from './entry-field-text';
import { EVENT_FIELDS, field } from './test-content-model';

const context = { links: {}, files: { m1: { filename: 'poster.png' } }, readsMedia: true, timeZone: 'Europe/Berlin' };
const text = (key: string, value: Parameters<typeof fieldText>[1], over = {}) => {
  const found = EVENT_FIELDS.find((f) => f.key === key);
  if (!found) throw new Error(`no field ${key}`);
  return fieldText(found, value, { ...context, ...over });
};

test('each kind of field reads as a person writes it', () => {
  expect(text('venue', 'Town hall')).toBe('Town hall');
  expect(text('seats', 0)).toBe('0');
  expect(text('free', false)).toBe('No');
  expect(text('starts_on', '2027-01-31')).toBe('Jan 31, 2027');
  expect(text('doors_open', '2027-01-31T23:30:00Z')).toMatch(/^Feb 1, 2027\D+12:30\sAM$/);
  expect(text('level', 'intro')).toBe('Introduction');
  expect(text('topics', ['go', 'web'])).toBe('Go, Web');
  expect(text('venue', undefined)).toBe('');
  expect(text('speakers', [])).toBe('');
});

test('a value left by an older declaration shows as it is stored', () => {
  expect(text('level', 'retired')).toBe('retired');
  expect(text('starts_on', 'next spring')).toBe('next spring');
  expect(fieldText(field('note', 'text'), ['a', 'b'], context)).toBe('a, b');
});

test('no value a field can hold from another kind breaks the list', () => {
  const shown = (kind: Parameters<typeof field>[1]) =>
    ['2027-13-01', '2027-02-30', 'Room 5', 7, true, ['a', 'b']].map((value) => fieldText(field('old', kind), value, context));
  const stored = ['2027-13-01', '2027-02-30', 'Room 5', '7', 'true', 'a, b'];
  for (const kind of ['text', 'textarea', 'number', 'url', 'email', 'date', 'datetime', 'select', 'multiselect'] as const) {
    expect([kind, ...shown(kind)]).toEqual([kind, ...stored]);
  }
  expect(shown('boolean')).toEqual(['2027-13-01', '2027-02-30', 'Room 5', '7', 'Yes', 'a, b']);
  // An id never shows, and nothing here says that the stored text is not one.
  expect(shown('media')).toEqual(Array(6).fill('File not found'));
  expect(shown('reference')).toEqual([...Array(5).fill('Missing'), 'Missing, Missing']);
  expect(fieldText(field('old', 'reference'), 'constructor', context)).toBe('Missing');
  expect(fieldText(field('old', 'datetime'), '2027-01-31', context)).toBe('2027-01-31');
  expect(fieldText(field('old', 'datetime'), '2027-02-30T10:00:00Z', context)).toBe('2027-02-30T10:00:00Z');
});

test('a file shows by name, or as chosen to someone without the media library', () => {
  expect(text('poster', 'm1')).toBe('poster.png');
  expect(text('poster', 'm2')).toBe('File not found');
  expect(text('poster', 'm1', { files: undefined, readsMedia: false })).toBe('File chosen');
});

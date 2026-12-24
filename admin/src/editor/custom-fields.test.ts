/// <reference types="bun" />
import { expect, test } from 'bun:test';
import type { ContentField } from '../content-model';
import { EVENT_FIELDS, field } from '../test-content-model';
import { changedFields, defaultFieldValues, type FieldValue, fieldsSchema, fieldValues, missingFields, newFields } from './custom-fields';

const messages = (f: ContentField, value: FieldValue) => {
  const result = fieldsSchema([f]).safeParse({ [f.key]: value });
  return result.success ? [] : result.error.issues.map((i) => i.message);
};

test('a save sends the fields the editor changed and no others', () => {
  const stored = { venue: 'Hall', seats: 19.5, free: true, topics: ['go'], starts_on: '2027-01-31' };
  const values = fieldValues(EVENT_FIELDS, stored);
  expect(changedFields(EVENT_FIELDS, values, stored)).toEqual({});
  const edited = { ...values, venue: 'Barn', seats: ' 20 ', free: false, topics: ['go', 'web'], starts_on: '', directions: '' };
  expect(changedFields(EVENT_FIELDS, edited, stored)).toEqual({ venue: 'Barn', seats: 20, free: false, topics: ['go', 'web'], starts_on: null });
  expect(changedFields(EVENT_FIELDS, { ...values, seats: ' ', topics: [] }, stored)).toEqual({ seats: null, topics: null });
});

test('a stored value the field cannot show is not cleared by a save', () => {
  const stored = { topics: 'go', free: 'yes', venue: ['Hall'] };
  const values = fieldValues(EVENT_FIELDS, stored);
  expect(values).toMatchObject({ topics: [], free: null, venue: '' });
  expect(changedFields(EVENT_FIELDS, { ...values, tickets: 'https://example.com' }, stored)).toEqual({ tickets: 'https://example.com' });
});

test('a required switch nobody touched is sent as off', () => {
  const consent = field('consent', 'boolean', { required: true });
  expect(changedFields([consent], fieldValues([consent], {}), {})).toEqual({ consent: false });
  expect(changedFields([consent], fieldValues([consent], { consent: true }), { consent: true })).toEqual({});
});

test('a required switch with a stored value it cannot show is left as it is', () => {
  const consent = field('consent', 'boolean', { required: true });
  const stored = { consent: 'yes' };
  expect(changedFields([consent], fieldValues([consent], stored), stored)).toEqual({});
  expect(changedFields([consent], { consent: false }, stored)).toEqual({ consent: false });
  expect(changedFields([consent], fieldValues([consent], { consent: null }), { consent: null })).toEqual({ consent: false });
});

test('a new entry starts from the defaults and sends them, or null for one that was cleared', () => {
  const fields = [
    field('city', 'text', { default: 'Haifa' }),
    field('seats', 'number', { default: 10 }),
    field('free', 'boolean', { default: true }),
    field('topics', 'multiselect', { default: ['go'] }),
    field('venue', 'text', { required: true }),
    field('directions', 'textarea'),
  ];
  const values = defaultFieldValues(fields);
  expect(values).toEqual({ city: 'Haifa', seats: '10', free: true, topics: ['go'], venue: '', directions: '' });
  expect(newFields(fields, { ...values, venue: 'Hall' })).toEqual({ city: 'Haifa', seats: 10, free: true, topics: ['go'], venue: 'Hall' });
  expect(newFields(fields, { ...values, city: '', topics: [], venue: 'Hall' })).toEqual({ city: null, seats: 10, free: true, topics: null, venue: 'Hall' });
});

test('missing required fields are named, a switch is never missing', () => {
  const fields = [field('venue', 'text', { required: true }), field('topics', 'multiselect', { required: true }), field('free', 'boolean', { required: true }), field('note', 'text')];
  expect(missingFields(fields, { venue: ' ', topics: [], free: null, note: '' }).map((f) => f.key)).toEqual(['venue', 'topics']);
  expect(missingFields(fields, { venue: 'Hall', topics: ['go'], free: null, note: '' })).toEqual([]);
});

const text = field('venue', 'text', { min_length: 2, max_length: 3, pattern: '^[A-Zé😀]' });
const seats = field('seats', 'number', { min: 1, max: 500 });
const topics = field('topics', 'multiselect', { min_items: 2, max_items: 2, options: [{ value: 'go', label: 'Go' }, { value: 'web', label: 'Web' }, { value: 'ops', label: 'Ops' }] });
const cases: Array<[string, ContentField, FieldValue, string[]]> = [
  ['text in range', text, 'Hal', []],
  ['characters are counted, not UTF-16 units', text, '😀😀😀', []],
  ['text too short', text, 'H', ['Venue must be at least 2 characters long']],
  ['text too long', text, 'Hall', ['Venue must be at most 3 characters long']],
  ['a pattern is left to the API', text, 'hal', []],
  ['a pattern with RE2 whitespace is left to the API', field('place', 'text', { pattern: '^\\S+$' }), 'New\u00a0York', []],
  ['a pattern JavaScript cannot read is left to the API', field('code', 'text', { pattern: '^[[:alpha:]]+\\z' }), '12', []],
  ['empty text is left to the API', field('venue', 'text', { required: true, min_length: 2 }), '', []],
  ['number', seats, '20', []],
  ['number with trailing zeros', seats, '19.90', []],
  ['number that is text', seats, 'many', ['Seats must be a number']],
  ['number with a comma', seats, '1,5', ['Seats must be a number']],
  ['number too small', seats, '0', ['Seats must be at least 1']],
  ['number too large', seats, '1e3', ['Seats must be at most 500']],
  [
    'number JavaScript cannot hold',
    field('isbn', 'number'),
    '9007199254740993',
    ['Isbn has more digits than a number field can keep exactly: use at most 15, or a text field'],
  ],
  ['large round number', field('isbn', 'number'), '1e21', []],
  ['number that underflows', field('isbn', 'number'), '1e-400', ['Isbn has more digits than a number field can keep exactly: use at most 15, or a text field']],
  ['select', field('level', 'select', { options: [{ value: 'a', label: 'A' }] }), 'b', ['Level "b" is not one of the options']],
  ['too few items', topics, ['go'], ['Topics must have at least 2 items']],
  ['too many items', topics, ['go', 'web', 'ops'], ['Topics must have at most 2 items']],
  ['no items is empty, not too few', topics, [], []],
  ['item that is no option', topics, ['go', 'rust'], ['Topics "rust" is not one of the options']],
  ['url', field('tickets', 'url'), 'https://example.com/a?b', []],
  ['relative url', field('tickets', 'url'), '/a', ['Tickets must be an absolute http or https URL']],
  ['email', field('contact', 'email'), 'a@example.com', []],
  ['email without a host', field('contact', 'email'), 'a@', ['Contact must be an email address']],
  ['datetime', field('doors', 'datetime'), '2027-01-31T09:00:00Z', []],
  [
    'datetime at a clock change',
    field('doors', 'datetime'),
    '2027-10-31T02:30',
    ['Doors does not exist or occurs twice on that day, because the clocks change. Choose another time'],
  ],
];
for (const [name, f, value, want] of cases) {
  test(`validation: ${name}`, () => expect(messages(f, value)).toEqual(want));
}

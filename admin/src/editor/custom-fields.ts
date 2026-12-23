import { z } from 'zod';
import type { ContentField } from '../content-model';
import type { Entry } from '../entries';

type StoredFields = NonNullable<Entry['fields']>;
type StoredValue = StoredFields[string];

// What a control holds: a list for multiselect and multiple references, true,
// false or null (never answered) for boolean, and text for the rest. A number
// stays the text that was typed until it is sent.
export type FieldValue = string | boolean | string[] | null;
export type FieldValues = Record<string, FieldValue>;

export const isList = (f: ContentField) => f.kind === 'multiselect' || f.multiple === true;

function fieldValue(f: ContentField, stored: StoredValue | undefined): FieldValue {
  if (isList(f)) return Array.isArray(stored) ? stored : [];
  if (f.kind === 'boolean') return typeof stored === 'boolean' ? stored : null;
  return typeof stored === 'string' || typeof stored === 'number' ? String(stored) : '';
}

export function fieldValues(fields: readonly ContentField[], stored: StoredFields | undefined): FieldValues {
  return Object.fromEntries(fields.map((f) => [f.key, fieldValue(f, stored?.[f.key])]));
}

// A new entry starts from the defaults the code declares.
export function defaultFieldValues(fields: readonly ContentField[]): FieldValues {
  return Object.fromEntries(fields.map((f) => [f.key, fieldValue(f, f.default)]));
}

function same(a: FieldValue, b: FieldValue): boolean {
  if (Array.isArray(a) && Array.isArray(b)) return a.length === b.length && a.every((v, i) => v === b[i]);
  return a === b;
}

const blank = (value: FieldValue) => (typeof value === 'string' ? value.trim() === '' : Array.isArray(value) && value.length === 0);

function storedValue(f: ContentField, value: FieldValue): StoredValue {
  if (blank(value)) return null;
  return f.kind === 'number' ? Number(value) : value;
}

// The `fields` of a save: only what the editor changed. The API keeps a key
// that is left out, so a value this form does not show, or shows as empty
// because it does not fit the field any more, is never cleared by accident.
export function changedFields(fields: readonly ContentField[], values: FieldValues, stored: StoredFields | undefined): StoredFields {
  const out: StoredFields = {};
  for (const f of fields) {
    const value = values[f.key];
    if (value === undefined) continue;
    // A required switch that was never touched shows off, so off is its answer.
    if (f.kind === 'boolean' && f.required && value === null) out[f.key] = false;
    else if (!same(value, fieldValue(f, stored?.[f.key]))) out[f.key] = storedValue(f, value);
  }
  return out;
}

// The fields of a new entry: everything that has a value, and null for a
// default the editor cleared.
export function newFields(fields: readonly ContentField[], values: FieldValues): StoredFields {
  const defaults = Object.fromEntries(fields.flatMap((f) => (f.default === undefined ? [] : [[f.key, f.default]])));
  return changedFields(fields, values, defaults);
}

// Required fields that are still empty. Only the API refuses them; the editor
// uses this to leave them out of autosave, which would be refused every time.
export function missingFields(fields: readonly ContentField[], values: FieldValues): ContentField[] {
  return fields.filter((f) => f.required && blank(values[f.key] ?? null));
}

const count = (n: number, noun: string) => `${n} ${noun}${n === 1 ? '' : 's'}`;

// Digits and exponent of a decimal, so 19.90 equals 19.9 and 1e3 equals 1000.
function decimal(text: string): string {
  const [mantissa = '', exponent = '0'] = text.replace(/^[+-]/, '').toLowerCase().split('e');
  const [whole = '', fraction = ''] = mantissa.split('.');
  const digits = (whole + fraction).replace(/^0+/, '');
  const significant = digits.replace(/0+$/, '');
  if (significant === '') return '0';
  return `${significant}e${Number(exponent) - fraction.length + digits.length - significant.length}`;
}

function numberProblem(f: ContentField, text: string): string | undefined {
  const trimmed = text.trim();
  if (!/^[+-]?(\d+\.?\d*|\.\d+)(e[+-]?\d+)?$/i.test(trimmed)) return 'must be a number';
  const n = Number(trimmed);
  if (!Number.isFinite(n)) return 'must be a finite number';
  // JSON.stringify would send another number than the one on the screen.
  if (decimal(trimmed) !== decimal(String(n))) return 'has more digits than a number field can keep exactly: use at most 15, or a text field';
  if (f.min !== undefined && n < f.min) return `must be at least ${f.min}`;
  if (f.max !== undefined && n > f.max) return `must be at most ${f.max}`;
  return undefined;
}

function listProblem(f: ContentField, list: string[]): string | undefined {
  if (f.min_items !== undefined && list.length < f.min_items) return `must have at least ${count(f.min_items, 'item')}`;
  if (f.max_items !== undefined && list.length > f.max_items) return `must have at most ${count(f.max_items, 'item')}`;
  const unknown = f.kind === 'multiselect' ? list.find((v) => !hasOption(f, v)) : undefined;
  return unknown === undefined ? undefined : `"${unknown}" is not one of the options`;
}

const hasOption = (f: ContentField, value: string) => (f.options ?? []).some((o) => o.value === value);

// The pattern is an RE2 expression. One that JavaScript cannot read, or reads
// more strictly, must not block a value the API takes: with these flags the
// first throws, and "." matches at least what it matches in RE2.
function matches(pattern: string, value: string): boolean {
  try {
    return new RegExp(pattern, 'su').test(value);
  } catch {
    return true;
  }
}

function textProblem(f: ContentField, text: string): string | undefined {
  switch (f.kind) {
    case 'select':
      return hasOption(f, text) ? undefined : `"${text}" is not one of the options`;
    case 'date':
      return /^\d{4}-\d{2}-\d{2}$/.test(text) ? undefined : 'must be a date such as 2027-01-31';
    case 'datetime':
      // The picker leaves a wall-clock time here when the clock change makes it no single moment.
      return /(Z|[+-]\d{2}:\d{2})$/i.test(text) ? undefined : 'does not exist or occurs twice on that day, because the clocks change. Choose another time';
    case 'url':
      if (!/^https?:\/\/[^/?#\s]/i.test(text)) return 'must be an absolute http or https URL';
      break;
    case 'email':
      if (!/^[^\s@]+@[^\s@]+$/.test(text)) return 'must be an email address';
      break;
  }
  const length = [...text].length;
  if (f.min_length !== undefined && length < f.min_length) return `must be at least ${count(f.min_length, 'character')} long`;
  if (f.max_length !== undefined && length > f.max_length) return `must be at most ${count(f.max_length, 'character')} long`;
  if (f.pattern && !matches(f.pattern, text)) return 'does not match the pattern';
  return undefined;
}

// Why the API would refuse the value, in its own words, or undefined. An empty
// value passes here: whether one is required is the API's answer.
function problem(f: ContentField, value: FieldValue): string | undefined {
  if (Array.isArray(value)) return blank(value) ? undefined : listProblem(f, value);
  if (typeof value !== 'string' || blank(value)) return undefined;
  return f.kind === 'number' ? numberProblem(f, value) : textProblem(f, value);
}

function fieldSchema(f: ContentField) {
  return z.custom<FieldValue>().superRefine((value, ctx) => {
    const found = problem(f, value);
    if (found) ctx.addIssue({ code: 'custom', message: `${f.label} ${found}` });
  });
}

export function fieldsSchema(fields: readonly ContentField[]) {
  return z.object(Object.fromEntries(fields.map((f) => [f.key, fieldSchema(f)])));
}

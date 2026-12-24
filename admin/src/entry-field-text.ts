import type { ContentField } from './content-model';
import type { Entry, EntryPage, LinkedEntry } from './entries';

type Stored = NonNullable<Entry['fields']>[string];

export type FieldTextContext = {
  links: EntryPage['links'];
  files: EntryPage['files'];
  // Whether the reader may open the media library. Without it the list has no file names.
  readsMedia: boolean;
  timeZone: string;
};

const day = new Intl.DateTimeFormat('en-US', { month: 'short', day: 'numeric', year: 'numeric', timeZone: 'UTC' });
const moments = new Map<string, Intl.DateTimeFormat>();

// Date.parse also reads a moment into text such as "Room 5" and moves February
// 30 into March, so the forms the API stores are checked first.
function isDay(value: string): boolean {
  const at = /^\d{4}-\d{2}-\d{2}$/.test(value) ? Date.parse(value) : NaN;
  return Number.isFinite(at) && new Date(at).toISOString().startsWith(value);
}

function dayText(value: string): string {
  return isDay(value) ? day.format(Date.parse(value)) : value;
}

function moment(value: string, timeZone: string): string {
  const at = /^\d{4}-\d{2}-\d{2}T.*(Z|[+-]\d{2}:\d{2})$/i.test(value) && isDay(value.slice(0, 10)) ? Date.parse(value) : NaN;
  if (!Number.isFinite(at)) return value;
  const format = moments.get(timeZone) ?? new Intl.DateTimeFormat('en-US', { dateStyle: 'medium', timeStyle: 'short', timeZone });
  moments.set(timeZone, format);
  return format.format(at);
}

// Text stored in place of an id can be the name of something every object has.
function own<T>(from: Record<string, T> | undefined, key: string): T | undefined {
  return from && Object.hasOwn(from, key) ? from[key] : undefined;
}

export const linkedTitle = (link: LinkedEntry) => (link.restricted ? "Entry you can't open" : link.title || 'Untitled');

function linkTitle(id: string, links: EntryPage['links']): string {
  const link = own(links, id);
  return link ? linkedTitle(link) : 'Missing';
}

// A custom field's value as the entries list shows it, empty for no value. A
// value the field's kind does not take, left by an older declaration, shows as
// it is stored; an id never shows.
export function fieldText(field: ContentField, value: Stored | undefined, { links, files, readsMedia, timeZone }: FieldTextContext): string {
  if (value === undefined || value === null || value === '') return '';
  const values = Array.isArray(value) ? value : [String(value)];
  const stored = values.join(', ');
  switch (field.kind) {
    case 'boolean':
      return value === true ? 'Yes' : value === false ? 'No' : stored;
    case 'date':
      return dayText(stored);
    case 'datetime':
      return moment(stored, timeZone);
    case 'select':
    case 'multiselect':
      return values.map((v) => field.options?.find((o) => o.value === v)?.label ?? v).join(', ');
    case 'media':
      return own(files, String(value))?.filename ?? (readsMedia ? 'File not found' : 'File chosen');
    case 'reference': {
      // The API names the first three links of a field.
      const more = values.length > 3 ? ` +${values.length - 3}` : '';
      return values.slice(0, 3).map((id) => linkTitle(id, links)).join(', ') + more;
    }
    default:
      return stored;
  }
}

import type { ContentField } from './content-model';
import type { Entry, EntryPage } from './entries';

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

function moment(value: string, timeZone: string): string {
  const at = Date.parse(value);
  if (!Number.isFinite(at)) return value;
  const format = moments.get(timeZone) ?? new Intl.DateTimeFormat('en-US', { dateStyle: 'medium', timeStyle: 'short', timeZone });
  moments.set(timeZone, format);
  return format.format(at);
}

function linkTitle(id: string, links: EntryPage['links']): string {
  const link = links?.[id];
  if (!link) return 'Missing';
  return link.restricted ? "Entry you can't open" : link.title || 'Untitled';
}

// A custom field's value as the entries list shows it, empty for no value. A
// value the field's kind does not take, left by an older declaration, shows as
// it is stored; an id never shows.
export function fieldText(field: ContentField, value: Stored | undefined, { links, files, readsMedia, timeZone }: FieldTextContext): string {
  if (value === undefined || value === null || value === '') return '';
  const values = Array.isArray(value) ? value : [String(value)];
  switch (field.kind) {
    case 'boolean':
      return value === true ? 'Yes' : 'No';
    case 'date':
      return /^\d{4}-\d{2}-\d{2}$/.test(String(value)) ? day.format(Date.parse(String(value))) : String(value);
    case 'datetime':
      return moment(String(value), timeZone);
    case 'select':
    case 'multiselect':
      return values.map((v) => field.options?.find((o) => o.value === v)?.label ?? v).join(', ');
    case 'media':
      return files?.[String(value)]?.filename ?? (readsMedia ? 'File not found' : 'File chosen');
    case 'reference': {
      // The API names the first three links of a field.
      const more = values.length > 3 ? ` +${values.length - 3}` : '';
      return values.slice(0, 3).map((id) => linkTitle(id, links)).join(', ') + more;
    }
    default:
      return values.join(', ');
  }
}

import { queryOptions } from '@tanstack/react-query';
import type { components } from '../../web/src/lib/api/admin-schema';
import { api } from './api';

export type Global = components['schemas']['Global'];
export type GlobalInput = components['schemas']['GlobalInput'];
export type GlobalType = components['schemas']['GlobalType'];
export type GlobalUse = components['schemas']['GlobalUse'];
export type GlobalLink = { label: string; href: string };

export const globalTypes: { value: GlobalType; label: string }[] = [
  { value: 'text', label: 'Text' },
  { value: 'long_text', label: 'Long text' },
  { value: 'link', label: 'Link' },
  { value: 'image', label: 'Image' },
  { value: 'links', label: 'List of links' },
];

export const globalKeys = {
  all: ['globals'] as const,
  list: () => ['globals', 'list', {}] as const,
  usage: (id: string) => ['globals', 'usage', id] as const,
};

// The API pages globals at 100 at most and sends no total, so the list reads
// pages until a short one instead of silently dropping later fields.
export const GLOBAL_PAGE = 100;

export async function fetchGlobals(fetchPage: (offset: number) => Promise<Global[]>): Promise<Global[]> {
  const byId = new Map<string, Global>();
  for (let offset = 0; ; offset += GLOBAL_PAGE) {
    const page = await fetchPage(offset);
    for (const global of page) byId.set(global.id, global);
    if (page.length < GLOBAL_PAGE) return [...byId.values()];
  }
}

// Readable by any editor, so the text editor's "Global value" picker can list them.
export const globalsQuery = queryOptions({
  queryKey: globalKeys.list(),
  queryFn: async ({ signal }) => fetchGlobals((offset) => api<{ data: Global[] }>(`/globals?limit=${GLOBAL_PAGE}&offset=${offset}`, { signal }).then((r) => r.data)),
  staleTime: 60_000,
});

// Always fetched fresh when the delete dialog opens: a cached list could miss
// a page that started using the global since.
export const globalUsageQuery = (id: string) =>
  queryOptions({
    queryKey: globalKeys.usage(id),
    queryFn: async ({ signal }) => (await api<{ data: GlobalUse[] }>(`/globals/${encodeURIComponent(id)}/usage`, { signal })).data,
    staleTime: 0,
    refetchOnMount: 'always',
  });

// The globals a text block can insert. Images have no text to show in a
// sentence, and a hidden global would show nothing on the site, so neither is
// offered. The API already leaves hidden globals out for editors without
// settings:manage; this also keeps them out of an administrator's picker.
export function pickableGlobals(list: readonly Global[]): Global[] {
  return list.filter((global) => global.public && global.type !== 'image');
}

export type GlobalValueLanguage = { code: string; direction?: 'ltr' | 'rtl' | undefined };
export type GlobalPickerValue = { text: string; lang: string; direction?: 'ltr' | 'rtl' | undefined };

export function pickerValue(global: Global, language: GlobalValueLanguage, defaultLanguage: GlobalValueLanguage | undefined): GlobalPickerValue | null {
  const choices = [language, defaultLanguage].filter((choice): choice is GlobalValueLanguage => choice !== undefined);
  for (const choice of [...new Map(choices.map((item) => [item.code, item])).values()]) {
    const text = valueSummary(global.values[choice.code]);
    if (text) return { text, lang: choice.code, direction: choice.direction };
  }
  return null;
}

export function createGlobal(input: GlobalInput) {
  return api<{ data: Global }>('/globals', { method: 'POST', body: JSON.stringify(input) }).then((r) => r.data);
}

export function updateGlobal(id: string, input: GlobalInput) {
  return api<{ data: Global }>(`/globals/${encodeURIComponent(id)}`, { method: 'PUT', body: JSON.stringify(input) }).then((r) => r.data);
}

export function deleteGlobal(id: string) {
  return api<void>(`/globals/${encodeURIComponent(id)}`, { method: 'DELETE' });
}

const isRecord = (value: unknown): value is Record<string, unknown> => typeof value === 'object' && value !== null && !Array.isArray(value);
const isLink = (value: unknown): value is GlobalLink => isRecord(value) && typeof value.label === 'string' && typeof value.href === 'string';

export function valueSummary(value: unknown): string {
  if (typeof value === 'string') return value.replace(/\s+/g, ' ').trim();
  if (isLink(value)) return `${value.label} (${value.href})`;
  if (Array.isArray(value)) return value.filter(isLink).map((link) => link.label).join(', ');
  if (isRecord(value) && typeof value.src === 'string') return typeof value.alt === 'string' && value.alt ? value.alt : value.src;
  return '';
}

// Form text for one stored value: links one per line as "label | href".
export function valueToText(type: GlobalType, value: unknown): string {
  if (value === undefined || value === null) return '';
  if (type === 'text' || type === 'long_text') return typeof value === 'string' ? value : '';
  if (type === 'link') return isLink(value) ? `${value.label} | ${value.href}` : '';
  if (type === 'links') return Array.isArray(value) ? value.filter(isLink).map((l) => `${l.label} | ${l.href}`).join('\n') : '';
  if (type === 'image') return isRecord(value) && typeof value.src === 'string' ? `${value.src}${typeof value.alt === 'string' && value.alt ? ` | ${value.alt}` : ''}` : '';
  return '';
}

function splitPair(line: string): [string, string] {
  const at = line.lastIndexOf('|');
  if (at < 0) return [line.trim(), line.trim()];
  return [line.slice(0, at).trim(), line.slice(at + 1).trim()];
}

// The stored value for the form text; null clears the language's value.
export function textToValue(type: GlobalType, text: string): unknown {
  const trimmed = text.trim();
  if (!trimmed) return null;
  if (type === 'text' || type === 'long_text') return text;
  if (type === 'link') {
    const [label, href] = splitPair(trimmed);
    return { label, href };
  }
  if (type === 'links') {
    return trimmed
      .split('\n')
      .map((line) => line.trim())
      .filter(Boolean)
      .map((line) => {
        const [label, href] = splitPair(line);
        return { label, href };
      });
  }
  const at = trimmed.indexOf('|');
  return at < 0 ? { src: trimmed, alt: '' } : { src: trimmed.slice(0, at).trim(), alt: trimmed.slice(at + 1).trim() };
}

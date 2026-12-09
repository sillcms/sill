import { queryOptions } from '@tanstack/react-query';
import type { components } from '../../web/src/lib/api/admin-schema';
import { api } from './api';

export type AdminLanguage = components['schemas']['AdminLanguage'];

// Only roles with settings.manage may list languages; the others fall back to
// the languages seen on the screen's own rows.
export const languagesQuery = queryOptions({
  queryKey: ['languages'],
  queryFn: async ({ signal }) => (await api<{ data: AdminLanguage[] }>('/languages?limit=100', { signal })).data,
  staleTime: 5 * 60_000,
  retry: false,
});

export function languageList(languages: readonly AdminLanguage[] | undefined, seen: readonly string[]): string[] {
  return languages ? languages.map((l) => l.code) : [...new Set(seen)].sort();
}

export function defaultLanguage(languages: readonly AdminLanguage[] | undefined): string | undefined {
  return languages?.find((l) => l.is_default)?.code;
}

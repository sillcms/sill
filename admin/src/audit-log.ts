import { infiniteQueryOptions, queryOptions } from '@tanstack/react-query';
import type { components, operations } from '../../web/src/lib/api/admin-schema';
import { api, apiFile } from './api';
import { localMidnight } from './calendar';

export type AuditLogRow = components['schemas']['AuditLogRow'];
export type AuditLogPage = operations['listAuditLog']['responses'][200]['content']['application/json'];

export type AuditLogFilters = {
  user?: string | undefined;
  action?: string | undefined;
  kind?: string | undefined;
  item?: string | undefined;
  from?: string | undefined;
  to?: string | undefined;
};

export const AUDIT_LOG_PAGE_SIZE = 100;

export const auditKeys = {
  all: ['audit-log'] as const,
  lists: () => [...auditKeys.all, 'list'] as const,
  list: (filters: AuditLogFilters) => [...auditKeys.lists(), filters] as const,
  people: (q: string) => [...auditKeys.all, 'people', { q }] as const,
  peopleEmails: (wanted: readonly SameName[]) => [...auditKeys.all, 'people-emails', { wanted }] as const,
};

// The list shows times in the browser's time zone, so its days start at that
// zone's midnight. The API leaves out the end of the range, hence the day after.
export function auditLogParams({ user, action, kind, item, from, to }: AuditLogFilters): URLSearchParams {
  return new URLSearchParams({
    ...(user && { user }),
    ...(action && { action }),
    ...(kind && { kind }),
    ...(item && { item }),
    ...(from && { from: localMidnight(from) }),
    ...(to && { to: localMidnight(to, 1) }),
  });
}

export const auditLogPagesQuery = (filters: AuditLogFilters) =>
  infiniteQueryOptions({
    queryKey: auditKeys.list(filters),
    queryFn: ({ signal, pageParam }) => {
      const query = auditLogParams(filters);
      query.set('limit', String(AUDIT_LOG_PAGE_SIZE));
      if (pageParam) query.set('cursor', pageParam);
      return api<AuditLogPage>(`/audit-log?${query}`, { signal });
    },
    initialPageParam: '',
    // The last page has an empty cursor, which would ask for the first page again.
    getNextPageParam: (last) => last.next_cursor || undefined,
  });

export function exportAuditLog(filters: AuditLogFilters) {
  return apiFile(`/audit-log/export?${auditLogParams(filters)}`);
}

export type AuditPerson = Pick<components['schemas']['Person'], 'id' | 'name'> & { email?: string | undefined };
type AuditDirectoryRow = Pick<components['schemas']['Person'], 'id' | 'name'> | Pick<components['schemas']['DirectoryUser'], 'id' | 'name' | 'email'>;

async function fetchAuditPeople(q: string, limit: number, signal: AbortSignal, offset = 0): Promise<AuditPerson[]> {
  const params = new URLSearchParams({ limit: String(limit) });
  if (offset) params.set('offset', String(offset));
  if (q) params.set('q', q);
  const people = (await api<{ data: AuditDirectoryRow[] }>(`/users?${params}`, { signal })).data;
  return people.map((person): AuditPerson => {
    const out: AuditPerson = { id: person.id, name: person.name };
    if ('email' in person) out.email = person.email;
    return out;
  });
}

// The person filter uses the directory because it includes deactivated people,
// whose writes stay in the log. It is offered only to a reader who may open it.
export const auditPeopleQuery = (q: string) =>
  queryOptions({
    queryKey: auditKeys.people(q),
    queryFn: ({ signal }) => fetchAuditPeople(q, 8, signal),
  });

/** People who share a name and whose emails are missing. */
export interface SameName { name: string; ids: string[] }

const DIRECTORY_PAGE = 100;

async function findPeople({ name, ids }: SameName, signal: AbortSignal): Promise<AuditPerson[]> {
  const missing = new Set(ids);
  const found: AuditPerson[] = [];
  for (let offset = 0; missing.size > 0; offset += DIRECTORY_PAGE) {
    const page = await fetchAuditPeople(name, DIRECTORY_PAGE, signal, offset);
    for (const person of page) if (missing.delete(person.id)) found.push(person);
    if (page.length < DIRECTORY_PAGE) break;
  }
  return found;
}

export const auditPeopleEmailsQuery = (wanted: readonly SameName[]) =>
  queryOptions({
    queryKey: auditKeys.peopleEmails(wanted),
    queryFn: async ({ signal }) => (await Promise.all(wanted.map((same) => findPeople(same, signal)))).flat(),
  });

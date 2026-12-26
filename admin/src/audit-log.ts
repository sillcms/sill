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
  peopleEmails: (names: readonly string[]) => [...auditKeys.all, 'people-emails', { names }] as const,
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

async function fetchAuditPeople(q: string, limit: number, signal: AbortSignal): Promise<AuditPerson[]> {
  const params = new URLSearchParams({ limit: String(limit) });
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

export const auditPeopleEmailsQuery = (names: readonly string[]) =>
  queryOptions({
    queryKey: auditKeys.peopleEmails(names),
    queryFn: async ({ signal }) => {
      const groups = await Promise.all(names.map((name) => fetchAuditPeople(name, 100, signal)));
      return groups.flat();
    },
  });

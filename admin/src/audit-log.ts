import { infiniteQueryOptions, queryOptions } from '@tanstack/react-query';
import type { components, operations } from '../../web/src/lib/api/admin-schema';
import { api, apiFile } from './api';
import type { Person } from './users';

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
};

// The list shows times in the browser's time zone, so its days start at that
// zone's midnight. The API leaves out the end of the range, hence the day after.
export function auditLogParams({ user, action, kind, item, from, to }: AuditLogFilters): URLSearchParams {
  const midnight = (day: string, add = 0) => {
    const at = new Date(`${day}T00:00:00`);
    at.setDate(at.getDate() + add);
    return at.toISOString();
  };
  return new URLSearchParams({
    ...(user && { user }),
    ...(action && { action }),
    ...(kind && { kind }),
    ...(item && { item }),
    ...(from && { from: midnight(from) }),
    ...(to && { to: midnight(to, 1) }),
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

// The person filter uses the directory because it includes deactivated people,
// whose writes stay in the log. It is offered only to a reader who may open it.
export const auditPeopleQuery = (q: string) =>
  queryOptions({
    queryKey: auditKeys.people(q),
    queryFn: async ({ signal }) => {
      const params = new URLSearchParams({ limit: '8' });
      if (q) params.set('q', q);
      const people = (await api<{ data: Array<{ id: string; name: string }> }>(`/users?${params}`, { signal })).data;
      return people.map((person): Person => ({ id: person.id, name: person.name }));
    },
  });

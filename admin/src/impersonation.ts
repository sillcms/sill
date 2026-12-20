import { queryOptions } from '@tanstack/react-query';
import { z } from 'zod';
import type { components } from '../../web/src/lib/api/admin-schema';
import { api, type Profile } from './api';
import { can } from './capabilities';

export type Impersonation = components['schemas']['Impersonation'];

export const IMPERSONATIONS_PAGE_SIZE = 50;

export const impersonationKeys = {
  all: ['impersonations'] as const,
  list: (page: number) => [...impersonationKeys.all, 'list', { page }] as const,
};

export const impersonationsQuery = (page: number) =>
  queryOptions({
    queryKey: impersonationKeys.list(page),
    queryFn: async ({ signal }) => {
      const q = new URLSearchParams({
        limit: String(IMPERSONATIONS_PAGE_SIZE),
        offset: String((page - 1) * IMPERSONATIONS_PAGE_SIZE),
      });
      return (await api<{ data: Impersonation[] }>(`/impersonations?${q}`, { signal })).data;
    },
  });

// The API's limit on the reason, and nothing stricter.
export const ViewAsSchema = z.object({
  reason: z.string().trim().min(1, 'Enter why you are viewing as this user.').max(500, 'Keep the reason under 500 characters.'),
});
export type ViewAsValues = z.infer<typeof ViewAsSchema>;
export const viewAsFields = ['reason'] as const;

// The same rule the API applies: an administrator, not already viewing as
// someone, may view as any active user who is not an administrator.
export function canViewAs(
  me: Profile,
  user: { id: string; role: string; deactivated_at: string | null },
): boolean {
  return (
    me.role === 'administrator' &&
    can(me, 'users:manage') &&
    !me.impersonation &&
    user.id !== me.id &&
    user.role !== 'administrator' &&
    !user.deactivated_at
  );
}

export async function startImpersonation(userId: string, reason: string): Promise<Impersonation> {
  return (
    await api<{ data: Impersonation }>(`/users/${userId}/impersonate`, {
      method: 'POST',
      body: JSON.stringify({ reason }),
    })
  ).data;
}

export async function endImpersonation(): Promise<Impersonation> {
  return (await api<{ data: Impersonation }>('/impersonation', { method: 'DELETE' })).data;
}

const END_CAUSES: Record<string, string> = {
  exit: 'Exited',
  sign_out: 'Signed out',
  timeout: 'Timed out',
  target_disabled: 'User deactivated',
};

export function endCauseLabel(imp: Impersonation): string {
  if (imp.active) return 'Active';
  return END_CAUSES[imp.end_cause] ?? 'Ended';
}

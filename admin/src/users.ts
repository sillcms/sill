import { queryOptions } from '@tanstack/react-query';
import type { components } from '../../web/src/lib/api/admin-schema';
import { api } from './api';

export type Role = components['schemas']['Role'];
export type UserRow = components['schemas']['User'];
export type Person = Pick<components['schemas']['Person'], 'id' | 'name'>;
export type Token = components['schemas']['Token'];
export type CreatedToken = components['schemas']['CreatedToken'];

export const USERS_PAGE_SIZE = 50;

export const ROLES: Record<Role, { label: string; description: string }> = {
  administrator: { label: 'Administrator', description: 'Everything, including users, settings and webhooks.' },
  editor: { label: 'Editor', description: "Publishes and edits anyone's entries; manages media, menus, terms and redirects." },
  author: { label: 'Author', description: 'Writes, publishes and uploads media for their own entries.' },
  contributor: { label: 'Contributor', description: 'Writes drafts of their own entries; cannot publish.' },
};
export const ROLE_NAMES: readonly Role[] = ['administrator', 'editor', 'author', 'contributor'];

// Mirrors auth.RoleCapabilities: only administrators hold users:manage.
export function canManageUsers(role: string): boolean {
  return role === 'administrator';
}

export function roleChangeSummary(name: string, from: Role, to: Role): string {
  return `${name} goes from ${ROLES[from].label} to ${ROLES[to].label}. This signs them out of the admin at once.`;
}

export const userKeys = {
  all: ['users'] as const,
  lists: () => [...userKeys.all, 'list'] as const,
  list: (page: number) => [...userKeys.lists(), { page }] as const,
};

// People an entry can be given to: active users, matched by name.
export const peopleQuery = (q: string) =>
  queryOptions({
    queryKey: [...userKeys.all, 'people', { q }] as const,
    queryFn: async ({ signal }) => {
      const params = new URLSearchParams({ status: 'active', limit: '8' });
      if (q) params.set('q', q);
      return (await api<{ data: Person[] }>(`/users?${params}`, { signal })).data;
    },
  });

export const tokenKeys = {
  all: ['tokens'] as const,
  mine: () => [...tokenKeys.all, 'mine'] as const,
};

export const usersQuery = (page: number) =>
  queryOptions({
    queryKey: userKeys.list(page),
    queryFn: async ({ signal }) => {
      const q = new URLSearchParams({ limit: String(USERS_PAGE_SIZE), offset: String((page - 1) * USERS_PAGE_SIZE) });
      return (await api<{ data: UserRow[] }>(`/users?${q}`, { signal })).data;
    },
  });

export const myTokensQuery = queryOptions({
  queryKey: tokenKeys.mine(),
  queryFn: async ({ signal }) => (await api<{ data: Token[] }>('/tokens', { signal })).data,
});

export function setUserRole(id: string, role: Role) {
  return api<{ data: UserRow }>(`/users/${id}/role`, { method: 'PUT', body: JSON.stringify({ role }) }).then((r) => r.data);
}

export const EXPIRY_PRESETS = { '30': '30 days', '90': '90 days', '365': '1 year', never: 'Never' } as const;
export type ExpiryPreset = keyof typeof EXPIRY_PRESETS;

export function expiresAt(preset: ExpiryPreset, now: Date): string | undefined {
  if (preset === 'never') return undefined;
  return new Date(now.getTime() + Number(preset) * 24 * 60 * 60 * 1000).toISOString();
}

export function createToken(name: string, preset: ExpiryPreset, now = new Date()) {
  return api<{ data: CreatedToken }>('/tokens', {
    method: 'POST',
    body: JSON.stringify({ name, expires_at: expiresAt(preset, now) }),
  }).then((r) => r.data);
}

export function revokeToken(id: string) {
  return api<void>(`/tokens/${id}`, { method: 'DELETE' });
}

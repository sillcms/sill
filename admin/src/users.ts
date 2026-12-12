import { queryOptions } from '@tanstack/react-query';
import type { components } from '../../web/src/lib/api/admin-schema';
import { api } from './api';

export type Role = components['schemas']['Role'];
export type UserRow = components['schemas']['User'];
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

export type Invite = components['schemas']['Invite'];
export type IssuedInvite = components['schemas']['IssuedInvite'];
export type InviteInput = components['schemas']['InviteInput'];
export type InviteCounts = components['schemas']['InviteCounts'];
export type InviteDetails = components['schemas']['InviteDetails'];
export type InviteStatus = Invite['status'];

export const INVITES_PAGE_SIZE = 50;

export const INVITE_STATUS: Record<InviteStatus, { label: string; tone: 'info' | 'default' | 'ok' | 'err' }> = {
  pending: { label: 'Pending', tone: 'info' },
  expired: { label: 'Expired', tone: 'default' },
  used: { label: 'Used', tone: 'ok' },
  revoked: { label: 'Revoked', tone: 'err' },
};

export const INVITE_EXPIRY_DAYS = [1, 3, 7, 14, 30] as const;

export const inviteKeys = {
  all: ['invites'] as const,
  lists: () => [...inviteKeys.all, 'list'] as const,
  list: (page: number) => [...inviteKeys.lists(), { page }] as const,
  lookup: (token: string) => [...inviteKeys.all, 'lookup', token] as const,
};

export const invitesQuery = (page: number) =>
  queryOptions({
    queryKey: inviteKeys.list(page),
    queryFn: async ({ signal }) => {
      const q = new URLSearchParams({ limit: String(INVITES_PAGE_SIZE), offset: String((page - 1) * INVITES_PAGE_SIZE) });
      return api<{ data: Invite[]; total: number; counts: InviteCounts }>(`/invites?${q}`, { signal });
    },
  });

export function createInvite(input: InviteInput) {
  return api<{ data: IssuedInvite }>('/invites', { method: 'POST', body: JSON.stringify(input) }).then((r) => r.data);
}

export function resendInvite(id: string) {
  return api<{ data: Invite }>(`/invites/${id}/resend`, { method: 'POST' }).then((r) => r.data);
}

export function newInviteLink(id: string) {
  return api<{ data: IssuedInvite }>(`/invites/${id}/link`, { method: 'POST' }).then((r) => r.data);
}

export function revokeInvite(id: string) {
  return api<void>(`/invites/${id}`, { method: 'DELETE' });
}

export const inviteLookupQuery = (token: string) =>
  queryOptions({
    queryKey: inviteKeys.lookup(token),
    queryFn: async ({ signal }) =>
      (await api<{ data: InviteDetails }>('/invite/lookup', { method: 'POST', body: JSON.stringify({ token }), signal })).data,
    retry: false,
    staleTime: Infinity,
  });

export function acceptInvite(input: { token: string; name: string; password: string; language: string }) {
  return api<{ data: UserRow }>('/invite/accept', { method: 'POST', body: JSON.stringify(input) }).then((r) => r.data);
}

const DAY = 24 * 60 * 60 * 1000;

// "in 7 days" for a pending invite; rounding keeps a 7-day invite read as 7
// days for the whole first day.
export function expiresIn(expiresAt: string, now: Date): string {
  const ms = new Date(expiresAt).getTime() - now.getTime();
  if (ms <= 0) return 'expired';
  const days = Math.round(ms / DAY);
  if (days === 0) return 'today';
  return days === 1 ? 'in 1 day' : `in ${days} days`;
}

// What the accept page says for an invite the server answered 410 for.
export function inviteGoneMessage(state: unknown): string {
  switch (state) {
    case 'used':
      return 'This invite was already used';
    case 'revoked':
      return 'This invite was revoked';
    case 'expired':
      return 'This invite expired';
    default:
      return 'This invite can no longer be used';
  }
}

const COMMON_MAIL_DOMAINS = [
  'gmail.com',
  'googlemail.com',
  'outlook.com',
  'hotmail.com',
  'live.com',
  'yahoo.com',
  'icloud.com',
  'me.com',
  'aol.com',
  'proton.me',
  'protonmail.com',
  'gmx.com',
  'gmx.net',
  'mail.com',
  'yandex.com',
  'zoho.com',
];

// Edit distance counting a swap of two neighbouring letters as one edit, so
// gmial.com is one step from gmail.com.
function editDistance(a: string, b: string): number {
  const d = Array.from({ length: a.length + 1 }, (_, i) => Array.from({ length: b.length + 1 }, (_, j) => (i === 0 ? j : j === 0 ? i : 0)));
  for (let i = 1; i <= a.length; i++) {
    for (let j = 1; j <= b.length; j++) {
      const cost = a[i - 1] === b[j - 1] ? 0 : 1;
      let best = Math.min((d[i - 1]?.[j] ?? 0) + 1, (d[i]?.[j - 1] ?? 0) + 1, (d[i - 1]?.[j - 1] ?? 0) + cost);
      if (i > 1 && j > 1 && a[i - 1] === b[j - 2] && a[i - 2] === b[j - 1]) best = Math.min(best, (d[i - 2]?.[j - 2] ?? 0) + 1);
      const row = d[i];
      if (row) row[j] = best;
    }
  }
  return d[a.length]?.[b.length] ?? 0;
}

// The common mail domain the address's domain is one typo away from, or null.
export function suggestMailDomain(email: string): string | null {
  const at = email.lastIndexOf('@');
  if (at < 1) return null;
  const domain = email.slice(at + 1).trim().toLowerCase();
  if (domain.length < 4 || COMMON_MAIL_DOMAINS.includes(domain)) return null;
  return COMMON_MAIL_DOMAINS.find((known) => editDistance(domain, known) === 1) ?? null;
}

import { queryOptions } from '@tanstack/react-query';
import type { components, operations } from '../../web/src/lib/api/admin-schema';
import { ApiError, api } from './api';

export type Role = components['schemas']['Role'];
export type UserRow = components['schemas']['User'];
export type DirectoryUser = components['schemas']['DirectoryUser'];
export type Person = Pick<components['schemas']['Person'], 'id' | 'name'> & Partial<Pick<components['schemas']['Person'], 'role'>>;
export type Token = components['schemas']['Token'];
export type CreatedToken = components['schemas']['CreatedToken'];
export type OwnedToken = components['schemas']['OwnedToken'];
export type TokenAccess = components['schemas']['TokenAccess'];

export const USERS_PAGE_SIZE = 50;

export const ROLES: Record<Role, { label: string; description: string }> = {
  administrator: { label: 'Administrator', description: 'Everything, including users, settings and webhooks.' },
  editor: { label: 'Editor', description: "Publishes and edits anyone's entries; manages media, menus, terms and redirects." },
  author: { label: 'Author', description: 'Writes, publishes and uploads media for their own entries.' },
  contributor: { label: 'Contributor', description: 'Writes drafts of their own entries; cannot publish.' },
};
export const ROLE_NAMES: readonly Role[] = ['administrator', 'editor', 'author', 'contributor'];

// Whether a role's publishing can be switched, as the API validates it:
// contributors never publish, administrators always do, authors and editors
// can have it withdrawn. This describes the role being picked for someone else,
// not what the signed-in user may do (that is the session's capabilities).
const PUBLISHING: Record<Role, 'never' | 'always' | 'withdrawable'> = {
  administrator: 'always',
  editor: 'withdrawable',
  author: 'withdrawable',
  contributor: 'never',
};

export function publishingIsWithdrawable(role: Role): boolean {
  return PUBLISHING[role] === 'withdrawable';
}

export function publishingIsFixed(role: Role): boolean {
  return PUBLISHING[role] !== 'withdrawable';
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

export type UserListFilter = {
  q?: string | undefined;
  role?: Role | undefined;
  status?: 'active' | 'deactivated' | undefined;
  secondStep?: 'missing' | undefined;
};

export const directoryQuery = (page: number, filter: UserListFilter) =>
  queryOptions({
    queryKey: [...userKeys.lists(), 'directory', { page, ...filter }] as const,
    queryFn: async ({ signal }) => {
      const q = new URLSearchParams({ limit: String(USERS_PAGE_SIZE), offset: String((page - 1) * USERS_PAGE_SIZE) });
      if (filter.q) q.set('q', filter.q);
      if (filter.role) q.set('role', filter.role);
      if (filter.status) q.set('status', filter.status);
      if (filter.secondStep) q.set('second_step', filter.secondStep);
      return api<{ data: DirectoryUser[]; total: number }>(`/users?${q}`, { signal });
    },
  });

export function updateUser(id: string, change: { role?: Role; can_publish?: boolean }) {
  return api<{ data: DirectoryUser }>(`/users/${id}`, { method: 'PATCH', body: JSON.stringify(change) }).then((r) => r.data);
}

export function deactivateUser(id: string) {
  return api<{ data: DirectoryUser }>(`/users/${id}/deactivate`, { method: 'POST' }).then((r) => r.data);
}

export function reactivateUser(id: string) {
  return api<{ data: DirectoryUser }>(`/users/${id}/reactivate`, { method: 'POST' }).then((r) => r.data);
}

export function sendPasswordReset(id: string) {
  return api<void>(`/users/${id}/password-reset`, { method: 'POST' });
}

export function sendTwoFactorReminder(id: string) {
  return api<void>(`/users/${id}/two-factor-reminder`, { method: 'POST' });
}

// The password is the caller's own, not the one of the account.
export function resetTwoFactor(id: string, password: string) {
  return api<void>(`/users/${id}/two-factor`, { method: 'DELETE', body: JSON.stringify({ password }) });
}

export function deleteUser(id: string) {
  return api<void>(`/users/${id}`, { method: 'DELETE' });
}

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

export function createToken(name: string, preset: ExpiryPreset, now = new Date(), access: TokenAccess = 'read_write') {
  return api<{ data: CreatedToken }>('/tokens', {
    method: 'POST',
    body: JSON.stringify({ name, expires_at: expiresAt(preset, now), access }),
  }).then((r) => r.data);
}

export function renameToken(id: string, name: string) {
  return api<{ data: Token }>(`/tokens/${id}`, { method: 'PATCH', body: JSON.stringify({ name }) }).then((r) => r.data);
}

export function rotateToken(id: string) {
  return api<{ data: CreatedToken }>(`/tokens/${id}/rotate`, { method: 'POST' }).then((r) => r.data);
}

export function revokeToken(id: string) {
  return api<void>(`/tokens/${id}`, { method: 'DELETE' });
}

export const allTokensQuery = (page: number) =>
  queryOptions({
    queryKey: [...tokenKeys.all, 'everyone', { page }] as const,
    queryFn: async ({ signal }) => {
      const q = new URLSearchParams({ limit: String(USERS_PAGE_SIZE), offset: String((page - 1) * USERS_PAGE_SIZE) });
      return (await api<{ data: OwnedToken[] }>(`/users/tokens?${q}`, { signal })).data;
    },
  });

export function revokeAllUserTokens(userId: string) {
  return api<void>(`/users/${userId}/tokens`, { method: 'DELETE' });
}

export type Invite = components['schemas']['Invite'];
export type InviteList = operations['listInvites']['responses'][200]['content']['application/json'];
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
  pending: () => [...inviteKeys.lists(), 'pending'] as const,
  lookup: (token: string) => [...inviteKeys.all, 'lookup', token] as const,
};

export const invitesQuery = (page: number, status?: InviteStatus) =>
  queryOptions({
    queryKey: [...inviteKeys.list(page), { status }] as const,
    queryFn: async ({ signal }) => {
      const q = new URLSearchParams({ limit: String(INVITES_PAGE_SIZE), offset: String((page - 1) * INVITES_PAGE_SIZE) });
      if (status) q.set('status', status);
      return api<InviteList>(`/invites?${q}`, { signal });
    },
  });

type InviteListKey = readonly ['invites', 'list', { readonly page: number }, { readonly status: InviteStatus | undefined }];

export function keepInvitesWithinStatus(status: InviteStatus | undefined) {
  return (previous: InviteList | undefined, previousQuery: { queryKey: InviteListKey } | undefined) =>
    previousQuery?.queryKey[3].status === status ? previous : undefined;
}

// No cancellation signal here: StrictMode's development remount would abort
// the first read and start a second one. The read is bounded at 100 rows.
// https://tanstack.com/query/latest/docs/framework/react/guides/query-cancellation
export async function fetchPendingInvites(): Promise<{ data: Invite[]; counts: InviteCounts }> {
  const q = new URLSearchParams({ status: 'pending', limit: '100' });
  return api<{ data: Invite[]; counts: InviteCounts }>(`/invites?${q}`);
}

export const pendingInvitesQuery = queryOptions({
  queryKey: inviteKeys.pending(),
  queryFn: () => fetchPendingInvites(),
});

// Contributors cannot publish and administrators always can; the server
// rejects any other pairing, so the form follows the role.
export function publishingFor(role: Role, canPublish: boolean): boolean {
  if (publishingIsWithdrawable(role)) return canPublish;
  return PUBLISHING[role] === 'always';
}

// The resend endpoint only queues the mail job; delivery can still fail and
// shows later as the row's email status.
export function resendQueuedMessage(email: string): string {
  return `A new invite email to ${email} is queued. Check this tab if it fails to send.`;
}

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
    // An invite is used or revoked elsewhere, so a lookup is never reused
    // once the page unmounts.
    gcTime: 0,
  });

// A one-time token arrives in the URL fragment (#token=...). Once read, it comes
// out of the address bar so the live token stays out of history and history sync.
export function clearTokenFragment(win: {
  location: { pathname: string; search: string; hash: string };
  history: { state: unknown; replaceState: (state: unknown, unused: string, url?: string | URL | null) => void };
}) {
  if (!win.location.hash) return;
  win.history.replaceState(win.history.state, '', win.location.pathname + win.location.search);
}

export type InviteDeadEnd = { title: string; body: string; expired: boolean };

// The page an invitee sees instead of the form when the server says the link
// is replaced (404) or closed (410); null for errors the form shows itself.
// Only an expired invite can ask the inviter for a new one.
export function inviteDeadEnd(err: unknown): InviteDeadEnd | null {
  if (!(err instanceof ApiError)) return null;
  if (err.status === 410) {
    return {
      title: inviteGoneMessage(err.problem.state),
      body: 'Ask the administrator who invited you to send a new invite.',
      expired: err.problem.state === 'expired',
    };
  }
  if (err.status === 404) {
    return {
      title: 'This invite link is not valid',
      body: 'It may have been replaced by a newer link. Use the latest invite you received.',
      expired: false,
    };
  }
  return null;
}

// Tells the inviter of an expired invite that the invitee wants a new one.
export async function requestNewInvite(token: string): Promise<void> {
  await api<unknown>('/invite/request', { method: 'POST', body: JSON.stringify({ token }) });
}

// Starts single sign-on that accepts the invite and returns the provider URL
// to navigate to. The token goes in the body, never in a URL.
export function startInviteSSO(token: string): Promise<string> {
  return api<{ data: { url: string } }>('/invite/sso', { method: 'POST', body: JSON.stringify({ token }) }).then(
    (r) => r.data.url,
  );
}

export type AcceptInviteInput = operations['acceptInvite']['requestBody']['content']['application/json'];

export function acceptInvite(input: AcceptInviteInput) {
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

/// <reference types="bun" />
import { afterEach, describe, expect, test } from 'bun:test';
import { ApiError } from './api';
import { mustAt } from './test-utils';
import {
  acceptInvite,
  clearTokenFragment,
  fetchPendingInvites,
  inviteDeadEnd,
  inviteLookupQuery,
  publishingFor,
  resendQueuedMessage,
  canManageUsers,
  createInvite,
  createToken,
  expiresAt,
  expiresIn,
  inviteGoneMessage,
  ROLE_NAMES,
  roleChangeSummary,
  setUserRole,
  suggestMailDomain,
} from './users';

const realFetch = globalThis.fetch;
afterEach(() => {
  globalThis.fetch = realFetch;
});

function fakeFetch(body: unknown) {
  const calls: { url: string; method?: string | undefined; body: unknown }[] = [];
  const stub: typeof fetch = Object.assign(
    async (input: RequestInfo | URL, init?: RequestInit) => {
      calls.push({ url: String(input), method: init?.method, body: JSON.parse(String(init?.body)) });
      return new Response(JSON.stringify(body), { status: 200, headers: { 'Content-Type': 'application/json' } });
    },
    { preconnect: realFetch.preconnect },
  );
  globalThis.fetch = stub;
  return calls;
}

const now = new Date('2026-12-09T10:00:00Z');

describe('expiresAt', () => {
  test('a preset counts days from now', () => {
    expect(expiresAt('30', now)).toBe('2027-01-08T10:00:00.000Z');
    expect(expiresAt('365', now)).toBe('2027-12-09T10:00:00.000Z');
  });
  test('never sends no expiry', () => {
    expect(expiresAt('never', now)).toBeUndefined();
  });
});

describe('requests', () => {
  test('createToken posts the name and the preset expiry', async () => {
    const calls = fakeFetch({ data: { id: 't1', token: 'cms_x' } });
    await createToken('deploy script', '90', now);
    const call = mustAt(calls, 0);
    expect(call.url).toBe('/api/v1/admin/tokens');
    expect(call.method).toBe('POST');
    expect(call.body).toEqual({ name: 'deploy script', expires_at: '2027-03-09T10:00:00.000Z' });
  });
  test('createToken with no expiry leaves expires_at out', async () => {
    const calls = fakeFetch({ data: { id: 't1', token: 'cms_x' } });
    await createToken('ci', 'never', now);
    expect(mustAt(calls, 0).body).toEqual({ name: 'ci' });
  });
  test('setUserRole puts the role', async () => {
    const calls = fakeFetch({ data: { id: 'u1', role: 'editor' } });
    await setUserRole('u1', 'editor');
    const call = mustAt(calls, 0);
    expect(call.url).toBe('/api/v1/admin/users/u1/role');
    expect(call.method).toBe('PUT');
    expect(call.body).toEqual({ role: 'editor' });
  });
});

describe('invite requests', () => {
  test('createInvite posts the form with send_email', async () => {
    const calls = fakeFetch({ data: { id: 'i1', link: 'https://admin.example/accept-invite#token=x' } });
    const input = { email: 'new@example.test', role: 'editor' as const, can_publish: true, note: '', expires_in_days: 7, send_email: false };
    const invite = await createInvite(input);
    const call = mustAt(calls, 0);
    expect(call.url).toBe('/api/v1/admin/invites');
    expect(call.method).toBe('POST');
    expect(call.body).toEqual(input);
    expect(invite.link).toBe('https://admin.example/accept-invite#token=x');
  });
  test('acceptInvite leaves the language to the server when none is chosen (#400)', async () => {
    const calls = fakeFetch({ data: { id: 'u1' } });
    await acceptInvite({ token: 'abc', name: 'Noa', password: 'long enough secret' });
    expect(mustAt(calls, 0).body).toEqual({ token: 'abc', name: 'Noa', password: 'long enough secret' });
  });
  test('acceptInvite posts the token in the body', async () => {
    const calls = fakeFetch({ data: { id: 'u1' } });
    await acceptInvite({ token: 'abc', name: 'Noa', password: 'long enough secret', language: 'he' });
    const call = mustAt(calls, 0);
    expect(call.url).toBe('/api/v1/admin/invite/accept');
    expect(call.body).toEqual({ token: 'abc', name: 'Noa', password: 'long enough secret', language: 'he' });
  });
});

describe('suggestMailDomain', () => {
  test('suggests the common domain one typo away', () => {
    expect(suggestMailDomain('someone@gmial.com')).toBe('gmail.com');
    expect(suggestMailDomain('someone@gmail.co')).toBe('gmail.com');
    expect(suggestMailDomain('someone@hotmial.com')).toBe('hotmail.com');
    expect(suggestMailDomain('someone@GMIAL.COM')).toBe('gmail.com');
  });
  test('stays quiet for a known, distant or unfinished domain', () => {
    expect(suggestMailDomain('someone@gmail.com')).toBeNull();
    expect(suggestMailDomain('someone@example.test')).toBeNull();
    expect(suggestMailDomain('someone@gm')).toBeNull();
    expect(suggestMailDomain('someone')).toBeNull();
  });
});

describe('expiresIn', () => {
  test('counts whole days left', () => {
    expect(expiresIn('2026-12-16T10:00:00Z', now)).toBe('in 7 days');
    expect(expiresIn('2026-12-10T10:00:00Z', now)).toBe('in 1 day');
    expect(expiresIn('2026-12-09T12:00:00Z', now)).toBe('today');
    expect(expiresIn('2026-12-09T09:00:00Z', now)).toBe('expired');
  });
});

describe('inviteGoneMessage', () => {
  test('names the state the server sent', () => {
    expect(inviteGoneMessage('used')).toBe('This invite was already used');
    expect(inviteGoneMessage('revoked')).toBe('This invite was revoked');
    expect(inviteGoneMessage('expired')).toBe('This invite expired');
    expect(inviteGoneMessage(undefined)).toBe('This invite can no longer be used');
  });
});

describe('roleChangeSummary', () => {
  test('names the user, both roles and the sign-out', () => {
    expect(roleChangeSummary('Dana', 'administrator', 'author')).toBe(
      'Dana goes from Administrator to Author. This signs them out of the admin at once.',
    );
  });
});

// canManageUsers mirrors the server; this reads auth.RoleCapabilities so the
// test fails when a role gains or loses users:manage there.
describe('canManageUsers', () => {
  test('matches auth.RoleCapabilities', async () => {
    const src = await Bun.file(new URL('../../api/internal/auth/auth.go', import.meta.url)).text();
    for (const role of ROLE_NAMES) {
      const constName = `Role${role[0]?.toUpperCase()}${role.slice(1)}`;
      const block = new RegExp(`\\t${constName}: capabilitySet\\(([^)]*)\\)`).exec(src)?.[1];
      expect(block, `${constName} block in auth.go`).toBeDefined();
      expect(canManageUsers(role)).toBe(block?.includes('CapUsersManage') ?? false);
    }
  });
});

// Review of #400: fixes for the invite screens.
describe('publishingFor', () => {
  test('a contributor never publishes and an administrator always does', () => {
    expect(publishingFor('contributor', true)).toBe(false);
    expect(publishingFor('administrator', false)).toBe(true);
  });
  test('editors and authors keep the switch as it is', () => {
    expect(publishingFor('editor', false)).toBe(false);
    expect(publishingFor('author', true)).toBe(true);
  });
});

describe('fetchPendingInvites', () => {
  function pagedFetch(pages: { data: { id: string; status: string }[]; total: number; counts: { people: number; invites: number } }[]) {
    const urls: string[] = [];
    globalThis.fetch = Object.assign(
      async (input: RequestInfo | URL) => {
        urls.push(String(input));
        const body = pages[urls.length - 1] ?? { data: [], total: 0, counts: { people: 0, invites: 0 } };
        return new Response(JSON.stringify(body), { status: 200, headers: { 'Content-Type': 'application/json' } });
      },
      { preconnect: realFetch.preconnect },
    );
    return urls;
  }
  const rows = (n: number, status: string, from = 0) => Array.from({ length: n }, (_, i) => ({ id: `${status}-${from + i}`, status }));

  test('finds a pending invite behind 100 newer closed ones', async () => {
    const counts = { people: 1, invites: 1 };
    const urls = pagedFetch([
      { data: rows(100, 'used'), total: 101, counts },
      { data: rows(1, 'pending'), total: 101, counts },
    ]);
    const pending = await fetchPendingInvites();
    expect(pending.map((i) => i.id)).toEqual(['pending-0']);
    expect(urls).toEqual(['/api/v1/admin/invites?limit=100&offset=0', '/api/v1/admin/invites?limit=100&offset=100']);
  });
  test('returns all 151 pending invites', async () => {
    const counts = { people: 1, invites: 151 };
    pagedFetch([
      { data: rows(100, 'pending'), total: 151, counts },
      { data: rows(51, 'pending', 100), total: 151, counts },
    ]);
    expect(await fetchPendingInvites()).toHaveLength(151);
  });
  test('stops once every pending invite is in hand', async () => {
    const urls = pagedFetch([{ data: [...rows(1, 'pending'), ...rows(99, 'used')], total: 500, counts: { people: 1, invites: 1 } }]);
    expect(await fetchPendingInvites()).toHaveLength(1);
    expect(urls).toHaveLength(1);
  });
});

describe('inviteLookupQuery', () => {
  test('is not kept after the page unmounts, so Back shows the used or revoked state', () => {
    const q = inviteLookupQuery('abc');
    expect(q.gcTime).toBe(0);
    expect(q.staleTime).not.toBe(Number.POSITIVE_INFINITY);
  });
});

describe('clearTokenFragment', () => {
  function fakeWindow(href: string) {
    const url = new URL(href);
    const replaced: { state: unknown; url: string | URL | null | undefined }[] = [];
    return {
      replaced,
      win: {
        location: { pathname: url.pathname, search: url.search, hash: url.hash },
        history: {
          state: { key: 'k1' },
          replaceState: (state: unknown, _title: string, next?: string | URL | null) => {
            replaced.push({ state, url: next });
          },
        },
      },
    };
  }
  test('removes the token fragment from the address bar and keeps the history state', () => {
    const { win, replaced } = fakeWindow('https://admin.example/accept-invite?x=1#token=secret');
    clearTokenFragment(win);
    expect(replaced).toEqual([{ state: { key: 'k1' }, url: '/accept-invite?x=1' }]);
  });
  test('leaves an address with no fragment alone', () => {
    const { win, replaced } = fakeWindow('https://admin.example/accept-invite');
    clearTokenFragment(win);
    expect(replaced).toEqual([]);
  });
});

describe('inviteDeadEnd', () => {
  test('a replaced link reads as not valid, at lookup and at accept alike', () => {
    expect(inviteDeadEnd(new ApiError(404, 'not found'))?.title).toBe('This invite link is not valid');
  });
  test('a closed invite names its state', () => {
    expect(inviteDeadEnd(new ApiError(410, 'gone', undefined, [], { state: 'revoked' }))?.title).toBe('This invite was revoked');
  });
  test('a validation error stays on the form', () => {
    expect(inviteDeadEnd(new ApiError(422, 'invalid', 'password'))).toBeNull();
    expect(inviteDeadEnd(new Error('offline'))).toBeNull();
  });
});

describe('resendQueuedMessage', () => {
  test('says the email is queued, not delivered', () => {
    expect(resendQueuedMessage('a@example.test')).toBe('A new invite email to a@example.test is queued. Check this tab if it fails to send.');
  });
});

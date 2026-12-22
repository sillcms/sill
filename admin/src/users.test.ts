/// <reference types="bun" />
import { afterEach, describe, expect, test } from 'bun:test';
import { QueryClient } from '@tanstack/react-query';
import { ApiError } from './api';
import { capabilitiesFor } from './test-capabilities';
import { mustAt } from './test-utils';
import {
  acceptInvite,
  clearTokenFragment,
  fetchPendingInvites,
  inviteDeadEnd,
  inviteLookupQuery,
  invitesQuery,
  publishingFor,
  resendQueuedMessage,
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
    expect(call.body).toEqual({ name: 'deploy script', expires_at: '2027-03-09T10:00:00.000Z', access: 'read_write' });
  });
  test('createToken with no expiry leaves expires_at out', async () => {
    const calls = fakeFetch({ data: { id: 't1', token: 'cms_x' } });
    await createToken('ci', 'never', now);
    expect(mustAt(calls, 0).body).toEqual({ name: 'ci', access: 'read_write' });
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
  test('the invite list sends a chosen status', async () => {
    const urls: string[] = [];
    globalThis.fetch = Object.assign(
      async (input: RequestInfo | URL) => {
        urls.push(String(input));
        return Response.json({ data: [], total: 0, counts: { people: 0, invites: 0 } });
      },
      { preconnect: realFetch.preconnect },
    );
    await new QueryClient().query(invitesQuery(2, 'pending'));
    expect(urls).toEqual(['/api/v1/admin/invites?limit=50&offset=50&status=pending']);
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

// The fixtures every admin test uses for a role's capabilities must equal
// auth.RoleCapabilities, so this fails when a role gains or loses one there.
describe('capabilitiesFor', () => {
  test('matches auth.RoleCapabilities', async () => {
    const dir = new URL('../../api/internal/auth/', import.meta.url);
    const src = (await Bun.file(new URL('auth.go', dir)).text()) + (await Bun.file(new URL('preferences.go', dir)).text());
    const names = new Map<string, string>();
    for (const m of src.matchAll(/\t?(?:const )?(Cap\w+)\s+Capability\s*=\s*"([^"]+)"/g)) names.set(m[1] ?? '', m[2] ?? '');
    for (const role of ROLE_NAMES) {
      const constName = `Role${role[0]?.toUpperCase()}${role.slice(1)}`;
      const block = new RegExp(`\\t${constName}: capabilitySet\\(([^)]*)\\)`).exec(src)?.[1];
      expect(block, `${constName} block in auth.go`).toBeDefined();
      const want = [...(block ?? '').matchAll(/Cap\w+/g)].map((m) => names.get(m[0]) ?? `unknown ${m[0]}`).sort();
      expect(capabilitiesFor(role), role).toEqual(want);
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
  test('asks once for up to 100 pending invites', async () => {
    const urls: string[] = [];
    globalThis.fetch = Object.assign(
      async (input: RequestInfo | URL) => {
        urls.push(String(input));
        return new Response(JSON.stringify({ data: [{ id: 'pending-0', status: 'pending' }], total: 1, counts: { people: 1, invites: 1 } }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      },
      { preconnect: realFetch.preconnect },
    );

    const pending = await fetchPendingInvites();
    expect(pending.data.map((i) => i.id)).toEqual(['pending-0']);
    expect(pending.counts).toEqual({ people: 1, invites: 1 });
    expect(urls).toEqual(['/api/v1/admin/invites?status=pending&limit=100']);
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
  test('only an expired invite can ask for a new one', () => {
    expect(inviteDeadEnd(new ApiError(410, 'gone', undefined, [], { state: 'expired' }))?.expired).toBe(true);
    expect(inviteDeadEnd(new ApiError(410, 'gone', undefined, [], { state: 'used' }))?.expired).toBe(false);
    expect(inviteDeadEnd(new ApiError(404, 'not found'))?.expired).toBe(false);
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

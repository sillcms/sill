/// <reference types="bun" />
import { afterEach, describe, expect, test } from 'bun:test';
import { mustAt } from './test-utils';
import { canManageUsers, createToken, expiresAt, ROLE_NAMES, roleChangeSummary, setUserRole } from './users';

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

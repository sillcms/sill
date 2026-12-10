/// <reference types="bun" />
import { afterEach, describe, expect, test } from 'bun:test';
import { completeTwoFactorLogin, login, type TwoFactorChallenge } from './api';
import { CodeSchema, setupKey } from './auth';

const realFetch = globalThis.fetch;
afterEach(() => {
  globalThis.fetch = realFetch;
});

function fakeFetch(status: number, body: unknown) {
  const calls: { url: string; body: unknown }[] = [];
  globalThis.fetch = Object.assign(
    async (input: RequestInfo | URL, init?: RequestInit) => {
      calls.push({ url: String(input), body: JSON.parse(String(init?.body)) });
      return new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });
    },
    { preconnect: realFetch.preconnect },
  );
  return calls;
}

describe('login', () => {
  test('a 200 signs the user in', async () => {
    const user = { id: 'u1', email: 'a@example.com', name: 'A', role: 'admin' };
    fakeFetch(200, { data: user });
    expect(await login('a@example.com', 'pw')).toEqual({ user });
  });

  test('a 202 asks for the second step instead of treating the challenge as a user', async () => {
    const challenge: TwoFactorChallenge = { two_factor_required: true, setup_required: false };
    fakeFetch(202, { data: challenge });
    expect(await login('a@example.com', 'pw')).toEqual({ challenge });
  });
});

describe('completeTwoFactorLogin', () => {
  test('sends an authenticator code as code and a recovery code as recovery_code', async () => {
    const calls = fakeFetch(200, { data: { id: 'u1', email: 'a@example.com', name: 'A', role: 'admin' } });
    await completeTwoFactorLogin('123456', false);
    await completeTwoFactorLogin('abcdefghijkl', true);
    expect(calls.map((c) => [c.url, c.body])).toEqual([
      ['/api/v1/admin/session/two-factor', { code: '123456' }],
      ['/api/v1/admin/session/two-factor', { recovery_code: 'abcdefghijkl' }],
    ]);
  });
});

describe('CodeSchema', () => {
  test('wants six characters for a code and twelve for a recovery code', () => {
    expect(CodeSchema.safeParse({ code: ' 123456 ', recovery: false }).success).toBe(true);
    expect(CodeSchema.safeParse({ code: '12345', recovery: false }).success).toBe(false);
    expect(CodeSchema.safeParse({ code: '123456', recovery: true }).success).toBe(false);
    expect(CodeSchema.safeParse({ code: 'abcdefghijkl', recovery: true }).success).toBe(true);
  });
});

describe('setupKey', () => {
  test('reads the secret from the URI in groups of four', () => {
    expect(setupKey('otpauth://totp/Sill:a@example.com?secret=JBSWY3DPEHPK3PXP&issuer=Sill')).toBe('JBSW Y3DP EHPK 3PXP');
  });
  test('an unreadable URI gives no key', () => {
    expect(setupKey('not a uri')).toBe('');
  });
});

/// <reference types="bun" />
import { MutationObserver, QueryClient } from '@tanstack/react-query';
import { afterEach, describe, expect, test } from 'bun:test';
import { completeTwoFactorLogin, login, startTwoFactorEnrollment, type TwoFactorChallenge } from './api';
import { CodeSchema, enrollMutation, setupKey, signInExpired, verifyMutation } from './auth';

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
    expect(await login('a@example.com', 'pw', false)).toEqual({ user });
  });

  test('a 202 asks for the second step instead of treating the challenge as a user', async () => {
    const challenge: TwoFactorChallenge = { two_factor_required: true, setup_required: false, method: 'totp', can_trust_browser: true, can_use_recovery_code: true };
    fakeFetch(202, { data: challenge });
    expect(await login('a@example.com', 'pw', false)).toEqual({ challenge });
  });
});

describe('completeTwoFactorLogin', () => {
  test('sends an authenticator code as code and a recovery code as recovery_code', async () => {
    const calls = fakeFetch(200, { data: { id: 'u1', email: 'a@example.com', name: 'A', role: 'admin' } });
    await completeTwoFactorLogin('123456', false, true);
    await completeTwoFactorLogin('abcdefghijkl', true, false);
    expect(calls.map((c) => [c.url, c.body])).toEqual([
      ['/api/v1/admin/session/two-factor', { code: '123456', trust_browser: true }],
      ['/api/v1/admin/session/two-factor', { recovery_code: 'abcdefghijkl', trust_browser: false }],
    ]);
  });
});

describe('CodeSchema', () => {
  test('wants six characters for a code and twelve for a recovery code', () => {
    expect(CodeSchema.safeParse({ code: ' 123456 ', recovery: false, trustBrowser: false }).success).toBe(true);
    expect(CodeSchema.safeParse({ code: '12345', recovery: false, trustBrowser: false }).success).toBe(false);
    expect(CodeSchema.safeParse({ code: '123456', recovery: true, trustBrowser: false }).success).toBe(false);
    expect(CodeSchema.safeParse({ code: 'abcdefghijkl', recovery: true, trustBrowser: false }).success).toBe(true);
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

const tick = () => new Promise((resolve) => setTimeout(resolve, 5));
const cached = (client: QueryClient) => JSON.stringify(client.getMutationCache().getAll().map((m) => m.state));

describe('two-step mutations keep no secret in the mutation cache', () => {
  test('a recovery code is gone after success and after unmount', async () => {
    fakeFetch(200, { data: { id: 'u1', email: 'a@example.com', name: 'A', role: 'admin' } });
    const client = new QueryClient();
    const observer = new MutationObserver(client, verifyMutation);
    const unsubscribe = observer.subscribe(() => {});
    await observer.mutate({ code: 'abcdefghijkl', recovery: true, trustBrowser: false });
    expect(cached(client)).toContain('abcdefghijkl');
    // What the screen does on success, before it navigates away.
    observer.reset();
    await tick();
    expect(cached(client)).not.toContain('abcdefghijkl');

    await observer.mutate({ code: 'mnopqrstuvwx', recovery: true, trustBrowser: false });
    unsubscribe();
    await tick();
    expect(client.getMutationCache().getAll()).toHaveLength(0);
  });

  test('the password and recovery codes are gone after enrollment and after unmount', async () => {
    fakeFetch(200, { data: { uri: 'otpauth://totp/Sill?secret=JBSWY3DPEHPK3PXP', recovery_codes: ['rc-secret-01'] } });
    const client = new QueryClient();
    const observer = new MutationObserver(client, enrollMutation);
    const unsubscribe = observer.subscribe(() => {});
    await observer.mutate('hunter2-password');
    observer.reset();
    await tick();
    expect(cached(client)).not.toContain('hunter2-password');
    expect(cached(client)).not.toContain('rc-secret-01');

    await observer.mutate('hunter2-password');
    unsubscribe();
    await tick();
    expect(client.getMutationCache().getAll()).toHaveLength(0);
  });
});

describe('signInExpired', () => {
  const problem = (detail: string) => ({ type: 'about:blank', status: 401, detail, code: 'unauthorized' });

  test('a 401 for a missing or expired pending sign-in is expiry', async () => {
    fakeFetch(401, problem('unauthorized'));
    expect(signInExpired(await completeTwoFactorLogin('123456', false, false).catch((e: unknown) => e))).toBe(true);
    fakeFetch(401, problem('unauthorized'));
    expect(signInExpired(await startTwoFactorEnrollment({ password: 'pw' }).catch((e: unknown) => e))).toBe(true);
  });

  test('a wrong code or password is not expiry', async () => {
    fakeFetch(401, problem('invalid two-step verification code'));
    expect(signInExpired(await completeTwoFactorLogin('123456', false, false).catch((e: unknown) => e))).toBe(false);
    fakeFetch(401, problem('passkey challenge invalid, used or expired'));
    expect(signInExpired(await completeTwoFactorLogin('123456', false, false).catch((e: unknown) => e))).toBe(false);
    fakeFetch(401, problem('invalid password'));
    expect(signInExpired(await startTwoFactorEnrollment({ password: 'pw' }).catch((e: unknown) => e))).toBe(false);
  });

  test('other errors are not expiry', async () => {
    fakeFetch(429, { status: 429, detail: 'slow down', code: 'rate_limited' });
    expect(signInExpired(await completeTwoFactorLogin('123456', false, false).catch((e: unknown) => e))).toBe(false);
  });
});

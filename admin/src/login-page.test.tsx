/// <reference types="bun" />
import './test-dom';
import { afterEach, expect, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRouter, RouterProvider } from '@tanstack/react-router';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import type { TwoFactorChallenge } from './api';
import { routeTree } from './routeTree.gen';

const realFetch = globalThis.fetch;
let unmount: (() => Promise<void>) | undefined;
afterEach(async () => {
  await unmount?.();
  globalThis.fetch = realFetch;
  document.body.innerHTML = '';
});

const settle = () => act(async () => { await new Promise((resolve) => setTimeout(resolve, 60)); });

function type(selector: string, value: string) {
  const el = document.querySelector<HTMLInputElement>(selector);
  if (!el) throw new Error(`no ${selector}`);
  Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(el, value);
  el.dispatchEvent(new Event('input', { bubbles: true }));
}

async function openLogin(path = '/login?redirect=/media') {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const router = createRouter({
    routeTree,
    history: createMemoryHistory({ initialEntries: [path] }),
    context: { queryClient },
    origin: 'http://admin.test',
  });
  const root = createRoot(document.body.appendChild(document.createElement('div')));
  unmount = () => act(async () => root.unmount());
  await act(async () => {
    await router.load();
    root.render(
      <QueryClientProvider client={queryClient}>
        <RouterProvider router={router} />
      </QueryClientProvider>,
    );
  });
  await settle();
}

test('Keep me signed in is off until chosen, and goes with the password and single sign-on', async () => {
  const sent: unknown[] = [];
  globalThis.fetch = Object.assign(
    async (input: RequestInfo | URL, init?: RequestInit) => {
      if (String(input).endsWith('/session/oidc')) return Response.json({ data: { enabled: true, name: 'Acme' } });
      if (String(input).endsWith('/session/options')) return Response.json({ data: { allow_keep_signed_in: true } });
      if (init?.method === 'POST') sent.push(JSON.parse(String(init.body)));
      return Response.json({ detail: 'invalid email or password' }, { status: 401 });
    },
    { preconnect: realFetch.preconnect },
  );
  await openLogin();

  const checkbox = document.querySelector<HTMLElement>('[role="checkbox"]');
  const sso = () => new URL(document.querySelector('.auth-sso')?.getAttribute('href') ?? '', 'http://admin.test').searchParams;
  const submit = async () => {
    await act(async () => {
      type('#email', 'a@example.com');
      type('#password', 'pw');
      document.querySelector<HTMLButtonElement>('button[type="submit"]')?.click();
    });
    await settle();
  };
  expect(checkbox?.closest('label')?.textContent).toBe('Keep me signed in');
  expect(checkbox?.getAttribute('aria-checked')).toBe('false');
  expect(Object.fromEntries(sso())).toEqual({ redirect: '/media' });
  await submit();

  // Base UI toggles through its hidden checkbox in the test DOM.
  await act(async () => checkbox?.closest('label')?.querySelector('input')?.click());
  expect(Object.fromEntries(sso())).toEqual({ redirect: '/media', keep_signed_in: 'true' });
  await submit();
  expect(sent).toEqual([
    { email: 'a@example.com', password: 'pw', keep_signed_in: false },
    { email: 'a@example.com', password: 'pw', keep_signed_in: true },
  ]);
});

for (const [when, options] of [
  ['the session policy does not allow it', () => Response.json({ data: { allow_keep_signed_in: false } })],
  ['the server cannot say whether it is allowed', () => new Response(null, { status: 500 })],
] as const) {
  test(`Keep me signed in does not show when ${when}`, async () => {
    globalThis.fetch = Object.assign(
      async (input: RequestInfo | URL) => (String(input).endsWith('/session/options') ? options() : Response.json({ data: { enabled: false, name: '' } })),
      { preconnect: realFetch.preconnect },
    );
    await openLogin();
    expect(document.querySelector('#password')).not.toBeNull();
    expect(document.querySelector('[role="checkbox"]')).toBeNull();
  });
}

const challengeFor = (fields: Partial<TwoFactorChallenge>): TwoFactorChallenge => ({
  two_factor_required: true,
  setup_required: false,
  method: 'totp',
  can_trust_browser: true,
  ...fields,
});

// Answers the password with challenge and each later write with answers in turn,
// and returns what was sent after the password.
function fakeSignIn(challenge: TwoFactorChallenge, answers: (() => Response)[], allowKeep = true) {
  const sent: [string, unknown][] = [];
  globalThis.fetch = Object.assign(
    async (input: RequestInfo | URL, init?: RequestInit) => {
      const path = String(input).replace('/api/v1/admin', '');
      if (path === '/session/oidc') return Response.json({ data: { enabled: false, name: '' } });
      if (path === '/session/options') return Response.json({ data: { allow_keep_signed_in: allowKeep } });
      if (init?.method !== 'POST') return new Response(null, { status: 401 });
      if (path === '/session') return Response.json({ data: challenge }, { status: 202 });
      sent.push([path, init.body ? JSON.parse(String(init.body)) : null]);
      return answers.shift()?.() ?? new Response(null, { status: 500 });
    },
    { preconnect: realFetch.preconnect },
  );
  return sent;
}

const text = () => document.body.textContent ?? '';
const press = async (label: string) => {
  const button = [...document.querySelectorAll('button')].find((b) => b.textContent === label);
  if (!button) throw new Error(`no button ${label} in: ${text()}`);
  await act(async () => button.click());
  await settle();
};
const box = (label: string) => [...document.querySelectorAll('label')].find((l) => l.textContent === label);
const TRUST = "Don't ask again on this browser for 30 days";

async function enterPassword() {
  await act(async () => {
    type('#email', 'a@example.com');
    type('#password', 'pw');
  });
  await press('Sign in');
}

async function enterCode(code: string) {
  await act(async () => type('#code', code));
  await press('Verify');
}

const refused = (detail: string) => () => Response.json({ detail }, { status: 401 });

test('a code that no longer counts can lead to the passkey set-up', async () => {
  const sent = fakeSignIn(challengeFor({}), [
    () => Response.json({ data: { two_factor_required: true, setup_required: true, method: 'passkey', can_trust_browser: false } }, { status: 202 }),
  ]);
  await openLogin();
  await enterPassword();
  await enterCode('123456');
  expect(text()).toContain('Your role needs a second step to sign in: a passkey');
  expect(sent).toEqual([['/session/two-factor', { code: '123456', trust_browser: false }]]);
});

test('trusting the browser is off until chosen and goes with the code or the recovery code', async () => {
  const wrong = refused('invalid two-step verification code');
  const sent = fakeSignIn(challengeFor({}), [wrong, wrong, wrong]);
  await openLogin();
  await enterPassword();
  expect(box(TRUST)?.querySelector('[role="checkbox"]')?.getAttribute('aria-checked')).toBe('false');
  await enterCode('123456');
  await act(async () => box(TRUST)?.querySelector('input')?.click());
  await enterCode('234567');
  await press('Use a recovery code');
  await enterCode('abcdefghijkl');
  expect(sent).toEqual([
    ['/session/two-factor', { code: '123456', trust_browser: false }],
    ['/session/two-factor', { code: '234567', trust_browser: true }],
    ['/session/two-factor', { recovery_code: 'abcdefghijkl', trust_browser: true }],
  ]);
});

test('the second step does not offer trust when the server does not', async () => {
  fakeSignIn(challengeFor({ can_trust_browser: false }), []);
  await openLogin();
  await enterPassword();
  expect(document.querySelector('#code')).not.toBeNull();
  expect(box(TRUST)).toBeUndefined();
});

const bytes = (value: string) => new TextEncoder().encode(value).buffer;
const assertionOptions = () => Response.json({ data: { publicKey: { challenge: 'YXNr', rpId: 'localhost', userVerification: 'required' } } });
const creationOptions = () =>
  Response.json({
    data: {
      publicKey: {
        challenge: 'YXNr',
        rp: { id: 'localhost', name: 'Sill' },
        user: { id: 'dTE', name: 'a@example.com', displayName: 'A' },
        pubKeyCredParams: [{ type: 'public-key', alg: -7 }],
      },
    },
  });

// The test DOM has no WebAuthn, so this puts a device in its place.
function fakePasskeys() {
  class PublicKeyCredential {
    id = 'aWQ';
    type = 'public-key';
    rawId = bytes('id');
    response: unknown;
    constructor(response: unknown) {
      this.response = response;
    }
  }
  class AuthenticatorAssertionResponse {
    authenticatorData = bytes('data');
    clientDataJSON = bytes('client');
    signature = bytes('sig');
    userHandle = bytes('u1');
  }
  class AuthenticatorAttestationResponse {
    attestationObject = bytes('object');
    clientDataJSON = bytes('client');
  }
  const had = Object.getOwnPropertyDescriptor(navigator, 'credentials');
  const asked: unknown[] = [];
  const names = { PublicKeyCredential, AuthenticatorAssertionResponse, AuthenticatorAttestationResponse };
  Object.assign(globalThis, names);
  Object.assign(window, names);
  Object.defineProperty(navigator, 'credentials', {
    configurable: true,
    value: {
      get: async (options: unknown) => {
        asked.push(options);
        return new PublicKeyCredential(new AuthenticatorAssertionResponse());
      },
      create: async () => new PublicKeyCredential(new AuthenticatorAttestationResponse()),
    },
  });
  return {
    asked,
    restore: () => {
      for (const name of Object.keys(names)) {
        Reflect.deleteProperty(globalThis, name);
        Reflect.deleteProperty(window, name);
      }
      if (had) Object.defineProperty(navigator, 'credentials', had);
      else Reflect.deleteProperty(navigator, 'credentials');
    },
  };
}

const assertion = {
  id: 'aWQ',
  rawId: 'aWQ',
  type: 'public-key',
  response: { authenticatorData: 'ZGF0YQ', clientDataJSON: 'Y2xpZW50', signature: 'c2ln', userHandle: 'dTE' },
};

test('a passkey is the second step for someone whose method it is', async () => {
  const device = fakePasskeys();
  try {
    const sent = fakeSignIn(challengeFor({ method: 'passkey' }), [assertionOptions, refused('passkey verification failed')]);
    await openLogin();
    await act(async () => box('Keep me signed in')?.querySelector('input')?.click());
    await enterPassword();
    expect(document.querySelector('#code')).toBeNull();
    await act(async () => box(TRUST)?.querySelector('input')?.click());
    await press('Use your passkey');
    expect(sent).toEqual([
      ['/session/passkey/begin', null],
      ['/session/passkey/finish', { ...assertion, second_step: true, keep_signed_in: true, trust_browser: true }],
    ]);
    expect(device.asked).toEqual([{ publicKey: { challenge: bytes('ask'), rpId: 'localhost', userVerification: 'required' } }]);
    expect(text()).toContain('That passkey did not work. Try again.');
    await press('Use a recovery code');
    expect(document.querySelector('#code')).not.toBeNull();
  } finally {
    device.restore();
  }
});

test('the Keep me signed in choice on the passkey screen goes with a recovery code', async () => {
  const device = fakePasskeys();
  try {
    const sent = fakeSignIn(challengeFor({}), [refused('invalid two-step verification code')]);
    await openLogin('/login?sso=two_factor_passkey');
    await settle();
    await act(async () => box('Keep me signed in')?.querySelector('input')?.click());
    await press('Use a recovery code');
    expect(box('Keep me signed in')).toBeDefined();
    await enterCode('abcdefghijkl');
    expect(sent.at(-1)).toEqual(['/session/two-factor', { recovery_code: 'abcdefghijkl', trust_browser: false, keep_signed_in: true }]);
  } finally {
    device.restore();
  }
});

test('single sign-on asks for the passkey, offers no trust and lets the person stay signed in', async () => {
  const device = fakePasskeys();
  try {
    const sent = fakeSignIn(challengeFor({}), [assertionOptions, refused('passkey verification failed')]);
    await openLogin('/login?sso=two_factor_passkey');
    expect(box(TRUST)).toBeUndefined();
    await act(async () => box('Keep me signed in')?.querySelector('input')?.click());
    await press('Use your passkey');
    expect(sent.at(-1)).toEqual(['/session/passkey/finish', { ...assertion, second_step: true, keep_signed_in: true, trust_browser: false }]);
  } finally {
    device.restore();
  }
});

test('the passkey step after single sign-on offers no Keep me signed in when the site does not allow it', async () => {
  const device = fakePasskeys();
  try {
    fakeSignIn(challengeFor({}), [], false);
    await openLogin('/login?sso=two_factor_passkey');
    expect(text()).toContain('Use your passkey');
    expect(document.querySelector('[role="checkbox"]')).toBeNull();
  } finally {
    device.restore();
  }
});

for (const [how, path, account] of [
  ['the password', '/login', 'a@example.com'],
  ['single sign-on', '/login?sso=two_factor_passkey', 'the account you chose at single sign-on'],
] as const) {
  test(`a passkey of another account after ${how} says which one is needed`, async () => {
    const device = fakePasskeys();
    try {
      fakeSignIn(challengeFor({ method: 'passkey' }), [assertionOptions, refused('this passkey belongs to another account')]);
      await openLogin(path);
      if (path === '/login') await enterPassword();
      await press('Use your passkey');
      expect(document.querySelector('[role="alert"]')?.textContent).toBe(`That passkey belongs to another account. Use the passkey of ${account}.`);
    } finally {
      device.restore();
    }
  });
}

test('a passkey after the sign-in ended goes back to the password', async () => {
  const device = fakePasskeys();
  try {
    fakeSignIn(challengeFor({ method: 'passkey' }), [assertionOptions, refused('unauthorized')]);
    await openLogin();
    await enterPassword();
    await press('Use your passkey');
    expect(text()).toContain('Your sign-in timed out. Enter your password again.');
    expect(document.querySelector('#password')).not.toBeNull();
  } finally {
    device.restore();
  }
});

test('someone who has to set up a passkey adds one and signs in with it', async () => {
  const device = fakePasskeys();
  try {
    const sent = fakeSignIn(challengeFor({ method: 'passkey', setup_required: true, can_trust_browser: false }), [
      creationOptions,
      () => Response.json({ data: { id: 'c1' } }, { status: 201 }),
      assertionOptions,
      refused('passkey verification failed'),
    ]);
    await openLogin();
    await enterPassword();
    expect(text()).not.toContain('Start setup');
    await press('Add a passkey');
    expect(text()).toContain('Your passkey is saved.');
    await press('Use your passkey');
    expect(sent).toEqual([
      ['/security/passkeys/register/begin', { password: 'pw' }],
      [
        '/security/passkeys/register/finish',
        {
          name: '',
          credential: { id: 'aWQ', rawId: 'aWQ', type: 'public-key', response: { attestationObject: 'b2JqZWN0', clientDataJSON: 'Y2xpZW50' } },
        },
      ],
      ['/session/passkey/begin', null],
      ['/session/passkey/finish', { ...assertion, second_step: true, keep_signed_in: false, trust_browser: false }],
    ]);
  } finally {
    device.restore();
  }
});

test('a browser without passkeys says so', async () => {
  fakeSignIn(challengeFor({ method: 'passkey' }), []);
  await openLogin();
  await enterPassword();
  expect(text()).toContain('This browser does not support passkeys.');
  expect(text()).toContain('Use a recovery code');
});

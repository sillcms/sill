/// <reference types="bun" />
import './test-dom';
import { afterEach, expect, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from '@tanstack/react-router';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { type ConnectedAccount, connectedAccountsQuery, passkeysQuery, type TwoFactorStatus, twoFactorStatusQuery } from './account-security';
import { type Profile, sessionQuery } from './api';
import { Route as AccountSecurityRoute } from './routes/_app/account/security';
import { type OIDCProvider, ssoProviderQuery } from './sso';
import { capabilitiesFor, editsOwnPublished } from './test-capabilities';
import { assertion, assertionOptions, creationOptions, fakePasskeys } from './test-passkeys';

const realFetch = globalThis.fetch;
let unmount: (() => Promise<void>) | undefined;
afterEach(async () => {
  await unmount?.();
  globalThis.fetch = realFetch;
  document.body.innerHTML = '';
});

const settle = () => act(async () => { await new Promise((resolve) => setTimeout(resolve, 60)); });

const profile: Profile = {
  id: 'u1',
  email: 'a@example.com',
  name: 'Admin',
  role: 'administrator',
  created_at: '2026-01-01T00:00:00Z',
  updated_at: '2026-01-01T00:00:00Z',
  display_name: '',
  time_zone: '',
  theme: 'system',
  avatar_media_id: null,
  avatar_url: null,
  email_managed_by: null,
  password_change_due: false,
  password_age_days: null,
  can_publish: true,
  capabilities: capabilitiesFor('administrator'),
  edits_own_published: editsOwnPublished('administrator'),
};

const status: TwoFactorStatus = {
  enabled: true,
  required: false,
  recovery_codes_remaining: 10,
  allowed_methods: ['totp', 'passkey'],
  allow_trusted_browsers: true,
};

async function openSecurity(
  path = '/account/security',
  accounts: ConnectedAccount[] = [],
  provider: OIDCProvider = { enabled: false, name: '', providers: [] },
) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  client.setQueryData(sessionQuery.queryKey, profile);
  client.setQueryData(twoFactorStatusQuery.queryKey, status);
  client.setQueryData(passkeysQuery.queryKey, []);
  client.setQueryData(connectedAccountsQuery.queryKey, accounts);
  client.setQueryData(ssoProviderQuery.queryKey, provider);
  const component = AccountSecurityRoute.options.component;
  if (!component) throw new Error('the account security route has no component');
  const root = createRootRoute();
  const page = createRoute({ getParentRoute: () => root, path: '/account/security', component });
  const router = createRouter({
    routeTree: root.addChildren([page]),
    history: createMemoryHistory({ initialEntries: [path] }),
    context: { queryClient: client },
  });
  const host = document.body.appendChild(document.createElement('div'));
  const rootView = createRoot(host);
  unmount = () => act(async () => rootView.unmount());
  await act(async () => {
    await router.load();
    rootView.render(
      <QueryClientProvider client={client}>
        <RouterProvider router={router} />
      </QueryClientProvider>,
    );
  });
  await settle();
}

function type(selector: string, value: string) {
  const el = document.querySelector<HTMLInputElement>(selector);
  if (!el) throw new Error(`no ${selector}`);
  Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(el, value);
  el.dispatchEvent(new Event('input', { bubbles: true }));
}

const press = async (label: string) => {
  const button = [...document.querySelectorAll('button')].find((b) => b.textContent === label);
  if (!button) throw new Error(`no button ${label} in: ${document.body.textContent}`);
  await act(async () => button.click());
  await settle();
};

const trustedAnswer = () => Response.json({ detail: 'enter a current authenticator code or use a passkey' }, { status: 401 });
const codesAnswer = () => Response.json({ data: { recovery_codes: ['new-code'] } });

function fakeRecoveryCodes(answers: (() => Response)[]) {
  const sent: [string, unknown][] = [];
  globalThis.fetch = Object.assign(
    async (input: RequestInfo | URL, init?: RequestInit) => {
      const path = String(input).replace('/api/v1/admin', '');
      if (init?.method === 'POST' || init?.method === 'DELETE') sent.push([path, init.body ? JSON.parse(String(init.body)) : null]);
      if (path === '/security/two-factor/recovery-codes') return answers.shift()?.() ?? new Response(null, { status: 500 });
      if (path === '/session/passkey/begin') return assertionOptions();
      if (path === '/security/two-factor') return Response.json({ data: status });
      if (path === '/security/passkeys') return Response.json({ data: [] });
      if (path.startsWith('/security/trusted-browsers')) return Response.json({ data: [] });
      return new Response(null, { status: 404 });
    },
    { preconnect: realFetch.preconnect },
  );
  return sent;
}

test('a trusted-browser session adds the second proof to the password', async () => {
  const sent = fakeRecoveryCodes([trustedAnswer, codesAnswer]);
  await openSecurity();
  await press('Generate new recovery codes');
  await act(async () => type('input[type="password"]', 'pw'));
  await press('Continue');
  expect(sent).toEqual([['/security/two-factor/recovery-codes', { password: 'pw' }]]);
  expect(document.body.textContent).toContain('This browser skipped the second step at sign-in.');
  await act(async () => type('input[inputmode="numeric"]', '123456'));
  await press('Continue');
  expect(sent.at(-1)).toEqual(['/security/two-factor/recovery-codes', { password: 'pw', code: '123456' }]);
  expect(document.body.textContent).toContain('new-code');
});


test('the second proof can be a passkey', async () => {
  const device = fakePasskeys();
  try {
    const sent = fakeRecoveryCodes([trustedAnswer, codesAnswer]);
    await openSecurity();
    await press('Generate new recovery codes');
    await act(async () => type('input[type="password"]', 'pw'));
    await press('Continue');
    await press('Use a passkey instead');
    await press('Use a passkey');
    expect(sent).toEqual([
      ['/security/two-factor/recovery-codes', { password: 'pw' }],
      ['/session/passkey/begin', null],
      ['/security/two-factor/recovery-codes', { password: 'pw', passkey: assertion }],
    ]);
    expect(document.body.textContent).toContain('new-code');
  } finally {
    device.restore();
  }
});

test('a passkey that answers after the dialog was cancelled changes nothing', async () => {
  const device = fakePasskeys();
  try {
    let answer: (() => void) | undefined;
    const get = navigator.credentials.get.bind(navigator.credentials);
    navigator.credentials.get = async (options) => {
      await new Promise<void>((resolve) => { answer = resolve; });
      return get(options);
    };
    const sent = fakeRecoveryCodes([trustedAnswer, codesAnswer]);
    await openSecurity();
    await press('Generate new recovery codes');
    await act(async () => type('input[type="password"]', 'pw'));
    await press('Continue');
    await press('Use a passkey instead');
    await press('Use a passkey');
    if (!answer) throw new Error('the passkey prompt did not start');
    const late = answer;
    await press('Cancel');
    await act(async () => late());
    await settle();
    expect(sent.filter(([path]) => path === '/security/two-factor/recovery-codes')).toHaveLength(1);
  } finally {
    device.restore();
  }
});

test('cancelling Add a passkey keeps a late answer of the server from opening the prompt', async () => {
  const device = fakePasskeys();
  try {
    let created = 0;
    const create = navigator.credentials.create.bind(navigator.credentials);
    navigator.credentials.create = async (options) => {
      created++;
      return create(options);
    };
    fakeRecoveryCodes([]);
    const answered = globalThis.fetch;
    let answer: (() => void) | undefined;
    globalThis.fetch = Object.assign(
      async (input: RequestInfo | URL, init?: RequestInit) => {
        if (!String(input).endsWith('/register/begin')) return answered(input, init);
        await new Promise<void>((resolve) => { answer = resolve; });
        return creationOptions();
      },
      { preconnect: realFetch.preconnect },
    );
    await openSecurity();
    await press('Add a passkey');
    await act(async () => type('input[type="password"]', 'pw'));
    await press('Continue');
    if (!answer) throw new Error('the registration did not start');
    const late = answer;
    await press('Cancel');
    await act(async () => late());
    await settle();
    expect(created).toBe(0);
  } finally {
    device.restore();
  }
});



test('a callback refusal is a plain message on the security page', async () => {
  fakeRecoveryCodes([]);
  await openSecurity('/account/security?identity=already_connected');
  expect(document.body.textContent).toContain('That provider account belongs to someone else. Nothing was connected.');
  expect(document.body.textContent).not.toContain('subject');
});

test('a refused disconnect shows the server reason and keeps the account listed', async () => {
  const account: ConnectedAccount = {
    id: 'oidc-1',
    provider: 'Google',
    provider_key: 'main',
    email: 'ada@example.test',
    connected_at: '2026-01-03T12:00:00Z',
    current: true,
  };
  const sent: [string, unknown][] = [];
  globalThis.fetch = Object.assign(
    async (input: RequestInfo | URL, init?: RequestInit) => {
      const path = String(input).replace('/api/v1/admin', '');
      if (init?.method === 'POST' || init?.method === 'DELETE') sent.push([path, init.body ? JSON.parse(String(init.body)) : null]);
      if (path === `/session/identities/${account.id}`) {
        return Response.json({ detail: 'this would leave no way to sign in' }, { status: 409 });
      }
      if (path === '/session/identities') return Response.json({ data: [account] });
      if (path === '/session/oidc') return Response.json({ data: { enabled: true, name: 'Google', providers: [{ key: 'main', name: 'Google' }] } });
      if (path === '/security/two-factor') return Response.json({ data: status });
      if (path === '/security/passkeys') return Response.json({ data: [] });
      if (path.startsWith('/security/trusted-browsers')) return Response.json({ data: [] });
      return new Response(null, { status: 404 });
    },
    { preconnect: realFetch.preconnect },
  );
  await openSecurity('/account/security', [account], { enabled: true, name: 'Google', providers: [{ key: 'main', name: 'Google' }] });
  await press('Disconnect');
  expect(document.body.textContent).toContain('Disconnect Google?');
  expect(document.body.textContent).not.toContain('authenticator code');
  await act(async () => type('input[type="password"]', 'pw'));
  await press('Continue');
  expect(sent).toEqual([[`/session/identities/${account.id}`, { password: 'pw' }]]);
  expect(document.body.textContent).toContain('this would leave no way to sign in');
  expect(document.body.textContent).toContain('ada@example.test');
});

test('the consent link opens the same proof from Account security', async () => {
  const sent: [string, unknown][] = [];
  let trustedAnswered = false;
  globalThis.fetch = Object.assign(
    async (input: RequestInfo | URL, init?: RequestInit) => {
      const path = String(input).replace('/api/v1/admin', '');
      if (path === '/session/proof') {
        sent.push([path, init?.body ? JSON.parse(String(init.body)) : null]);
        if (!trustedAnswered) {
          trustedAnswered = true;
          return trustedAnswer();
        }
        return new Response(null, { status: 204 });
      }
      if (path === '/security/two-factor') return Response.json({ data: status });
      if (path === '/security/passkeys') return Response.json({ data: [] });
      if (path.startsWith('/security/trusted-browsers')) return Response.json({ data: [] });
      return new Response(null, { status: 404 });
    },
    { preconnect: realFetch.preconnect },
  );
  await openSecurity('/account/security?proof=second-step');
  expect(document.body.textContent).toContain('Confirm it\'s you before allowing an app');
  await press("Confirm it's you");
  await act(async () => type('input[type="password"]', 'pw'));
  await press('Continue');
  await act(async () => type('input[inputmode="numeric"]', '123456'));
  await press('Continue');
  expect(sent).toEqual([
    ['/session/proof', { password: 'pw' }],
    ['/session/proof', { password: 'pw', code: '123456' }],
  ]);
  expect(document.body.textContent).not.toContain('Confirm it\'s you before allowing an app');
});

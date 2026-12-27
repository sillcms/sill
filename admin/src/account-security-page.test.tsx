/// <reference types="bun" />
import { expect, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from '@tanstack/react-router';
import { renderToStaticMarkup } from 'react-dom/server';
import {
  type ConnectedAccount,
  connectedAccountsQuery,
  type Passkey,
  passkeysQuery,
  type TrustedBrowser,
  trustedBrowsersQuery,
  type TwoFactorStatus,
  twoFactorStatusQuery,
} from './account-security';
import { type Profile, sessionQuery } from './api';
import { formatDate } from './format';
import { Route as AccountSecurityRoute } from './routes/_app/account/security';
import { type OIDCProvider, ssoProviderQuery } from './sso';
import { capabilitiesFor, editsOwnPublished } from './test-capabilities';

const bothMethods = { allowed_methods: ['totp', 'passkey'], allow_trusted_browsers: false } satisfies Partial<TwoFactorStatus>;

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

async function renderPage(
  status: TwoFactorStatus,
  passkeys: Passkey[],
  browsers: TrustedBrowser[] = [],
  me = profile,
  accounts: ConnectedAccount[] = [],
  provider: OIDCProvider = { enabled: false, name: '', providers: [] },
): Promise<string> {
  const client = new QueryClient();
  client.setQueryData(sessionQuery.queryKey, me);
  client.setQueryData(trustedBrowsersQuery.queryKey, browsers);
  client.setQueryData(twoFactorStatusQuery.queryKey, status);
  client.setQueryData(passkeysQuery.queryKey, passkeys);
  client.setQueryData(connectedAccountsQuery.queryKey, accounts);
  client.setQueryData(ssoProviderQuery.queryKey, provider);
  const component = AccountSecurityRoute.options.component;
  if (!component) throw new Error('the account security route has no component');
  const root = createRootRoute();
  const page = createRoute({ getParentRoute: () => root, path: '/account/security', component });
  const router = createRouter({
    routeTree: root.addChildren([page]),
    history: createMemoryHistory({ initialEntries: ['/account/security'] }),
    isServer: true,
    origin: 'http://admin.test',
  });
  await router.load();
  return renderToStaticMarkup(
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
    </QueryClientProvider>,
  );
}

test('a new user sees two-step verification off and no passkeys', async () => {
  const html = await renderPage({ enabled: false, required: false, recovery_codes_remaining: 0, ...bothMethods }, []);
  expect(html).toContain('Account security');
  expect(html).toContain('Authenticator app');
  expect(html).toContain('Off');
  expect(html).toContain('Turn on');
  expect(html).toContain('No passkeys yet.');
});

test('a required two-step user does not get a turn-off control', async () => {
  const html = await renderPage({ enabled: true, required: true, recovery_codes_remaining: 10, ...bothMethods }, []);
  expect(html).toContain('On');
  expect(html).toContain('Required by your role');
  expect(html).toContain('Recovery codes left');
  expect(html).not.toContain('Turn off');
});

test('an optional two-step user gets a turn-off control', async () => {
  const html = await renderPage({ enabled: true, required: false, recovery_codes_remaining: 10, ...bothMethods }, []);
  expect(html).toContain('Turn off');
});

test('passkeys are listed by name', async () => {
  const html = await renderPage({ enabled: false, required: false, recovery_codes_remaining: 0, ...bothMethods }, [
    {
      id: 'c1',
      name: 'Laptop',
      created_at: '2026-01-02T00:00:00Z',
      last_used_at: null,
      backup_eligible: true,
      backup_state: false,
      transports: ['internal'],
    },
  ]);
  expect(html).toContain('Laptop');
  expect(html).toContain('Rename');
  expect(html).toContain('Remove');
});

const laptop: TrustedBrowser = {
  id: 'b1',
  current: true,
  device: 'Firefox on macOS',
  created_at: '2026-12-01T10:00:00Z',
  last_used_at: '2026-12-09T10:00:00Z',
  expires_at: '2026-12-31T10:00:00Z',
};

test('trusted browsers are listed with when they were added and used, and can be removed', async () => {
  const status: TwoFactorStatus = { enabled: true, required: false, recovery_codes_remaining: 10, ...bothMethods, allow_trusted_browsers: true };
  const html = await renderPage(status, [], [laptop, { ...laptop, id: 'b2', current: false, device: 'Safari on iOS', last_used_at: null }]);
  expect(html).toContain('Trusted browsers');
  expect(html).toContain('Firefox on macOS');
  expect(html.match(/This browser</g)).toHaveLength(1);
  expect(html).toContain(formatDate(laptop.created_at));
  expect(html).toContain(formatDate('2026-12-09T10:00:00Z'));
  expect(html).toContain('Not yet');
  expect(html).toContain(`Remove Safari on iOS, added ${formatDate(laptop.created_at)}`);
  expect(html).toContain('Remove all');
});

test('trusted browsers stay away when the site does not allow them or someone views as this user', async () => {
  const status: TwoFactorStatus = { enabled: true, required: false, recovery_codes_remaining: 10, ...bothMethods };
  expect(await renderPage(status, [], [laptop])).not.toContain('Trusted browsers');
  const viewedAs: Profile = {
    ...profile,
    impersonation: {
      id: 'i1',
      administrator_id: 'u2',
      administrator_name: 'Boss',
      target_id: 'u1',
      target_name: 'Admin',
      reason: 'Help',
      started_at: '2026-12-01T09:00:00Z',
      expires_at: '2026-12-01T10:00:00Z',
      ended_at: null,
      end_cause: '',
      active: true,
    },
  };
  expect(await renderPage({ ...status, allow_trusted_browsers: true }, [], [laptop], viewedAs)).not.toContain('Trusted browsers');
});


test('Account security shows the password change date only for the person themselves', async () => {
  const status: TwoFactorStatus = { enabled: false, required: false, recovery_codes_remaining: 0, ...bothMethods };
  const withPassword: Profile = { ...profile, password_changed_at: '2026-01-02T15:04:05Z' };
  const html = await renderPage(status, [], [], withPassword);
  expect(html).toContain('Password last changed');
  expect(html).toContain(formatDate('2026-01-02T15:04:05Z'));
  expect(await renderPage(status, [], [], profile)).not.toContain('Password last changed');
  const viewedAs: Profile = { ...withPassword, impersonation: {
    id: 'i1', administrator_id: 'u2', administrator_name: 'Boss', target_id: 'u1', target_name: 'Admin', reason: 'Help',
    started_at: '2026-12-01T09:00:00Z', expires_at: '2026-12-01T10:00:00Z', ended_at: null, end_cause: '', active: true,
  } };
  expect(await renderPage(status, [], [], viewedAs)).not.toContain('Password last changed');
});


const googleAccount: ConnectedAccount = {
  id: 'oidc-1',
  provider: 'Google',
  provider_key: 'main',
  email: 'ada@example.test',
  connected_at: '2026-01-03T12:00:00Z',
  current: true,
};

test('connected accounts stay hidden with no provider and nothing connected', async () => {
  const html = await renderPage({ enabled: false, required: false, recovery_codes_remaining: 0, ...bothMethods }, []);
  expect(html).not.toContain('Connected accounts');
});

test('the section offers connect when a provider is configured but none is connected', async () => {
  const html = await renderPage({ enabled: false, required: false, recovery_codes_remaining: 0, ...bothMethods }, [], [], profile, [], {
    enabled: true,
    name: 'Google',
    providers: [{ key: 'main', name: 'Google' }],
  });
  expect(html).toContain('Connected accounts');
  expect(html).toContain('No connected accounts.');
  expect(html).toContain('Connect Google');
});

test('each unconnected provider offers a connect button', async () => {
  const html = await renderPage({ enabled: false, required: false, recovery_codes_remaining: 0, ...bothMethods }, [], [], profile, [googleAccount], {
    enabled: true,
    name: 'Google',
    providers: [
      { key: 'main', name: 'Google' },
      { key: 'team', name: 'Okta' },
    ],
  });
  expect(html).not.toContain('Connect Google');
  expect(html).toContain('Connect Okta');
});

test('one connected account lists only its safe fields', async () => {
  const html = await renderPage({ enabled: false, required: false, recovery_codes_remaining: 0, ...bothMethods }, [], [], profile, [googleAccount], {
    enabled: true,
    name: 'Google',
    providers: [{ key: 'main', name: 'Google' }],
  });
  expect(html).toContain('Google');
  expect(html).toContain('ada@example.test');
  expect(html).toContain(formatDate(googleAccount.connected_at));
  expect(html).toContain('Configured now');
  expect(html).toContain('Disconnect');
  expect(html).not.toContain('Connect Google');
  expect(html).not.toContain('subject');
});



test('a connected GitHub account shows its username where an email is shown', async () => {
  const github: ConnectedAccount = {
    id: 'github-1',
    provider: 'GitHub',
    provider_key: 'github',
    email: '',
    username: 'octocat',
    connected_at: '2026-01-03T12:00:00Z',
    current: true,
  };
  const html = await renderPage({ enabled: false, required: false, recovery_codes_remaining: 0, ...bothMethods }, [], [], profile, [github], {
    enabled: true,
    name: '',
    providers: [{ key: 'github', name: 'GitHub' }],
  });
  expect(html).toContain('GitHub');
  expect(html).toContain('octocat');
  expect(html).toContain('Disconnect GitHub account octocat');
  expect(html).not.toContain('Connect GitHub');
});

test('an account of a removed provider stays visible when no provider is configured', async () => {
  const old = { ...googleAccount, provider: 'https://idp.example.test', current: false };
  const html = await renderPage({ enabled: false, required: false, recovery_codes_remaining: 0, ...bothMethods }, [], [], profile, [old]);
  expect(html).toContain('Connected accounts');
  expect(html).toContain('https://idp.example.test');
  expect(html).not.toContain('>Connect ');
});

test('a method that does not count says so and offers no way to turn it on', async () => {
  const off = { enabled: false, required: true, recovery_codes_remaining: 0, allow_trusted_browsers: false };
  const passkeyOnly = await renderPage({ ...off, allowed_methods: ['passkey'] }, []);
  expect(passkeyOnly).toContain('does not count an authenticator app');
  expect(passkeyOnly).not.toContain('Turn on');
  expect(passkeyOnly).not.toContain('does not count as a second step');
  const appOnly = await renderPage({ ...off, allowed_methods: ['totp'] }, []);
  expect(appOnly).toContain('does not count as a second step');
  expect(appOnly).toContain('Turn on');
});

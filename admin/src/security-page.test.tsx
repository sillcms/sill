/// <reference types="bun" />
import { expect, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from '@tanstack/react-router';
import { renderToStaticMarkup } from 'react-dom/server';
import { type Profile, sessionQuery } from './api';
import { Route as SecurityRoute } from './routes/_app/security';
import { type OIDCSettings, ssoPolicyQuery } from './sso';
import { capabilitiesFor } from './test-capabilities';

const NOTE = 'These rules let nobody start signing in with Google on their own.';

async function renderPage(policy: Partial<OIDCSettings>, capabilities = capabilitiesFor('administrator')): Promise<string> {
  const client = new QueryClient();
  const me: Profile = {
    id: 'admin',
    email: 'ada@example.test',
    name: 'Ada',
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
    capabilities,
    edits_own_published: true,
  };
  client.setQueryData(sessionQuery.queryKey, me);
  client.setQueryData(ssoPolicyQuery.queryKey, {
    provider: 'Google',
    users: 0,
    providers: [{ key: 'main', name: 'Google', users: 0 }],
    allowed_domains: [],
    default_role: 'contributor',
    invite_only: true,
    link_verified_email: false,
    updated_at: '2026-01-01T00:00:00Z',
    ...policy,
  });
  const component = SecurityRoute.options.component;
  if (!component) throw new Error('the security route has no component');
  const root = createRootRoute();
  const page = createRoute({ getParentRoute: () => root, path: '/security', component });
  const router = createRouter({
    routeTree: root.addChildren([page]),
    history: createMemoryHistory({ initialEntries: ['/security'] }),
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

test('the default rules say that nobody can start using single sign-on', async () => {
  expect(await renderPage({})).toContain(NOTE);
});

test('the note goes once the rules let someone in, or while no provider is set', async () => {
  expect(await renderPage({ invite_only: false })).not.toContain(NOTE);
  expect(await renderPage({ link_verified_email: true })).not.toContain(NOTE);
  expect(await renderPage({ provider: '', providers: [] })).not.toContain('These rules let nobody');
});



test('the security page lists every provider with its connected user count', async () => {
  const html = await renderPage({
    providers: [
      { key: 'main', name: 'Google', users: 3 },
      { key: 'team', name: 'Okta', users: 2 },
    ],
  });
  expect(html).toContain('Google');
  expect(html).toContain('3 connected users');
  expect(html).toContain('Okta');
  expect(html).toContain('2 connected users');
});

test('the security page links to the audit log', async () => {
  const html = await renderPage({});
  expect(html).toContain('Open audit log');
  expect(html).toContain('href="/settings/audit-log"');
  const without = await renderPage({}, capabilitiesFor('administrator').filter((name) => name !== 'audit:read'));
  expect(without).toContain(NOTE);
  expect(without).not.toContain('Open audit log');
});

test('the security page describes GitHub without a main OpenID Connect provider', async () => {
  const html = await renderPage({
    provider: '',
    providers: [{ key: 'github', name: 'GitHub', users: 1 }],
  });
  expect(html).toContain('GitHub');
  expect(html).toContain('1 connected user');
  expect(html).toContain('GitHub signs in only an account connected on Account security.');
  expect(html).not.toContain('No provider is configured');
});

test('the security page leaves the main-provider rules out when no main provider is configured', async () => {
  const html = await renderPage({
    provider: '',
    providers: [{ key: 'github', name: 'GitHub', users: 1 }],
  });
  expect(html).toContain('GitHub');
  expect(html).toContain('1 connected user');
  expect(html).not.toContain('Allowed email domains');
  expect(html).not.toContain('Invite only:');
  expect(html).not.toContain('Role for new accounts');
  expect(html).not.toContain('Connect existing accounts by verified email');
  expect(html).not.toContain('>Save</button>');
});

test('the security page keeps the main-provider rules while no provider is configured', async () => {
  const html = await renderPage({ provider: '', providers: [] });
  expect(html).toContain('No provider is configured');
  expect(html).toContain('Allowed email domains');
  expect(html).toContain('Invite only:');
  expect(html).toContain('Role for new accounts');
  expect(html).toContain('Connect existing accounts by verified email');
  expect(html).toContain('>Save</button>');
});

test('the page links to the guide for secure sign-in on the docs site, for administrators only', async () => {
  const link =
    '<a href="https://sill-docs-4am.pages.dev/guides/secure-the-admin/" target="_blank" rel="noreferrer">Guide: secure sign-in';
  expect(await renderPage({})).toContain(link);
  expect(await renderPage({}, capabilitiesFor('editor'))).not.toContain('Guide: secure sign-in');
});

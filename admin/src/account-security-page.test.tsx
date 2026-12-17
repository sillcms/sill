/// <reference types="bun" />
import { expect, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from '@tanstack/react-router';
import { renderToStaticMarkup } from 'react-dom/server';
import { type Passkey, passkeysQuery, type TwoFactorStatus, twoFactorStatusQuery } from './account-security';
import { Route as AccountSecurityRoute } from './routes/_app/account/security';

async function renderPage(status: TwoFactorStatus, passkeys: Passkey[]): Promise<string> {
  const client = new QueryClient();
  client.setQueryData(twoFactorStatusQuery.queryKey, status);
  client.setQueryData(passkeysQuery.queryKey, passkeys);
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
  const html = await renderPage({ enabled: false, required: false, recovery_codes_remaining: 0 }, []);
  expect(html).toContain('Account security');
  expect(html).toContain('Authenticator app');
  expect(html).toContain('Off');
  expect(html).toContain('Turn on');
  expect(html).toContain('No passkeys yet.');
});

test('a required two-step user does not get a turn-off control', async () => {
  const html = await renderPage({ enabled: true, required: true, recovery_codes_remaining: 10 }, []);
  expect(html).toContain('On');
  expect(html).toContain('Required by your role');
  expect(html).toContain('Recovery codes left');
  expect(html).not.toContain('Turn off');
});

test('an optional two-step user gets a turn-off control', async () => {
  const html = await renderPage({ enabled: true, required: false, recovery_codes_remaining: 10 }, []);
  expect(html).toContain('Turn off');
});

test('passkeys are listed by name', async () => {
  const html = await renderPage({ enabled: false, required: false, recovery_codes_remaining: 0 }, [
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

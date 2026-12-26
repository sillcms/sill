/// <reference types="bun" />
import { capabilitiesFor, editsOwnPublished, roleList } from './test-capabilities';
import './test-dom';
import { afterEach, expect, spyOn, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from '@tanstack/react-router';
import { renderToStaticMarkup } from 'react-dom/server';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import type { Profile } from './api';
import { impersonationsQuery } from './impersonation';
import { sessionQuery } from './api';
import { createQueryClient } from './query-client';
import { toastManager } from './toast';
import { type DirectoryUser, directoryQuery, type Invite, inviteKeys, invitesQuery, pendingInvitesQuery } from './users';
import { Route as UsersRoute } from './routes/_app/users';

const realFetch = globalThis.fetch;
afterEach(() => {
  globalThis.fetch = realFetch;
  document.body.innerHTML = '';
});

function profile(role: Profile['role']): Profile {
  return {
    id: 'u1',
    email: 'a@example.com',
    name: 'Admin',
    role,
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
    capabilities: capabilitiesFor(role),
    edits_own_published: editsOwnPublished(role),
  };
}

function invite(n: number, status: Invite['status'] = 'pending'): Invite {
  return {
    id: `invite-${n}`,
    email: `person${n}@example.org`,
    role: 'author',
    can_publish: true,
    note: '',
    invited_by: 'u1',
    invited_by_name: 'Admin',
    status,
    email_status: 'sent',
    sent_at: '2026-12-01T10:00:00Z',
    expires_at: '2027-01-01T10:00:00Z',
    used_at: null,
    revoked_at: null,
    created_at: '2026-12-01T10:00:00Z',
  };
}

async function renderUsers(start: string, pendingRows: number, pendingTotal: number, emptyInviteStatus?: Invite['status'], people: DirectoryUser[] = []): Promise<string> {
  const client = new QueryClient();
  client.setQueryData(sessionQuery.queryKey, profile('administrator'));
  client.setQueryData(directoryQuery(1, { q: undefined, role: undefined, status: undefined }).queryKey, { data: people, total: people.length });
  client.setQueryData(pendingInvitesQuery.queryKey, {
    data: Array.from({ length: pendingRows }, (_, i) => invite(i)),
    counts: { people: 0, invites: pendingTotal },
  });
  client.setQueryData(invitesQuery(1).queryKey, { data: [], total: 0, counts: { people: 0, invites: pendingTotal } });
  client.setQueryData(invitesQuery(1, 'pending').queryKey, {
    data: Array.from({ length: Math.min(pendingRows, 50) }, (_, i) => invite(i)),
    total: pendingTotal,
    counts: { people: 0, invites: pendingTotal },
  });
  if (emptyInviteStatus) {
    client.setQueryData(invitesQuery(1, emptyInviteStatus).queryKey, { data: [], total: 0, counts: { people: 0, invites: pendingTotal } });
  }
  client.setQueryData(impersonationsQuery(1).queryKey, []);
  const component = UsersRoute.options.component;
  if (!component) throw new Error('the users route has no component');
  const root = createRootRoute();
  const app = createRoute({ getParentRoute: () => root, id: '_app' });
  const page = createRoute({ getParentRoute: () => app, path: '/users', component });
  const router = createRouter({
    routeTree: root.addChildren([app.addChildren([page])]),
    history: createMemoryHistory({ initialEntries: [start] }),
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

test('with over 100 pending invites People says how many it shows and links to pending Invites', async () => {
  const html = await renderUsers('/users?tab=people&page=1', 100, 130);
  expect(html).toContain('Showing 100 of 130 pending invites.');
  expect(html).toContain('href="/users?tab=invites&amp;page=1&amp;inviteStatus=pending"');
  expect(html).toContain('Open the filtered Invites tab');
});

test('with 100 or fewer pending invites People shows no overflow note', async () => {
  const html = await renderUsers('/users?tab=people&page=1', 100, 100);
  expect(html).not.toContain('Showing 100 of 100 pending invites');
  expect(html).not.toContain('Open the filtered Invites tab');
});

test('the filtered Invites tab keeps the pending filter visible', async () => {
  const html = await renderUsers('/users?tab=invites&page=1&inviteStatus=pending', 100, 130);
  const control = html.slice(html.indexOf('Filter invites by status'), html.indexOf('Filter invites by status') + 1000);
  expect(control).toContain('<span>Pending</span>');
  expect(control).toContain('value="pending"');
});

test('a filtered Invites tab with no rows names that filter', async () => {
  const html = await renderUsers('/users?tab=invites&page=1&inviteStatus=revoked', 0, 130, 'revoked');
  expect(html).toContain('No revoked invites.');
  expect(html).not.toContain('No invites yet.');
});

function person(id: string, name: string, unreadable: boolean, secondStep = unreadable): DirectoryUser {
  return {
    id,
    email: `${name.toLowerCase()}@example.org`,
    name,
    role: 'editor',
    created_at: '2026-01-01T00:00:00Z',
    updated_at: '2026-01-01T00:00:00Z',
    can_publish: true,
    can_edit_entries: true,
    deactivated_at: null,
    last_active_at: null,
    has_second_step: secondStep,
    two_factor_unreadable: unreadable,
    email_mark: null,
  };
}

test('People says whose address gets no notifications, and links to its mark', async () => {
  const marked = await renderUsers('/users?tab=people&page=1', 0, 0, undefined, [
    { ...person('u2', 'Bea', false), email: 'bea@example.com', email_mark: 'returned' }, { ...person('u3', 'Cem', false), email_mark: 'spam' }, person('u4', 'Dia', false),
  ]);
  expect(marked).toContain('Mail came back');
  expect(marked).toContain('Marked mail as spam');
  expect(marked).toContain('href="/integrations/email?view=failures&amp;address=bea%40example.com"');
  expect(marked.split('href="/integrations/email?view=failures').length).toBe(3);
});

test('People marks who needs a two-step reset, and gives your own row a menu only then', async () => {
  const broken = await renderUsers('/users?tab=people&page=1', 0, 0, undefined, [person('u1', 'Admin', true), person('u2', 'Bea', false)]);
  expect(broken.split('Two-step codes stopped working').length).toBe(2);
  expect(broken).toContain('aria-label="Actions for Admin"');
  const working = await renderUsers('/users?tab=people&page=1', 0, 0, undefined, [person('u1', 'Admin', false)]);
  expect(working).not.toContain('Two-step codes stopped working');
  expect(working).not.toContain('aria-label="Actions for Admin"');
});

async function settle(check: () => boolean, what: string) {
  for (let i = 0; i < 100; i++) {
    await act(async () => new Promise((resolve) => setTimeout(resolve, 1)));
    if (check()) return;
  }
  throw new Error(`timed out waiting for ${what}`);
}

test('your own row offers only the two-step reset, which says what the next sign-in asks for', async () => {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
  client.setQueryData(sessionQuery.queryKey, profile('administrator'));
  client.setQueryData(directoryQuery(1, { q: undefined, role: undefined, status: undefined }).queryKey, {
    data: [person('u1', 'Admin', true), person('u2', 'Bea', true)],
    total: 2,
  });
  client.setQueryData(pendingInvitesQuery.queryKey, { data: [], counts: { people: 2, invites: 0 } });
  client.setQueryData(impersonationsQuery(1).queryKey, []);
  const calls: { url: string; method: string; body: string }[] = [];
  const refusal = Promise.withResolvers<void>();
  globalThis.fetch = Object.assign(
    async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      const method = init?.method ?? 'GET';
      const body = init && typeof init.body === 'string' ? init.body : '';
      if (method === 'DELETE' && url.endsWith('/api/v1/admin/users/u1/two-factor')) {
        calls.push({ url, method, body });
        if (calls.length === 1) await refusal.promise;
        if (calls.length === 1) return new Response(JSON.stringify({ detail: 'invalid password' }), { status: 401 });
        return new Response(null, { status: 204 });
      }
      return new Promise<Response>(() => {});
    },
    { preconnect: realFetch.preconnect },
  );
  const component = UsersRoute.options.component;
  if (!component) throw new Error('the users route has no component');
  const root = createRootRoute();
  const app = createRoute({ getParentRoute: () => root, id: '_app' });
  const page = createRoute({ getParentRoute: () => app, path: '/users', component });
  const router = createRouter({
    routeTree: root.addChildren([app.addChildren([page])]),
    history: createMemoryHistory({ initialEntries: ['/users?tab=people&page=1'] }),
    origin: 'http://admin.test',
  });
  const host = document.createElement('div');
  document.body.append(host);
  const mounted = createRoot(host);
  const click = async (selector: string) => {
    const target = document.querySelector<HTMLElement>(selector);
    if (!target) throw new Error(`${selector} is not rendered`);
    await act(async () => target.click());
  };
  const actions = () => [...document.querySelectorAll('[role="menuitem"]')].map((item) => item.textContent);
  const button = (text: string) => [...document.querySelectorAll('button')].find((b) => b.textContent === text);
  const menuItem = (text: string) => [...document.querySelectorAll<HTMLElement>('[role="menuitem"]')].find((item) => item.textContent === text);
  try {
    await act(async () => {
      mounted.render(
        <QueryClientProvider client={client}>
          <RouterProvider router={router} />
        </QueryClientProvider>,
      );
    });
    await act(async () => router.load());

    await click('button[aria-label="Actions for Bea"]');
    await settle(() => actions().length > 0, "another person's menu");
    expect(actions()).toContain('Deactivate…');
    expect(actions()).toContain('Delete user…');
    await act(async () => menuItem('Reset two-step verification…')?.click());
    await settle(() => document.querySelector('[role="alertdialog"]') !== null, "another person's reset confirmation");
    expect(document.querySelector('[role="alertdialog"] input[type="password"]')).not.toBeNull();
    await act(async () => button('Cancel')?.click());
    await settle(() => document.querySelector('[role="alertdialog"]') === null, "another person's reset confirmation to close");

    await click('button[aria-label="Actions for Admin"]');
    await settle(() => actions().length > 0, 'your own menu');
    expect(actions()).toEqual(['Reset two-step verification…']);

    await click('[role="menuitem"]');
    await settle(() => document.querySelector('[role="alertdialog"]') !== null, 'the confirmation');
    const confirmation = document.querySelector('[role="alertdialog"]')?.textContent;
    expect(confirmation).toContain('your next sign-in needs only your password');
    expect(confirmation).toContain('If your role requires two-step verification, you must set it up again before you get in.');
    const password = document.querySelector<HTMLInputElement>('[role="alertdialog"] input[type="password"]');
    expect(password).not.toBeNull();
    if (!password) throw new Error('the reset confirmation asks for no password');
    const type = (text: string) =>
      act(async () => {
        Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(password, text);
        password.dispatchEvent(new Event('input', { bubbles: true }));
      });
    await type('wrong horse');
    await act(async () => button('Reset')?.click());
    await settle(() => calls.length > 0, 'the reset request');
    await settle(() => password.readOnly, 'the password field to lock while the reset is sent');
    refusal.resolve();
    await settle(
      () => document.querySelector('[role="alertdialog"]')?.textContent?.includes('Wrong password') ?? false,
      'the wrong-password error',
    );
    expect(document.querySelector('[role="alertdialog"]')).not.toBeNull();
    await settle(() => client.getMutationCache().getAll().length === 0, 'the refused password to leave the mutation cache');
    expect(password.readOnly).toBe(false);
    await type('correct horse');
    await act(async () => button('Reset')?.click());
    await settle(() => calls.length > 1, 'the retried reset request');
    expect(calls).toEqual([
      { url: '/api/v1/admin/users/u1/two-factor', method: 'DELETE', body: '{"password":"wrong horse"}' },
      { url: '/api/v1/admin/users/u1/two-factor', method: 'DELETE', body: '{"password":"correct horse"}' },
    ]);
    await settle(() => document.querySelector('[role="alertdialog"]') === null, 'the confirmation to close');
    await settle(() => client.getMutationCache().getAll().length === 0, 'the accepted password to leave the mutation cache');
  } finally {
    await act(async () => mounted.unmount());
    host.remove();
    client.clear();
  }
});

// Opens /users for an administrator and answers its writes with respond.
async function mountPeople(search: string, people: DirectoryUser[], respond: (body: string) => Response | Promise<Response>) {
  const client = createQueryClient();
  client.setQueryData(sessionQuery.queryKey, profile('administrator'));
  const calls: string[] = [];
  globalThis.fetch = Object.assign(
    async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input).replace('/api/v1/admin', '');
      const method = init?.method ?? 'GET';
      const body = init && typeof init.body === 'string' ? init.body : '';
      calls.push(`${method} ${url}`);
      if (method !== 'GET') return respond(body);
      if (url.startsWith('/users?')) return Response.json({ data: people, total: people.length });
      if (url.startsWith('/invites')) return Response.json({ data: [], total: 0, counts: { people: people.length, invites: 0 } });
      if (url === '/roles') return Response.json(roleList());
      return Response.json({ data: { enabled: true, required: false, recovery_codes_remaining: 10 } });
    },
    { preconnect: realFetch.preconnect },
  );
  const component = UsersRoute.options.component;
  if (!component) throw new Error('the users route has no component');
  const root = createRootRoute();
  const app = createRoute({ getParentRoute: () => root, id: '_app' });
  const page = createRoute({ getParentRoute: () => app, path: '/users', validateSearch: UsersRoute.options.validateSearch, component });
  const router = createRouter({
    routeTree: root.addChildren([app.addChildren([page])]),
    history: createMemoryHistory({ initialEntries: [`/users?${search}`] }),
    origin: 'http://admin.test',
  });
  const host = document.createElement('div');
  document.body.append(host);
  const mounted = createRoot(host);
  await act(async () => {
    mounted.render(
      <QueryClientProvider client={client}>
        <RouterProvider router={router} />
      </QueryClientProvider>,
    );
  });
  await act(async () => router.load());
  const items = () => [...document.querySelectorAll<HTMLElement>('[role="menuitem"]')];
  return {
    calls,
    openMenu: async (name: string) => {
      await settle(() => document.querySelector(`button[aria-label="Actions for ${name}"]`) !== null, `the row of ${name}`);
      await act(async () => document.querySelector<HTMLElement>(`button[aria-label="Actions for ${name}"]`)?.click());
      await settle(() => items().length > 0, `the menu of ${name}`);
      return items().map((item) => item.textContent);
    },
    choose: (text: string) => act(async () => items().find((item) => item.textContent === text)?.click()),
    close: async () => {
      await act(async () => mounted.unmount());
      host.remove();
      client.clear();
    },
  };
}

test('someone without a second step can be reminded, and someone with one can be reset', async () => {
  let reminders = 0;
  const toasts = spyOn(toastManager, 'add');
  const page = await mountPeople('secondStep=missing&role=editor', [person('u2', 'Bea', false), person('u3', 'Cid', false, true)], () => {
    reminders += 1;
    return reminders === 1 ? new Response(null, { status: 202 }) : Response.json({ detail: 'too soon' }, { status: 429 });
  });
  try {
    const bea = await page.openMenu('Bea');
    expect(page.calls.filter((c) => c.startsWith('GET /users?'))).toEqual(['GET /users?limit=50&offset=0&role=editor&second_step=missing']);
    expect(bea).toContain('Send two-step reminder');
    expect(bea).not.toContain('Reset two-step verification…');
    await page.choose('Send two-step reminder');
    await settle(() => page.calls.includes('POST /users/u2/two-factor-reminder'), 'the reminder');
    await settle(() => document.querySelector('[role="menuitem"]') === null, 'the menu to close');
    expect(document.querySelector<HTMLButtonElement>('button[aria-label="Actions for Bea"]')?.disabled).toBe(false);
    await page.openMenu('Bea');
    await page.choose('Send two-step reminder');
    const shown = () => toasts.mock.calls.map(([toast]) => toast.description);
    await settle(() => shown().length > 1, 'the answer to the second reminder');
    expect(shown()).toEqual(['A reminder to bea@example.org is queued.', 'This person already got a reminder in the last 24 hours.']);
    await settle(() => document.querySelector('[role="menuitem"]') === null, 'the menu to close again');
    const cid = await page.openMenu('Cid');
    expect(cid).toContain('Reset two-step verification…');
    expect(cid).not.toContain('Send two-step reminder');
  } finally {
    toasts.mockRestore();
    await page.close();
  }
});

test("resetting someone's second step needs your password, and the button keeps the focus while it runs", async () => {
  const answer = Promise.withResolvers<void>();
  const bodies: string[] = [];
  const page = await mountPeople('', [person('u3', 'Cid', false, true)], async (body) => {
    bodies.push(body);
    await answer.promise;
    return new Response(null, { status: 204 });
  });
  const dialog = () => document.querySelector('[role="alertdialog"]');
  const reset = () => [...document.querySelectorAll('button')].find((b) => b.getAttribute('form') === 'reset-two-factor');
  try {
    await page.openMenu('Cid');
    await page.choose('Reset two-step verification…');
    await settle(() => dialog() !== null, 'the confirmation');
    expect(dialog()?.textContent).toContain('Their authenticator app, recovery codes and passkeys are removed, and they are signed out everywhere.');
    const password = dialog()?.querySelector<HTMLInputElement>('input[type="password"]');
    if (!password) throw new Error('the reset confirmation asks for no password');
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(password, 'correct horse');
      password.dispatchEvent(new Event('input', { bubbles: true }));
    });
    await act(async () => reset()?.click());
    await settle(() => reset()?.getAttribute('aria-disabled') === 'true', 'the reset to run');
    expect(reset()?.disabled).toBe(false);
    await act(async () => reset()?.click());
    expect(bodies).toEqual(['{"password":"correct horse"}']);
    answer.resolve();
    await settle(() => dialog() === null, 'the confirmation to close');
  } finally {
    answer.resolve();
    await page.close();
  }
});

test('paging invites keeps rows only inside the same status', async () => {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  client.setQueryData(sessionQuery.queryKey, profile('administrator'));
  client.setQueryDefaults(inviteKeys.lists(), { staleTime: Infinity });
  const first = invite(1);
  client.setQueryData(invitesQuery(1, 'pending').queryKey, {
    data: [first],
    total: 51,
    counts: { people: 0, invites: 51 },
  });
  globalThis.fetch = Object.assign(async () => new Promise<Response>(() => {}), { preconnect: realFetch.preconnect });
  const component = UsersRoute.options.component;
  if (!component) throw new Error('the users route has no component');
  const root = createRootRoute();
  const app = createRoute({ getParentRoute: () => root, id: '_app' });
  const page = createRoute({
    getParentRoute: () => app,
    path: '/users',
    validateSearch: UsersRoute.options.validateSearch,
    component,
  });
  const router = createRouter({
    routeTree: root.addChildren([app.addChildren([page])]),
    history: createMemoryHistory({ initialEntries: ['/users?tab=invites&page=1&inviteStatus=pending'] }),
    origin: 'http://admin.test',
  });
  const host = document.createElement('div');
  document.body.append(host);
  const mounted = createRoot(host);
  try {
    await act(async () => {
      mounted.render(
        <QueryClientProvider client={client}>
          <RouterProvider router={router} />
        </QueryClientProvider>,
      );
    });
    await act(async () => router.load());
    const invitesTable = () => {
      const table = host.querySelector('table[aria-label="Invites"]');
      if (!table) throw new Error('the invites table is not rendered');
      return table;
    };
    expect(invitesTable().textContent).toContain(first.email);

    await act(async () => {
      await router.navigate({ to: '/users', search: { tab: 'invites', page: 2, inviteStatus: 'pending' } });
    });
    await settle(() => router.state.location.search.page === 2, 'page 2 of the same invite filter');
    expect(invitesTable().textContent).toContain(first.email);
    expect(invitesTable().querySelectorAll('.pg-skel').length).toBe(0);

    await act(async () => {
      await router.navigate({ to: '/users', search: { tab: 'invites', page: 1, inviteStatus: 'revoked' } });
    });
    await settle(() => router.state.location.search.inviteStatus === 'revoked', 'the changed invite filter');
    expect(invitesTable().textContent).not.toContain(first.email);
    expect(invitesTable().querySelectorAll('.pg-skel').length).toBeGreaterThan(0);
  } finally {
    await act(async () => mounted.unmount());
    host.remove();
    client.clear();
  }
});

/// <reference types="bun" />
import './test-dom';
import { afterEach, expect, test } from 'bun:test';
import { QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from '@tanstack/react-router';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { sessionQuery } from './api';
import { createQueryClient } from './query-client';
import type { RoleDetails } from './roles';
import { Route as UsersRoute } from './routes/_app/users';
import { twoFactorPolicyQuery } from './security-policies';
import { profileFor, roleFixture, roleList } from './test-capabilities';
import { type DirectoryUser, invitesQuery } from './users';

const realFetch = globalThis.fetch;
afterEach(() => {
  globalThis.fetch = realFetch;
  document.body.innerHTML = '';
});

type Write = { method: string; url: string; body: unknown };

function person(name: string, role: string): DirectoryUser {
  return {
    id: name.toLowerCase(),
    email: `${name.toLowerCase()}@example.org`,
    name,
    role,
    created_at: '2026-01-01T00:00:00Z',
    updated_at: '2026-01-01T00:00:00Z',
    can_publish: false,
    can_edit_entries: true,
    deactivated_at: null,
    last_active_at: null,
    has_second_step: false,
    two_factor_unreadable: false,
    email_mark: null,
  };
}

// Opens the Users page over a server that has the custom roles and answers writes with respond.
async function mountUsers(search: string, server: { roles: RoleDetails[]; people?: DirectoryUser[]; twoStepRoles?: string[] }, respond: (write: Write) => Response) {
  const client = createQueryClient();
  client.setQueryData(sessionQuery.queryKey, profileFor('administrator'));
  const writes: Write[] = [];
  globalThis.fetch = Object.assign(
    async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input).replace('/api/v1/admin', '');
      const method = init?.method ?? 'GET';
      if (method !== 'GET') {
        const write = { method, url, body: typeof init?.body === 'string' ? JSON.parse(init.body) : undefined };
        writes.push(write);
        return respond(write);
      }
      const people = server.people ?? [];
      if (url === '/roles') return Response.json(roleList(...server.roles));
      if (url.startsWith('/users?')) return Response.json({ data: people, total: people.length });
      if (url.startsWith('/invites')) return Response.json({ data: [], total: 0, counts: { people: people.length, invites: 0 } });
      if (url === '/security/two-factor-policy') return Response.json({ data: { required_roles: server.twoStepRoles ?? [], grace_days: 0 } });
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
  return {
    client,
    host,
    writes,
    close: async () => {
      await act(async () => mounted.unmount());
      client.clear();
    },
  };
}

async function until(check: () => boolean, what: string) {
  for (let i = 0; i < 100 && !check(); i++) await act(async () => new Promise((resolve) => setTimeout(resolve, 5)));
  if (!check()) throw new Error(`timed out waiting for ${what}: ${document.body.textContent}`);
}

const named = (selector: string, name: string) =>
  [...document.querySelectorAll<HTMLElement>(selector)].find((el) => (el.getAttribute('aria-label') ?? el.textContent)?.trim() === name);

async function press(name: string) {
  await until(() => named('button, [role="menuitem"]', name) !== undefined, `the ${name} button`);
  await act(async () => named('button, [role="menuitem"]', name)?.click());
}

const dialog = () => document.querySelector('[role="dialog"], [role="alertdialog"]');
const ticked = () =>
  [...document.querySelectorAll('[role="checkbox"][aria-checked="true"]')].map((box) => box.closest('label')?.textContent?.trim());

function nameInput(): HTMLInputElement {
  const input = dialog()?.querySelector<HTMLInputElement>('input[name="label"]');
  if (!input) throw new Error('the form has no name field');
  return input;
}

async function typeName(value: string) {
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(nameInput(), value);
    nameInput().dispatchEvent(new Event('input', { bubbles: true }));
  });
}

const reviewer = (over: Partial<RoleDetails> = {}): RoleDetails => ({
  ...roleFixture('reviewer', 'Reviewer', ['entries:read', 'entries:edit_own', 'entries:edit_any', 'tokens:manage_own'], 2),
  ...over,
});

test('Roles shows what each role may do and offers changes to custom roles only', async () => {
  const page = await mountUsers('tab=roles', { roles: [reviewer()] }, () => new Response(null, { status: 500 }));
  try {
    await until(() => page.host.querySelectorAll('tbody tr').length === 5, 'the roles');
    const row = [...page.host.querySelectorAll('tbody tr')].at(-1);
    expect(row?.textContent).toContain("Entries: edit everyone's");
    expect(row?.textContent).not.toContain('Built-in');
    expect(row?.querySelector('a')?.getAttribute('href')).toBe('/users?tab=people&page=1&role=reviewer');
    const items = () => [...document.querySelectorAll('[role="menuitem"]')].map((item) => item.textContent);
    await press('Actions for Editor');
    await until(() => items().length > 0, 'the menu');
    expect(items()).toEqual(['Copy…']);
    await press('Copy…');
    await until(() => dialog() !== null, 'the form');
    expect(nameInput().value).toBe('Copy of Editor');
    await press('Cancel');
    await until(() => dialog() === null, 'the form to close');
    await press('Actions for Reviewer');
    await until(() => items().length > 0, 'the menu of the custom role');
    expect(items()).toEqual(['Edit…', 'Copy…', 'Delete…']);
  } finally {
    await page.close();
  }
});

test('the copy of a role that has to use two-step verification says that it does not', async () => {
  const page = await mountUsers('tab=roles', { roles: [reviewer()], twoStepRoles: ['editor'] }, () => new Response(null, { status: 500 }));
  const note = () => dialog()?.textContent?.includes('has to use two-step verification') ?? false;
  try {
    await until(() => page.host.querySelectorAll('tbody tr').length === 5, 'the roles');
    await press('Actions for Editor');
    await press('Copy…');
    await until(note, 'the note');
    await press('Cancel');
    await until(() => dialog() === null, 'the form to close');
    await press('Actions for Reviewer');
    await press('Copy…');
    await until(() => dialog() !== null, 'the form of the other copy');
    expect(note()).toBe(false);
  } finally {
    await page.close();
  }
});

test('a new role is sent with the permissions that the chosen one needs', async () => {
  const page = await mountUsers('tab=roles', { roles: [] }, () => Response.json({ data: reviewer({ label: 'Desk' }) }, { status: 201 }));
  try {
    await until(() => named('button', 'New role')?.hasAttribute('disabled') === false, 'the roles to load');
    await press('New role');
    await until(() => dialog() !== null, 'the form');
    await act(async () => named('label', "Edit everyone's entries")?.click());
    expect(ticked()).toEqual(['Edit their own entries', "Edit everyone's entries"]);
    await typeName('Desk');
    await press('Create role');
    await until(() => dialog() === null, 'the form to close');
    expect(page.writes).toEqual([
      { method: 'POST', url: '/roles', body: { label: 'Desk', description: '', capabilities: ['entries:edit_any', 'entries:edit_own'] } },
    ]);
  } finally {
    await page.close();
  }
});

test('a save of a role that changed meanwhile offers the newer version and saves against it', async () => {
  const server = { roles: [reviewer()] };
  const page = await mountUsers('tab=roles', server, ({ body }) => {
    const newer = reviewer({ label: 'Desk editor', updated_at: '2026-12-02T00:00:00Z' });
    if (JSON.stringify(body).includes(newer.updated_at)) return Response.json({ data: newer });
    server.roles = [newer];
    return Response.json({ detail: 'the role changed since it was read; reload it and save again' }, { status: 409 });
  });
  try {
    await press('Actions for Reviewer');
    await press('Edit…');
    await until(() => dialog() !== null, 'the form');
    await typeName('Mine');
    await press('Save role');
    await press('Load their version');
    expect(nameInput().value).toBe('Desk editor');
    await press('Save role');
    await until(() => dialog() === null, 'the form to close');
    const sent = (label: string, updated_at: string) => ({
      method: 'PUT',
      url: '/roles/reviewer',
      body: { label, description: 'What Reviewer is for', capabilities: reviewer().capabilities, updated_at },
    });
    expect(page.writes).toEqual([sent('Mine', '2026-12-01T00:00:00Z'), sent('Desk editor', '2026-12-02T00:00:00Z')]);
  } finally {
    await page.close();
  }
});

test('a role in use says who has it instead of offering to delete it', async () => {
  const page = await mountUsers('tab=roles', { roles: [reviewer({ open_invites: 1 }), roleFixture('idle', 'Idle', ['entries:read'])] }, () => new Response(null, { status: 204 }));
  page.client.setQueryData(invitesQuery(1).queryKey, { data: [], total: 0, counts: { people: 0, invites: 0 } });
  page.client.setQueryData(twoFactorPolicyQuery.queryKey, { required_roles: ['idle'], grace_days: 0, people: [], updated_at: '2026-12-01T00:00:00Z' });
  try {
    await press('Actions for Reviewer');
    await press('Delete…');
    await until(() => dialog() !== null, 'the message');
    expect(dialog()?.textContent).toContain('2 people');
    expect(dialog()?.textContent).toContain('1 open invite');
    expect(named('button', 'Delete role')).toBeUndefined();
    await press('Close');
    await until(() => dialog() === null, 'the message to close');
    await press('Actions for Idle');
    await press('Delete…');
    await press('Delete role');
    await until(() => dialog() === null, 'the confirmation to close');
    expect(page.writes).toEqual([{ method: 'DELETE', url: '/roles/idle?updated_at=2026-12-01T00%3A00%3A00Z', body: undefined }]);
    expect(page.client.getQueryState(invitesQuery(1).queryKey)?.isInvalidated).toBe(true);
    expect(page.client.getQueryState(twoFactorPolicyQuery.queryKey)?.isInvalidated).toBe(true);
  } finally {
    await page.close();
  }
});

test('taking publishing from a role says which schedules stop', async () => {
  const role = roleFixture('desk', 'Desk', ['entries:edit_own', 'entries:edit_any', 'entries:publish_own', 'entries:publish_any'], 1);
  const page = await mountUsers('tab=roles', { roles: [role] }, () => new Response(null, { status: 500 }));
  try {
    await press('Actions for Desk');
    await press('Edit…');
    await until(() => dialog() !== null, 'the form');
    expect(dialog()?.textContent).not.toContain('goes back to draft');
    await act(async () => named('label', "Publish, schedule and trash everyone's entries")?.click());
    expect(dialog()?.textContent).toContain('What they scheduled for others goes back to draft');
    await act(async () => named('label', 'Publish, schedule and trash their own entries')?.click());
    expect(dialog()?.textContent).toContain('What they scheduled goes back to draft');
  } finally {
    await page.close();
  }
});

test('saving a role reads the invitations again', async () => {
  const page = await mountUsers('tab=roles', { roles: [reviewer()] }, () => Response.json({ data: reviewer() }));
  page.client.setQueryData(invitesQuery(1).queryKey, { data: [], total: 0, counts: { people: 0, invites: 0 } });
  try {
    await press('Actions for Reviewer');
    await press('Edit…');
    await until(() => dialog() !== null, 'the form');
    await press('Save role');
    await until(() => dialog() === null, 'the form to close');
    expect(page.client.getQueryState(invitesQuery(1).queryKey)?.isInvalidated).toBe(true);
  } finally {
    await page.close();
  }
});

test('People works with custom roles and with one that the role list lacks', async () => {
  const page = await mountUsers('tab=people&role=gone', { roles: [reviewer()], people: [person('Bea', 'reviewer'), person('Cid', 'gone')] }, () => new Response(null, { status: 500 }));
  try {
    await until(() => named('button', 'Actions for Cid') !== undefined, 'the people');
    const shown = (label: string) => [...page.host.querySelectorAll('.ui-field')].find((f) => f.firstElementChild?.textContent === label)?.querySelector('[role="combobox"]')?.textContent;
    expect(shown('Role of Bea')).toBe('Reviewer');
    expect(shown('Role of Cid')).toBe('gone');
    expect(shown('Filter by role')).toBe('gone');
  } finally {
    await page.close();
  }
});

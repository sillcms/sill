/// <reference types="bun" />
import './test-dom';
import { capabilitiesFor, editsOwnPublished } from './test-capabilities';
import { afterEach, expect, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from '@tanstack/react-router';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { type Profile, sessionQuery } from './api';
import { type Global, globalsQuery } from './globals';
import { type AdminLanguage, languagesQuery } from './languages';
import { Route as GlobalsRoute } from './routes/_app/settings/globals';

const realFetch = globalThis.fetch;
afterEach(() => {
  globalThis.fetch = realFetch;
  document.body.innerHTML = '';
});

const admin: Profile = {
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
const languages: AdminLanguage[] = [
  { code: 'en', name: 'English', url_prefix: '', is_default: true, active: true, direction: 'ltr' },
  { code: 'pt-br', name: 'Portuguese', url_prefix: 'pt-br', is_default: false, active: true, direction: 'ltr' },
];

const booking: Global = {
  id: 'g1',
  key: 'booking',
  label: 'Booking',
  type: 'link',
  public: true,
  values: { en: { label: 'Book', href: '/book' } },
  created_at: '2026-01-01T00:00:00Z',
  updated_at: '2026-01-01T00:00:00Z',
};

async function mountPage() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Number.POSITIVE_INFINITY } } });
  client.setQueryData(sessionQuery.queryKey, admin);
  client.setQueryData(languagesQuery.queryKey, languages);
  client.setQueryData(globalsQuery.queryKey, [booking]);
  const component = GlobalsRoute.options.component;
  if (!component) throw new Error('the globals route has no component');
  const root = createRootRoute();
  const page = createRoute({ getParentRoute: () => root, path: '/settings/globals', component });
  const router = createRouter({ routeTree: root.addChildren([page]), history: createMemoryHistory({ initialEntries: ['/settings/globals'] }), origin: 'http://localhost' });
  await router.load();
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
  return { unmount: () => act(async () => mounted.unmount()) };
}

async function until(check: () => boolean, what: string) {
  for (let i = 0; i < 100 && !check(); i++) await act(async () => new Promise((resolve) => setTimeout(resolve, 10)));
  if (!check()) throw new Error(`timed out waiting for ${what}: ${document.body.textContent}`);
}

async function press(label: string) {
  const find = () => [...document.querySelectorAll<HTMLElement>('button, [role="menuitem"]')].find((el) => (el.getAttribute('aria-label') ?? el.textContent) === label);
  await until(() => find() !== undefined, `the ${label} button`);
  await act(async () => find()?.click());
}

function field(label: string): { root: Element; input: HTMLInputElement } {
  const root = [...document.querySelectorAll('.ui-field')].find((el) => el.querySelector('label')?.textContent === label);
  const input = root?.querySelector('input');
  if (!root || !input) throw new Error(`no ${label} field`);
  return { root, input };
}

test('a value the server refuses shows its message at the field of its language', async () => {
  const message = 'pt-br value: link href must be at most 2048 characters';
  globalThis.fetch = Object.assign(async () => Response.json({ detail: message, errors: [{ field: 'values.pt-br', message }] }, { status: 422 }), {
    preconnect: realFetch.preconnect,
  });
  const page = await mountPage();
  try {
    await press('Actions for Booking');
    await press('Edit');
    await press('Save');
    await until(() => document.body.textContent?.includes(message) === true, 'the message');
    expect(field('Value in Portuguese').root.textContent).toContain(message);
    expect(field('Value in Portuguese').input.getAttribute('aria-invalid')).toBe('true');
    expect(field('Value in English (default)').input.getAttribute('aria-invalid')).not.toBe('true');
    expect(document.querySelector('form [role="alert"]')).toBeNull();
  } finally {
    await page.unmount();
  }
});

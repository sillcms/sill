/// <reference types="bun" />
import './test-dom';
import { afterEach, expect, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from '@tanstack/react-router';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { type Global, globalKeys, pickableGlobals } from './globals';
import { DeleteGlobal } from './routes/_app/settings/globals';

const realFetch = globalThis.fetch;
afterEach(() => {
  globalThis.fetch = realFetch;
  document.body.innerHTML = '';
});

function global(key: string, extra: Partial<Global> = {}): Global {
  return { id: `id-${key}`, key, label: key, type: 'text', public: true, values: {}, created_at: '2026-01-01T00:00:00Z', updated_at: '2026-01-01T00:00:00Z', ...extra };
}

const phone = global('phone', { label: 'Phone' });
const contact = { id: 'e1', type: 'page', lang: 'en', title: 'Contact', status: 'published' };

// Answers the usage lookup with each response in turn; a missing one never answers.
function fakeUsage(responses: (() => Response)[]) {
  let calls = 0;
  const fetch = async (input: RequestInfo | URL) => {
    const url = new URL(String(input), 'http://localhost');
    if (url.pathname !== `/api/v1/admin/globals/${phone.id}/usage`) return Response.json({ detail: 'not found' }, { status: 404 });
    const next = responses[calls++];
    return next ? next() : new Promise<Response>(() => {});
  };
  globalThis.fetch = Object.assign(fetch, { preconnect: realFetch.preconnect });
  return { calls: () => calls };
}

async function mount(client: QueryClient) {
  const root = createRootRoute();
  const page = createRoute({ getParentRoute: () => root, path: '/', component: () => <DeleteGlobal global={phone} onDone={() => {}} onDeleted={() => {}} /> });
  const router = createRouter({ routeTree: root.addChildren([page]), history: createMemoryHistory({ initialEntries: ['/'] }), origin: 'http://localhost' });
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

const text = () => document.body.textContent ?? '';
function button(label: string): HTMLButtonElement {
  const found = [...document.querySelectorAll('button')].find((b) => b.textContent === label);
  if (!found) throw new Error(`no ${label} button`);
  return found;
}

test('a failed usage check keeps delete off until a retry shows the pages', async () => {
  const usage = fakeUsage([() => Response.json({ detail: 'boom' }, { status: 500 }), () => Response.json({ data: [contact] })]);
  const page = await mount(new QueryClient({ defaultOptions: { queries: { retry: false } } }));
  try {
    await until(() => text().includes('Could not check which pages use it'), 'the failed check');
    expect(button('Delete global').disabled).toBe(true);
    await act(async () => button('Check again').click());
    await until(() => text().includes('Contact'), 'the page that uses it');
    expect(usage.calls()).toBe(2);
    expect(button('Delete global').disabled).toBe(false);
  } finally {
    await page.unmount();
  }
});

test('a cached usage list does not allow delete before a fresh check', async () => {
  const usage = fakeUsage([]);
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  client.setQueryData(globalKeys.usage(phone.id), []);
  const page = await mount(client);
  try {
    await until(() => usage.calls() === 1, 'the fresh lookup');
    expect(text()).toContain('Checking which pages use it');
    expect(text()).not.toContain('No page inserts this global');
    expect(button('Delete global').getAttribute('aria-disabled')).toBe('true');
  } finally {
    await page.unmount();
  }
});

test('the picker offers public text globals only', () => {
  const list = [phone, global('logo', { type: 'image' }), global('note', { public: false }), global('booking', { type: 'link' })];
  expect(pickableGlobals(list).map((g) => g.key)).toEqual(['phone', 'booking']);
});

/// <reference types="bun" />
import './test-dom';
import { afterEach, expect, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRouter, RouterProvider } from '@tanstack/react-router';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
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

test('Keep me signed in is off until chosen, and goes with the password and single sign-on', async () => {
  const sent: unknown[] = [];
  globalThis.fetch = Object.assign(
    async (input: RequestInfo | URL, init?: RequestInit) => {
      if (String(input).endsWith('/session/oidc')) return Response.json({ data: { enabled: true, name: 'Acme' } });
      if (init?.method === 'POST') sent.push(JSON.parse(String(init.body)));
      return Response.json({ detail: 'invalid email or password' }, { status: 401 });
    },
    { preconnect: realFetch.preconnect },
  );
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const router = createRouter({
    routeTree,
    history: createMemoryHistory({ initialEntries: ['/login?redirect=/media'] }),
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

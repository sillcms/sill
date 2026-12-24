/// <reference types="bun" />
import '../test-dom';
import { afterEach, expect, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from '@tanstack/react-router';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { navGroups } from '../nav';
import { holder } from '../test-capabilities';
import { showToast } from '../toast';
import { Toasts } from '../Toasts';
import { CommandPalette } from './CommandPalette';
import { registerShellCommand } from './commands';

const realFetch = globalThis.fetch;
afterEach(() => {
  globalThis.fetch = realFetch;
  document.body.innerHTML = '';
});

const settle = () => act(async () => new Promise((resolve) => setTimeout(resolve, 20)));

async function mountPalette() {
  globalThis.fetch = Object.assign(async () => Response.json({ data: { entries: [], media: [], settings: [] } }), { preconnect: realFetch.preconnect });
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const root = createRootRoute();
  const page = createRoute({ getParentRoute: () => root, path: '/', component: () => <CommandPalette groups={navGroups(holder('editor'), undefined)} lang="en" /> });
  const router = createRouter({ routeTree: root.addChildren([page]), history: createMemoryHistory({ initialEntries: ['/'] }), origin: 'http://admin.test' });
  await router.load();
  const host = document.body.appendChild(document.createElement('div'));
  const mounted = createRoot(host);
  await act(async () =>
    mounted.render(
      <QueryClientProvider client={client}>
        <RouterProvider router={router} />
        <Toasts />
      </QueryClientProvider>,
    ),
  );
  await settle();
  return () => act(async () => mounted.unmount());
}

const commandControl = (label: string) => [...document.querySelectorAll<HTMLButtonElement>('.shell-command-action')].find((button) => button.textContent?.includes(label));

test('the palette follows shell commands as screens register and remove them', async () => {
  const unmount = await mountPalette();
  try {
    await act(async () => document.dispatchEvent(new KeyboardEvent('keydown', { key: 'k', ctrlKey: true, bubbles: true, cancelable: true })));
    await settle();
    expect(document.querySelector('.shell-command-input input')).not.toBeNull();
    expect(commandControl('Focus mode')).toBeUndefined();

    let runs = 0;
    let unregister = () => {};
    await act(async () => {
      unregister = registerShellCommand({ id: 'focus-mode', label: 'Focus mode', detail: 'Toggle distraction-free writing', run: () => runs++ });
    });
    await settle();
    const button = commandControl('Focus mode');
    expect(button).toBeDefined();
    await act(async () => button?.click());
    await settle();
    expect(runs).toBe(1);

    await act(async () => document.dispatchEvent(new KeyboardEvent('keydown', { key: 'k', ctrlKey: true, bubbles: true, cancelable: true })));
    await settle();
    await act(async () => unregister());
    await settle();
    expect(commandControl('Focus mode')).toBeUndefined();
  } finally {
    await unmount();
  }
});

test('the shortcut opens the palette while a message shows', async () => {
  const unmount = await mountPalette();
  try {
    await act(async () => showToast('Entry saved.'));
    expect(document.querySelector('.ui-toast')).not.toBeNull();
    await act(async () => document.dispatchEvent(new KeyboardEvent('keydown', { key: 'k', ctrlKey: true, bubbles: true, cancelable: true })));
    await settle();
    expect(document.querySelector('.shell-command-input input')).not.toBeNull();
  } finally {
    await unmount();
  }
});

test('the highlighted shell command runs from the keyboard', async () => {
  const unmount = await mountPalette();
  try {
    let runs = 0;
    let unregister = () => {};
    await act(async () => {
      unregister = registerShellCommand({ id: 'focus-mode', label: 'Focus mode', detail: 'Toggle distraction-free writing', run: () => runs++ });
    });
    await act(async () => document.dispatchEvent(new KeyboardEvent('keydown', { key: 'k', ctrlKey: true, bubbles: true, cancelable: true })));
    await settle();
    const input = document.querySelector<HTMLInputElement>('.shell-command-input input');
    expect(input).not.toBeNull();
    await act(async () => input?.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true })));
    await settle();
    expect(runs).toBe(1);
    await act(async () => unregister());
  } finally {
    await unmount();
  }
});

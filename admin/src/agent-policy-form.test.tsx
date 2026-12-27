/// <reference types="bun" />
import './test-dom';
import { afterEach, expect, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from '@tanstack/react-router';
import { act, type ReactNode } from 'react';
import { createRoot } from 'react-dom/client';
import { AgentPolicyForm, AgentSwitchField } from './agent-policy-form';
import { agentCards } from './agents';
import { type SiteSettings, settingsQuery } from './settings';

function settings(extra: Partial<SiteSettings> = {}): SiteSettings {
  return {
    seo_templates: {},
    default_language: 'en',
    google_site_verification: '',
    bing_site_verification: '',
    timezone: 'UTC',
    theme: { key: null, options: {} },
    site_url: 'https://example.org',
    maintenance_mode: false,
    robots_txt: '',
    scheduled_publishing: true,
    require_approval: false,
    writing_brief: '',
    comments: { enabled: false, types: [], blocked_words: [] },
    cache_lifetime_seconds: {},
    cache_lifetime_default_seconds: {},
    render_mode: null,
    effective_render_mode: 'live',
    language_fallback: { post: 'hide', page: 'hide' },
    agent_settings: { ai_policy: { search: false, ai_train: true }, ai_crawlers: {}, surfaces: {}, json_ld: {} },
    ai_policy_default: { search: true, ai_input: true, ai_train: false },
    languages: { en: { site_name: 'Example', tagline: '', description: '', home_entry_id: null } },
    updated_at: '2026-12-19T10:00:00Z',
    ...extra,
  };
}

const realFetch = globalThis.fetch;
afterEach(() => {
  globalThis.fetch = realFetch;
});

type Put = { body: { updated_at?: string; site_url?: string; agent_settings?: SiteSettings['agent_settings'] } };

// Mount the form with a prop that never changes, so a save that read the prop would stay stale.
async function mount(stale: SiteSettings, handler: (method: string, puts: Put[]) => Promise<Response>, children?: ReactNode) {
  const puts: Put[] = [];
  globalThis.fetch = Object.assign(
    async (_input: RequestInfo | URL, init?: RequestInit) => {
      const method = init?.method ?? 'GET';
      if (method === 'PUT') puts.push({ body: JSON.parse(String(init?.body)) });
      return handler(method, puts);
    },
    { preconnect: realFetch.preconnect },
  );
  const client = new QueryClient();
  client.setQueryData(settingsQuery.queryKey, stale);
  const root = createRootRoute();
  const page = createRoute({ getParentRoute: () => root, path: '/', component: () => <AgentPolicyForm settings={stale}>{children}</AgentPolicyForm> });
  const router = createRouter({ routeTree: root.addChildren([page]), history: createMemoryHistory({ initialEntries: ['/'] }) });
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
  return { host, puts, unmount: () => act(async () => mounted.unmount()) };
}

const button = (host: HTMLElement, text: string) => [...host.querySelectorAll('button')].find((b) => b.textContent?.includes(text));
const isOff = (el: Element) => el.hasAttribute('disabled') || el.getAttribute('aria-disabled') === 'true' || el.hasAttribute('data-disabled');
const tick = () => act(async () => new Promise((resolve) => setTimeout(resolve, 10)));

test('the switches, crawler rules and server-default buttons are disabled while a save is pending', async () => {
  let release: (res: Response) => void = () => {};
  const pending = new Promise<Response>((resolve) => {
    release = resolve;
  });
  const { host, unmount } = await mount(settings(), () => pending);
  try {
    const controls = () => [...host.querySelectorAll('[role="switch"], [role="radio"]'), button(host, 'Use the server default')];
    expect(controls().length).toBeGreaterThan(3);
    expect(controls().some((el) => !el || isOff(el))).toBe(false);
    await act(async () => button(host, 'Use the server default')?.click());
    await act(async () => button(host, 'Save agent settings')?.click());
    await tick();
    expect(button(host, 'Saving')).toBeDefined();
    expect(host.querySelectorAll('[role="switch"]').length).toBe(3);
    expect(controls().every((el) => el && isOff(el))).toBe(true);
    await act(async () => release(Response.json({ data: settings({ agent_settings: { ai_policy: {}, ai_crawlers: {}, surfaces: {}, json_ld: {} }, updated_at: '2026-12-19T11:00:00Z' }) })));
    await tick();
    expect(host.querySelectorAll('[role="switch"], [role="radio"]').length).toBeGreaterThan(3);
    expect([...host.querySelectorAll('[role="switch"], [role="radio"]')].some(isOff)).toBe(false);
  } finally {
    await unmount();
  }
});

test('after a 409 and a reload, the next save builds from the reloaded settings and version', async () => {
  const fresh = settings({
    site_url: 'https://changed.example.org',
    agent_settings: { ai_policy: {}, ai_crawlers: {}, surfaces: { llms_txt: false }, json_ld: {} },
    updated_at: '2026-12-19T12:00:00Z',
  });
  const { host, puts, unmount } = await mount(settings(), async (method, seen) => {
    if (method === 'PUT') {
      return seen.length === 1
        ? Response.json({ detail: 'Changed elsewhere.', code: 'stale_version' }, { status: 409 })
        : Response.json({ data: { ...fresh, updated_at: '2026-12-19T13:00:00Z' } });
    }
    return Response.json({ data: fresh });
  });
  try {
    await act(async () => button(host, 'Use the server default')?.click());
    await act(async () => button(host, 'Save agent settings')?.click());
    await tick();
    expect(puts).toHaveLength(1);
    expect(puts[0]?.body.updated_at).toBe('2026-12-19T10:00:00Z');
    await act(async () => button(host, 'Reload settings')?.click());
    await tick();
    const labels = host.querySelectorAll('[aria-label="Rule for GPTBot"] label');
    const gptbot = [...labels].find((l) => l.textContent === 'Block')?.querySelector<HTMLElement>('[role="radio"]');
    if (!gptbot) throw new Error('no GPTBot block radio');
    await act(async () => gptbot.click());
    await act(async () => button(host, 'Save agent settings')?.click());
    await tick();
    expect(puts).toHaveLength(2);
    expect(puts[1]?.body.updated_at).toBe('2026-12-19T12:00:00Z');
    expect(puts[1]?.body.site_url).toBe('https://changed.example.org');
    expect(puts[1]?.body.agent_settings).toEqual({ ai_policy: {}, ai_crawlers: { GPTBot: 'block' }, surfaces: { llms_txt: false }, json_ld: {} });
  } finally {
    await unmount();
  }
});

test('a save the busy server refuses keeps the edits and can be sent again', async () => {
  const detail = 'The settings were not saved. Please try again in a moment.';
  const { host, puts, unmount } = await mount(settings(), async (_method, seen) =>
    seen.length === 1
      ? Response.json({ detail, code: 'busy' }, { status: 409 })
      : Response.json({ data: settings({ agent_settings: { ai_policy: {}, ai_crawlers: {}, surfaces: {}, json_ld: {} } }) }),
  );
  try {
    await act(async () => button(host, 'Use the server default')?.click());
    await act(async () => button(host, 'Save agent settings')?.click());
    await tick();
    expect(host.querySelector('[role="alert"]')?.textContent).toBe(detail);
    expect(button(host, 'Reload settings')).toBeUndefined();
    await act(async () => button(host, 'Save agent settings')?.click());
    await tick();
    expect(puts).toHaveLength(2);
    expect(puts[1]).toEqual(puts[0]);
    expect(host.querySelector('[role="alert"]')).toBeNull();
  } finally {
    await unmount();
  }
});

test('a card switch saves with the policy and records only what changed', async () => {
  const stale = settings({
    agent_settings: {
      ai_policy: { search: false, ai_train: true },
      ai_crawlers: { GPTBot: 'block' },
      surfaces: {},
      json_ld: {},
    },
  });
  const llms = agentCards.find((c) => c.id === 'llms-txt')?.switches?.[0];
  if (!llms) throw new Error('no llms.txt switch on the card');
  const { host, puts, unmount } = await mount(
    stale,
    async () => Response.json({ data: settings({ updated_at: '2026-12-19T11:00:00Z' }) }),
    <AgentSwitchField sw={llms} site="https://example.org" />,
  );
  try {
    const sw = [...host.querySelectorAll('label')].find((l) => l.textContent?.includes('Publish llms.txt'))?.querySelector<HTMLElement>('[role="switch"]');
    if (!sw) throw new Error('no llms.txt switch');
    expect(sw.getAttribute('aria-checked')).toBe('true');
    // Base UI toggles through its hidden checkbox in the test DOM.
    await act(async () => sw.closest('label')?.querySelector('input')?.click());
    expect(sw.getAttribute('aria-checked')).toBe('false');
    await act(async () => button(host, 'Save agent settings')?.click());
    await tick();
    expect(puts).toHaveLength(1);
    expect(puts[0]?.body.agent_settings).toEqual({
      ai_policy: { search: false, ai_train: true },
      ai_crawlers: { GPTBot: 'block' },
      surfaces: { llms_txt: false },
      json_ld: {},
    });
  } finally {
    await unmount();
  }
});

test('unreadable stored settings are announced and can be replaced without another edit', async () => {
  const stale = settings({
    agent_settings: { ai_policy: {}, ai_crawlers: {}, surfaces: {}, json_ld: {} },
    agent_settings_unreadable: true,
  });
  const { host, puts, unmount } = await mount(stale, async () =>
    Response.json({ data: settings({ agent_settings: stale.agent_settings, updated_at: '2026-12-19T11:00:00Z' }) }),
  );
  try {
    expect(host.querySelector('[role="alert"]')?.textContent).toContain("can't be read");
    const save = button(host, 'Save agent settings');
    expect(save && isOff(save)).toBe(false);
    await act(async () => save?.click());
    await tick();
    expect(puts[0]?.body.agent_settings).toEqual({ ai_policy: {}, ai_crawlers: {}, surfaces: {}, json_ld: {} });
    expect(host.querySelector('[role="alert"]')).toBeNull();
    const after = button(host, 'Save agent settings');
    expect(after && isOff(after)).toBe(true);
  } finally {
    await unmount();
  }
});

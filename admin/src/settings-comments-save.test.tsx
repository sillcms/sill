/// <reference types="bun" />
import './test-dom';
import { afterEach, expect, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from '@tanstack/react-router';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { sessionQuery } from './api';
import { contentModelQuery } from './content-model';
import { siteQuery } from './nav';
import { SettingsPage } from './routes/_app/settings/index';
import { type SiteSettings, settingsQuery } from './settings';
import { profileFor } from './test-capabilities';
import { BUILT_IN_MODEL } from './test-content-model';

const realFetch = globalThis.fetch;
afterEach(() => {
  globalThis.fetch = realFetch;
  document.body.innerHTML = '';
});

const stored: SiteSettings = {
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
  agent_settings: { ai_policy: {}, ai_crawlers: {}, surfaces: {}, json_ld: {} },
  ai_policy_default: { search: true, ai_input: true, ai_train: false },
  languages: { en: { site_name: 'Example site', tagline: '', description: '', home_entry_id: null } },
  updated_at: '2026-12-01T10:00:00Z',
};

async function settle(check: () => boolean, what: string) {
  for (let i = 0; i < 100; i++) {
    await act(async () => new Promise((resolve) => setTimeout(resolve, 1)));
    if (check()) return;
  }
  throw new Error(`timed out waiting for ${what}: ${document.body.textContent?.slice(0, 500) ?? ''}`);
}

function labelledControl(role: string, label: string): HTMLElement {
  const control = [...document.querySelectorAll<HTMLElement>(`[role="${role}"]`)].find((item) => item.closest('label')?.textContent === label);
  if (!control) throw new Error(`${label} is not rendered`);
  return control;
}

async function clickHiddenInput(control: HTMLElement) {
  await act(async () => control.closest('label')?.querySelector<HTMLInputElement>('input')?.click());
}

async function type(selector: string, value: string) {
  const input = document.querySelector<HTMLTextAreaElement>(selector);
  if (!input) throw new Error(`${selector} is not rendered`);
  Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value')?.set?.call(input, value);
  input.dispatchEvent(new Event('input', { bubbles: true }));
}

test('the editorial settings save the comments switch, types and blocked words', async () => {
  const sent: unknown[] = [];
  globalThis.fetch = Object.assign(
    async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url.endsWith('/api/v1/admin/settings') && init?.method === 'PUT') {
        const body = JSON.parse(String(init.body));
        sent.push(body);
        return Response.json({
          data: { ...stored, comments: body.comments, updated_at: '2026-12-01T11:00:00Z' },
          home_redirects: [],
        });
      }
      return Response.json({ detail: `unhandled ${url}` }, { status: 404 });
    },
    { preconnect: realFetch.preconnect },
  );

  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  client.setQueryData(sessionQuery.queryKey, profileFor('administrator'));
  client.setQueryData(settingsQuery.queryKey, stored);
  client.setQueryData(siteQuery.queryKey, {
    name: 'Example site',
    site_url: 'https://example.org',
    timezone: 'UTC',
    effective_render_mode: 'live',
    automatic_publishing: true,
    languages: [{ code: 'en', name: 'English', direction: 'ltr', url_prefix: '', is_default: true }],
  });
  client.setQueryData(contentModelQuery.queryKey, BUILT_IN_MODEL);
  const root = createRootRoute();
  const page = createRoute({ getParentRoute: () => root, path: '/settings/editorial', component: () => <SettingsPage section="editorial" /> });
  const router = createRouter({ routeTree: root.addChildren([page]), history: createMemoryHistory({ initialEntries: ['/settings/editorial'] }), origin: 'http://admin.test' });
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
  try {
    await settle(() => document.body.textContent?.includes('Allow visitor comments') ?? false, 'the comments settings');
    const enable = labelledControl('switch', 'Allow visitor comments');
    expect(enable.getAttribute('aria-checked')).toBe('false');
    await clickHiddenInput(enable);
    await settle(() => enable.getAttribute('aria-checked') === 'true', 'the enabled switch');

    const posts = labelledControl('checkbox', 'Posts');
    expect(posts.closest('.ui-radio-group')?.querySelectorAll('[role="checkbox"]').length).toBe(2);
    expect(document.body.textContent).toContain('A comment that contains one goes to spam.');
    await clickHiddenInput(posts);
    await settle(() => posts.getAttribute('aria-checked') === 'true', 'the posts checkbox');
    await act(async () => type('textarea[name="comments.blocked_words"]', 'spam\n scam \n'));
    await act(async () => document.querySelector<HTMLFormElement>('form[aria-label="Site settings"]')?.requestSubmit());
    await settle(() => sent.length === 1, 'the settings save');
    expect(sent[0]).toMatchObject({
      updated_at: '2026-12-01T10:00:00Z',
      comments: { enabled: true, types: ['post'], blocked_words: ['spam', 'scam'] },
    });
    await settle(() => client.getQueryData(settingsQuery.queryKey)?.comments.enabled === true, 'the saved settings in the query cache');
    expect(client.getQueryData(settingsQuery.queryKey)?.comments).toEqual({ enabled: true, types: ['post'], blocked_words: ['spam', 'scam'] });
  } finally {
    await act(async () => mounted.unmount());
    host.remove();
    client.clear();
  }
});

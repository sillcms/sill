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

const iconID = '0b6f8a4e-6d1c-4c8e-9a51-3f2a1d7c9e10';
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
  site_icon_id: iconID,
  updated_at: '2026-12-01T10:00:00Z',
};

async function settle(check: () => boolean, what: string) {
  for (let i = 0; i < 100; i++) {
    await act(async () => new Promise((resolve) => setTimeout(resolve, 1)));
    if (check()) return;
  }
  throw new Error(`timed out waiting for ${what}: ${document.body.textContent?.slice(0, 500) ?? ''}`);
}

test('the SEO settings show the chosen site icon and save its removal', async () => {
  const sent: unknown[] = [];
  const requested: string[] = [];
  globalThis.fetch = Object.assign(
    async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      requested.push(url);
      if (url.endsWith(`/api/v1/admin/media/${iconID}`)) {
        return Response.json({ data: { id: iconID, filename: 'mark.png' } });
      }
      if (url.endsWith('/api/v1/admin/settings') && init?.method === 'PUT') {
        const body = JSON.parse(String(init.body));
        sent.push(body);
        return Response.json({ data: { ...stored, site_icon_id: body.site_icon_id, updated_at: '2026-12-01T11:00:00Z' }, home_redirects: [] });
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
  const page = createRoute({ getParentRoute: () => root, path: '/settings/seo', component: () => <SettingsPage section="seo" /> });
  const router = createRouter({ routeTree: root.addChildren([page]), history: createMemoryHistory({ initialEntries: ['/settings/seo'] }), origin: 'http://admin.test' });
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
    await settle(() => document.body.textContent?.includes('Site icon') ?? false, 'the site icon field');
    await settle(() => document.body.textContent?.includes('mark.png') ?? false, 'the icon file name');
    const iconField = [...document.querySelectorAll('.ui-field')].find((field) => field.textContent?.includes('Site icon'));
    const change = iconField ? [...iconField.querySelectorAll('button')].find((button) => button.textContent === 'Change…') : undefined;
    if (!change) throw new Error('the site icon Change button is not rendered');
    await act(async () => change.click());
    await settle(() => requested.some((url) => url.includes('/api/v1/admin/media?')), 'the icon picker media list');
    const list = requested.find((url) => url.includes('/api/v1/admin/media?')) ?? '';
    expect(new URLSearchParams(list.split('?')[1]).get('mime')).toBe('image/png');
    const remove = [...document.querySelectorAll('button')].find((button) => button.textContent === 'Remove');
    if (!remove) throw new Error('the site icon Remove button is not rendered');
    await act(async () => remove.click());
    await act(async () => document.querySelector<HTMLFormElement>('form[aria-label="Site settings"]')?.requestSubmit());
    await settle(() => sent.length === 1, 'the settings save');
    expect(sent[0]).toMatchObject({ updated_at: '2026-12-01T10:00:00Z', site_icon_id: null });
  } finally {
    await act(async () => mounted.unmount());
    host.remove();
    client.clear();
  }
});

/// <reference types="bun" />
import { capabilitiesFor, editsOwnPublished } from './test-capabilities';
import { expect, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from '@tanstack/react-router';
import { renderToStaticMarkup } from 'react-dom/server';
import { type Profile, sessionQuery } from './api';
import { siteQuery } from './nav';
import { cacheKinds, type SiteSettings, settingsQuery } from './settings';
import { Route as SettingsRoute, settingsLoader } from './routes/_app/settings/index';
import { Route as SeoRoute } from './routes/_app/settings/seo';
import { Route as EditorialRoute } from './routes/_app/settings/editorial';
import { Route as PublishingRoute } from './routes/_app/settings/publishing';
import { Route as CacheRoute } from './routes/_app/settings/cache';
import type { SettingsSection } from './settings-sections';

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
    agent_settings: { ai_policy: {}, ai_crawlers: {}, surfaces: {}, json_ld: {} },
    ai_policy_default: { search: true, ai_input: true, ai_train: false },
    languages: {
      en: { site_name: 'Example site', tagline: 'News', description: 'The example site', home_entry_id: null },
      fr: { site_name: 'Site français', tagline: '', description: '', home_entry_id: null },
    },
    ...extra,
  };
}

async function renderPage(role: Profile['role'], section: SettingsSection = 'general', stored: Partial<SiteSettings> = {}): Promise<string> {
  const client = new QueryClient();
  client.setQueryData(sessionQuery.queryKey, profile(role));
  client.setQueryData(settingsQuery.queryKey, settings(stored));
  client.setQueryData(siteQuery.queryKey, {
    name: 'Example site',
    site_url: 'https://example.org',
    timezone: 'UTC',
    effective_render_mode: 'live',
    automatic_publishing: true,
    languages: [
      { code: 'en', name: 'English', direction: 'ltr', url_prefix: '', is_default: true },
      { code: 'ar', name: 'العربية', direction: 'rtl', url_prefix: 'ar', is_default: false },
    ],
  });
  const routes = { general: SettingsRoute, seo: SeoRoute, editorial: EditorialRoute, publishing: PublishingRoute, cache: CacheRoute };
  const component = routes[section].options.component;
  if (!component) throw new Error('the settings route has no component');
  const root = createRootRoute();
  const page = createRoute({ getParentRoute: () => root, path: '/settings', component });
  const router = createRouter({
    routeTree: root.addChildren([page]),
    history: createMemoryHistory({ initialEntries: ['/settings'] }),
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

test('the administrator sees the stored settings and a section for each active language', async () => {
  const html = await renderPage('administrator');
  expect(html).toContain('name="site_url"');
  expect(html).toContain('name="languages.en.site_name"');
  expect(html).toContain('dir="auto"');
  expect(html).toContain('English (en)');
  expect(html).toContain('العربية (ar)');
  expect(html).not.toContain('name="languages.fr.site_name"');
  expect(html).toContain('Manage languages');
  expect(html).not.toContain('Require approval before publishing');
  expect(html).not.toContain('Currently effective: live');
  expect(html).not.toContain('name="robots_txt"');
  expect(html).toContain('name="timezone"');
});

test('SEO defaults has descriptions, share settings and templates, without unrelated settings', async () => {
  const html = await renderPage('administrator', 'seo');
  expect(html).toContain('<h1>SEO defaults</h1>');
  expect(html).toContain('name="languages.ar.description"');
  expect(html).toContain('name="robots_txt"');
  expect(html).toContain('name="seo_templates.post.title"');
  expect(html).not.toContain('name="languages.en.site_name"');
  expect(html).not.toContain('name="timezone"');
  expect(html).not.toContain('Require approval before publishing');
});

test('editorial and publishing have their own working controls', async () => {
  const editorial = await renderPage('administrator', 'editorial');
  expect(editorial).toContain('<h1>Editorial</h1>');
  expect(editorial).toContain('Require approval before publishing');
  expect(editorial).toContain('name="writing_brief"');
  expect(editorial).toContain('Allow visitor comments');
  expect(editorial).toContain('Approved comments show on the site. Visitors write them in a form linked below each open entry; every comment waits for a moderator.');
  expect(editorial).toContain('Blocked words');
  expect(editorial).toContain('name="comments.blocked_words"');
  expect(editorial).not.toContain('Scheduled publishing');
  const publishing = await renderPage('administrator', 'publishing');
  expect(publishing).toContain('<h1>Publishing</h1>');
  expect(publishing).toContain('Scheduled publishing');
  expect(publishing).toContain('Currently effective: live');
  expect(publishing).toContain('Post language fallback');
  expect(publishing).not.toContain('Maintenance mode');
});

test('the cache section shows each lifetime with its default, and what a static site uses of it', async () => {
  const stored: Partial<SiteSettings> = { cache_lifetime_seconds: { entries: 7200 }, cache_lifetime_default_seconds: { entries: 3600, feeds: 300 } };
  const html = await renderPage('administrator', 'cache', stored);
  expect(html).toContain('<h1>Cache</h1>');
  for (const { kind, label } of cacheKinds) {
    expect(html).toContain(`name="cache_lifetime_seconds.${kind}"`);
    expect(html).toContain(label);
  }
  expect(html).toContain('Now 2 hours. Default: 1 hour.');
  expect(html).toContain('placeholder="Default: 300"');
  expect(html).not.toContain('name="robots_txt"');
  expect(html).not.toContain('served from a static build');
  expect(await renderPage('administrator', 'cache', { ...stored, effective_render_mode: 'static' })).toContain('served from a static build');
  expect(await renderPage('editor', 'cache', stored)).not.toContain('cache_lifetime_seconds');
});

test('the mobile settings navigation has its own landmark label', async () => {
  const html = await renderPage('administrator');
  expect(html).toContain('aria-label="Site settings sections"');
  expect(html).toContain('aria-label="Choose a site settings section"');
});

test('an editor sees no form or secondary settings navigation on any settings section', async () => {
  for (const section of ['general', 'seo', 'editorial', 'publishing'] as const) {
    const html = await renderPage('editor', section);
    expect(html).toContain('Only administrators can manage settings.');
    expect(html).not.toContain('aria-label="Site settings"');
    expect(html).not.toContain('Site settings sections');
  }
  const client = new QueryClient();
  client.setQueryData(sessionQuery.queryKey, profile('editor'));
  expect(settingsLoader({ context: { queryClient: client } })).toBeUndefined();
});

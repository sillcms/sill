/// <reference types="bun" />
import { expect, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import sitePaths from '../../web/test/site-paths.json';
import { renderToStaticMarkup } from 'react-dom/server';
import { type AgentPreview, entryPublicPath, jsonLdTypes, previewState, searchResultPath, shareImageUrl, socialCard } from './agent-preview';
import { AgentPreviews, PreviewBody } from './agent-previews';
import type { AgentSettings } from './agents';
import { type Entry, entryQuery } from './entries';
import { type AdminLanguage, languagesQuery } from './languages';
import { siteQuery } from './nav';
import type { SiteSettings } from './settings';

const on: AgentSettings = { ai_policy: {}, ai_crawlers: {}, surfaces: {}, json_ld: {} };
const markdownOff: AgentSettings = { ...on, surfaces: { markdown_copies: false } };

function settings(agent: AgentSettings = on): SiteSettings {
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
    agent_settings: agent,
    ai_policy_default: { search: true, ai_input: true, ai_train: false },
    languages: { en: { site_name: 'Example site', tagline: 'News', description: '', home_entry_id: null } },
  };
}

function preview(extra: Partial<AgentPreview>): AgentPreview {
  return { kind: 'markdown', path: '/blog/hello.md', status: 200, truncated: false, ...extra };
}

function lang(code: string, urlPrefix: string, isDefault: boolean): AdminLanguage {
  return { code, name: code, url_prefix: urlPrefix, is_default: isDefault, active: true, direction: 'ltr' };
}

const id = '11111111-1111-4111-8111-111111111111';

function entry(seo: Entry['seo']): Entry {
  return {
    id,
    type: 'post',
    slug: 'hello',
    lang: 'en',
    translation_group: 'g1',
    status: 'published',
    title: 'Hello world',
    body: [],
    seo,
    created_at: '2026-01-01T00:00:00Z',
    updated_at: '2026-01-01T00:00:00Z',
    translation_status: 'done',
    source_changed: false,
    comments_closed: false,
    excerpt: '',
    version: 1,
  };
}

test('jsonLdTypes lists every type in the graph once, in page order', () => {
  const blocks = [
    {
      '@context': 'https://schema.org',
      '@graph': [{ '@type': 'WebSite' }, { '@type': 'Organization' }, { '@type': ['BlogPosting', 'WebSite'] }, { '@type': 'BreadcrumbList' }],
    },
    [{ '@type': 'Person' }],
    'not an object',
  ];
  expect(jsonLdTypes(blocks)).toEqual(['WebSite', 'Organization', 'BlogPosting', 'BreadcrumbList', 'Person']);
});

test('the stored switch, not the 404, decides that a file is switched off', () => {
  expect(previewState('markdown', preview({ status: 404 }), markdownOff)).toEqual({ state: 'off', status: 404 });
  expect(previewState('markdown', preview({ status: 404 }), on)).toEqual({ state: 'failed', message: 'The site answered 404.' });
  expect(previewState('llms', preview({ kind: 'llms', status: 404 }), { ...on, surfaces: { llms_txt: false } }).state).toBe('off');
  expect(previewState('jsonld', preview({ kind: 'jsonld', status: 0, error: 'not_reachable' }), on).state).toBe('unreachable');
});

test('the social card uses the SEO title, description and share image, falling back like the SEO tab', () => {
  const s = settings();
  expect(socialCard(entry({ title: 'SEO title', description: 'SEO text', og_image: '/media/share.jpg' }), s)).toEqual({
    title: 'SEO title',
    description: 'SEO text',
    image: '/media/share.jpg',
  });
  expect(socialCard(entry({}), s)).toEqual({ title: 'Hello world', description: 'News', image: '' });
});

test('a switched-off Markdown copy says so and shows the status', () => {
  const html = renderToStaticMarkup(<PreviewBody kind="markdown" preview={preview({ status: 404, body: 'Not found' })} settings={settings(markdownOff)} />);
  expect(html).toContain('Switched off in Agents settings');
  expect(html).toContain('/blog/hello.md answered 404');
  expect(html).not.toContain('Not found');
});

test('a fetched file is shown as text, never as HTML, with a note when cut off', () => {
  const html = renderToStaticMarkup(
    <PreviewBody kind="markdown" preview={preview({ body: '# Hi <script>alert(1)</script>', truncated: true })} settings={settings()} />,
  );
  expect(html).toContain('&lt;script&gt;');
  expect(html).not.toContain('<script>');
  expect(html).toContain('cut off at 256 KB');
});

test('an unreachable site shows Not reachable', () => {
  const html = renderToStaticMarkup(<PreviewBody kind="llms" preview={preview({ kind: 'llms', path: '/llms.txt', status: 0, error: 'not_reachable' })} settings={settings()} />);
  expect(html).toContain('Not reachable');
});

test('the JSON-LD tab lists the graph types and the parsed JSON', () => {
  const block = { '@graph': [{ '@type': 'WebSite' }, { '@type': 'BlogPosting', headline: '<b>x</b>' }] };
  const html = renderToStaticMarkup(<PreviewBody kind="jsonld" preview={preview({ kind: 'jsonld', path: '/blog/hello/', json_ld: [block] })} settings={settings()} />);
  expect(html).toContain('WebSite');
  expect(html).toContain('BlogPosting');
  expect(html).toContain('&lt;b&gt;x&lt;/b&gt;');
});

test('the picked entry shows its search result from the SEO fields', () => {
  const client = new QueryClient();
  client.setQueryData(siteQuery.queryKey, { name: 'Example site', site_url: 'https://example.org', timezone: 'UTC', effective_render_mode: 'live', automatic_publishing: true, languages: [] });
  client.setQueryData(languagesQuery.queryKey, [lang('en', '', true)]);
  client.setQueryData(entryQuery(id).queryKey, entry({ title: 'SEO title', description: 'SEO text' }));
  const html = renderToStaticMarkup(
    <QueryClientProvider client={client}>
      <AgentPreviews settings={settings()} entryId={id} onEntryChange={() => {}} tab="search" onTabChange={() => {}} />
    </QueryClientProvider>,
  );
  expect(html).toContain('Previews');
  expect(html).toContain('example.org › blog › hello');
  expect(html).not.toContain('example.org › hello');
  expect(html).toContain('SEO title');
  expect(html).toContain('SEO text');
});

test('the public path has the type base, the language prefix and a trailing slash', () => {
  const langs = [lang('en', '', true), lang('fr', 'fr', false)];
  expect(entryPublicPath({ type: 'post', slug: 'hello', lang: 'en' }, langs)).toBe('/blog/hello/');
  expect(entryPublicPath({ type: 'post', slug: 'bonjour', lang: 'fr' }, langs)).toBe('/fr/blog/bonjour/');
  expect(entryPublicPath({ type: 'page', slug: 'about', lang: 'fr' }, langs)).toBe('/fr/about/');
  expect(entryPublicPath({ type: 'page', slug: 'home', lang: 'fr' }, langs)).toBe('/fr/');
  expect(searchResultPath('https://example.org', '/fr/blog/bonjour/')).toBe('example.org › fr › blog › bonjour');
});

test('a localized entry shows its prefixed public path', () => {
  const client = new QueryClient();
  client.setQueryData(siteQuery.queryKey, { name: 'Example site', site_url: 'https://example.org', timezone: 'UTC', effective_render_mode: 'live', automatic_publishing: true, languages: [] });
  client.setQueryData(languagesQuery.queryKey, [lang('fr', 'fr', false)]);
  client.setQueryData(entryQuery(id).queryKey, { ...entry({}), lang: 'fr', slug: 'bonjour' });
  const html = renderToStaticMarkup(
    <QueryClientProvider client={client}>
      <AgentPreviews settings={settings()} entryId={id} onEntryChange={() => {}} tab="search" onTabChange={() => {}} />
    </QueryClientProvider>,
  );
  expect(html).toContain('example.org › fr › blog › bonjour');
});

test('the configured homepage shows the language root as its address', () => {
  const client = new QueryClient();
  client.setQueryData(siteQuery.queryKey, { name: 'Example site', site_url: 'https://example.org', timezone: 'UTC', effective_render_mode: 'live', automatic_publishing: true, languages: [] });
  client.setQueryData(languagesQuery.queryKey, [lang('en', '', true), lang('fr', 'fr', false)]);
  client.setQueryData(entryQuery(id).queryKey, { ...entry({}), lang: 'fr', slug: 'bonjour' });
  const site = settings();
  const language = { site_name: 'Site', tagline: '', description: '' };
  const html = renderToStaticMarkup(
    <QueryClientProvider client={client}>
      <AgentPreviews
        settings={{ ...site, languages: { ...site.languages, fr: { ...language, home_entry_id: id } } }}
        entryId={id}
        onEntryChange={() => {}}
        tab="search"
        onTabChange={() => {}}
      />
    </QueryClientProvider>,
  );
  expect(html).toContain('example.org › fr<');
  expect(html).not.toContain('bonjour');
});

function localizedSearchTab(client: QueryClient): string {
  client.setQueryData(siteQuery.queryKey, { name: 'Example site', site_url: 'https://example.org', timezone: 'UTC', effective_render_mode: 'live', automatic_publishing: true, languages: [] });
  client.setQueryData(entryQuery(id).queryKey, { ...entry({}), lang: 'fr', slug: 'bonjour' });
  return renderToStaticMarkup(
    <QueryClientProvider client={client}>
      <AgentPreviews settings={settings()} entryId={id} onEntryChange={() => {}} tab="search" onTabChange={() => {}} />
    </QueryClientProvider>,
  );
}

test('the address waits while the languages load instead of guessing a path', () => {
  const html = localizedSearchTab(new QueryClient());
  expect(html).toContain('Loading address…');
  expect(html).not.toContain('example.org › blog › bonjour');
});

test('the address says unavailable when the languages fail to load', () => {
  // A failed query with no data would retry on mount and read as pending.
  const client = new QueryClient({ defaultOptions: { queries: { retryOnMount: false } } });
  client
    .getQueryCache()
    .build(client, { queryKey: languagesQuery.queryKey })
    .setState({ status: 'error', error: new Error('down'), fetchStatus: 'idle', errorUpdateCount: 1 });
  const html = localizedSearchTab(client);
  expect(html).toContain('Address unavailable');
  expect(html).not.toContain('example.org › blog › bonjour');
});

test('a draft picked through ?preview= gets no tabs content and no fetches', () => {
  const client = new QueryClient();
  client.setQueryData(entryQuery(id).queryKey, { ...entry({}), status: 'draft' });
  const html = renderToStaticMarkup(
    <QueryClientProvider client={client}>
      <AgentPreviews settings={settings()} entryId={id} onEntryChange={() => {}} tab="jsonld" onTabChange={() => {}} />
    </QueryClientProvider>,
  );
  expect(html).toContain('not published');
  expect(html).not.toContain('Fetching from the public site');
});

test('a root-relative share image resolves against the public site', () => {
  expect(shareImageUrl('/media/share.jpg', 'https://example.org/')).toBe('https://example.org/media/share.jpg');
  expect(shareImageUrl('https://cdn.example/x.jpg', 'https://example.org')).toBe('https://cdn.example/x.jpg');
  expect(shareImageUrl('/media/share.jpg', '')).toBeUndefined();
  expect(shareImageUrl('', 'https://example.org')).toBe('');
});

test('a document-relative or protocol-relative share image never resolves against the admin', () => {
  expect(shareImageUrl('media/share.jpg', 'https://example.org')).toBe('https://example.org/media/share.jpg');
  expect(shareImageUrl('./media/share.jpg', 'https://example.org')).toBe('https://example.org/media/share.jpg');
  expect(shareImageUrl('//cdn.example/x.jpg', 'https://example.org')).toBe('https://cdn.example/x.jpg');
  expect(shareImageUrl('media/share.jpg', undefined)).toBeUndefined();
});

test('the social card loads a root-relative share image from the public site', () => {
  const client = new QueryClient();
  client.setQueryData(siteQuery.queryKey, { name: 'Example site', site_url: 'https://example.org', timezone: 'UTC', effective_render_mode: 'live', automatic_publishing: true, languages: [] });
  client.setQueryData(entryQuery(id).queryKey, entry({ og_image: '/media/share.jpg' }));
  const html = renderToStaticMarkup(
    <QueryClientProvider client={client}>
      <AgentPreviews settings={settings()} entryId={id} onEntryChange={() => {}} tab="social" onTabChange={() => {}} />
    </QueryClientProvider>,
  );
  expect(html).toContain('<img src="https://example.org/media/share.jpg"');
});

// web/src/lib/site-paths.test.ts and api/internal/redirects/sitepaths_test.go
// check the same cases, so the three copies of the path rule cannot drift apart.
test('the public path matches the cases the API and the site share', () => {
  const langs = sitePaths.languages.map((l) => lang(l.code, l.url_prefix, l.is_default));
  expect(sitePaths.entries.length).toBeGreaterThan(0);
  for (const c of sitePaths.entries) {
    expect(entryPublicPath({ type: c.type === 'post' ? 'post' : 'page', slug: c.slug, lang: c.lang }, langs, c.homepage)).toBe(c.path);
  }
});

test('a cut-off response with no JSON-LD says what was searched', () => {
  const html = renderToStaticMarkup(<PreviewBody kind="jsonld" preview={preview({ kind: 'jsonld', path: '/x/', json_ld: [], truncated: true })} settings={settings()} />);
  expect(html).toContain('No JSON-LD found in the first 256 KB');
  expect(html).not.toContain('The page has no JSON-LD');
});

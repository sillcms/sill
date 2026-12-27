/// <reference types="bun" />
import { capabilitiesFor, editsOwnPublished } from './test-capabilities';
import './test-dom';
import { afterEach, expect, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from '@tanstack/react-router';
import { renderToStaticMarkup } from 'react-dom/server';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { type ReadinessResult, readinessQuery } from './agent-readiness';
import { ReadinessPanel } from './agent-readiness-panel';
import { type Profile, sessionQuery } from './api';
import { formatDateTime } from './format';
import { seoCheckQuery } from './seo-check';
import { type SiteSettings, settingsQuery } from './settings';
import { type SignedBot, signedBotsQuery } from './signed-bots';
import { SignedBotsCard } from './routes/_app/settings/agents';
import { settingsLoader } from './routes/_app/settings/index';
import { Route as AgentsRoute } from './routes/_app/settings/agents';

const realFetch = globalThis.fetch;
afterEach(() => {
  globalThis.fetch = realFetch;
  document.body.innerHTML = '';
});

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

async function renderAgents(
  role: Profile['role'],
  stored: Partial<SiteSettings> = {},
  lastRun: ReadinessResult | null = null,
  bots: SignedBot[] = [],
): Promise<string> {
  const client = new QueryClient();
  client.setQueryData(readinessQuery.queryKey, lastRun);
  client.setQueryData(signedBotsQuery.queryKey, bots);
  client.setQueryData(sessionQuery.queryKey, profile(role));
  client.setQueryData(settingsQuery.queryKey, settings(stored));
  client.setQueryData(seoCheckQuery({ flag: undefined, page: 1 }).queryKey, {
    data: [],
    total: 0,
    checked: 2,
    summary: {},
  });
  const component = AgentsRoute.options.component;
  if (!component) throw new Error('the agents route has no component');
  const root = createRootRoute();
  // The same ids as the app's tree, so Route.useSearch() finds its match.
  const app = createRoute({ getParentRoute: () => root, id: '_app' });
  const page = createRoute({
    getParentRoute: () => app,
    path: '/settings/agents',
    // Administrators' loader fetches settings; the cache above stands in for it.
    loader: () => (role === 'administrator' ? undefined : settingsLoader({ context: { queryClient: client } })),
    component,
  });
  const router = createRouter({
    routeTree: root.addChildren([app.addChildren([page])]),
    history: createMemoryHistory({ initialEntries: ['/settings/agents?page=1'] }),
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

const count = (html: string, text: string) => html.split(text).length - 1;

test('with nothing stored each switch shows the server default and says it follows it', async () => {
  const html = await renderAgents('administrator', { ai_policy_default: { search: true, ai_input: false, ai_train: true } });
  expect(count(html, 'Following the server default')).toBe(3);
  expect(html).toContain('Following the server default (on).');
  expect(html).toContain('Following the server default (off).');
  expect(html).toContain('aria-label="Rule for GPTBot"');
  expect(html).toContain('Allowed, follows AI training');
  expect(html).toContain('also asks ordinary search engines');
});

test('a stored switch says it is set here and offers the server default back', async () => {
  const html = await renderAgents('administrator', {
    agent_settings: { ai_policy: { ai_train: true }, ai_crawlers: { GPTBot: 'block' }, surfaces: {}, json_ld: {} },
  });
  expect(count(html, 'Following the server default')).toBe(2);
  expect(html).toContain('Set here. Server default: off.');
  expect(html).toContain('Blocked on its own');
  expect(html).toContain('Allowed, follows AI training');
});

test('a user without the settings capability sees no controls', async () => {
  const html = await renderAgents('editor');
  expect(html).toContain('Only administrators can manage settings.');
  expect(html).not.toContain('aria-label="AI usage policy"');
  expect(html).not.toContain('Rule for GPTBot');
  expect(html).not.toContain('Publish llms.txt');
  expect(html).not.toContain('role="switch"');
  // The site check follows entries:read, which an editor has.
  expect(html).toContain('Search and AI search');
  expect(html).not.toContain('may not read entries');
});

test('the production loader leaves the site check rendering for an editor and an author', async () => {
  for (const role of ['editor', 'author'] as const) {
    const html = await renderAgents(role);
    expect(html).toContain('Search and AI search');
    expect(html).toContain('0 entries to fix');
  }
});

test('each card switch shows its effect when off and a View link to its file', async () => {
  const html = await renderAgents('administrator');
  for (const label of ['Serve Markdown copies', 'Publish llms.txt', 'Include full text', 'Publish AGENTS.md', 'Breadcrumbs', 'Publish sitemap.md', 'Answer searches from agents']) {
    expect(html).toContain(label);
  }
  expect(html).toContain('Off: /llms.txt answers 404');
  expect(count(html, 'Safe to turn off')).toBe(4);
  expect(html).toMatch(/<div class="ag-switch-row"><label[^>]*>.*Publish llms\.txt<\/label><a href="https:\/\/example\.org\/llms\.txt"/);
  expect(html).toContain('href="https://example.org/llms-full.txt"');
  expect(html).toContain('href="https://example.org/.well-known/search?q=hello"');
  expect(count(html, 'role="switch"')).toBe(3 + 10);
});

test('a switched-off file shows Off rather than not reachable', async () => {
  const html = await renderAgents('administrator', {
    agent_settings: { ai_policy: {}, ai_crawlers: {}, surfaces: { llms_txt: false }, json_ld: {} },
  });
  const llms = html.slice(html.indexOf('id="ag-llms-txt"'), html.indexOf('id="ag-agents-md"'));
  expect(llms).toContain('>Off<');
  expect(llms).not.toContain('Not reachable');
});

test('the Cloudflare section shows four cards with cost, risk, the checked date and sources', async () => {
  const html = await renderAgents('administrator');
  const section = html.slice(html.indexOf('id="ag-cf-title"'));
  for (const id of ['search-for-agents', 'markdown-for-agents', 'ai-crawl-control', 'pay-per-crawl']) {
    const start = section.indexOf(`id="ag-cf-${id}"`);
    expect(start).toBeGreaterThan(-1);
    const card = section.slice(start, section.indexOf('</article>', start));
    expect(card).toContain('<dt>Cost</dt>');
    expect(card).toContain('<dt>Risk</dt>');
    expect(card).toContain('Figures checked 2026-12-19.');
    expect(card).toMatch(/href="https:\/\/(developers|blog)\.cloudflare\.com\//);
  }
  expect(section).toContain(
    '1,000 semantic and 1,000 full-text queries a month are included, then $0.75 per 1,000 semantic queries and $0.10 per 1,000 full-text queries',
  );
});

test('a user without the settings capability sees no Cloudflare section', async () => {
  const html = await renderAgents('editor');
  expect(html).not.toContain('id="ag-cf-title"');
});

const lastRun: ReadinessResult = {
  score: 67,
  passed: 2,
  total: 3,
  target: 'https://example.org',
  ran_at: '2026-12-19T10:00:00Z',
  checks: [
    { id: 'robots-txt', title: 'robots.txt', status: 'pass', meaning: 'Crawlers read robots.txt first.', fix: 'Serve /robots.txt.', message: 'Found 3 groups.' },
    { id: 'llms-txt', title: 'llms.txt', status: 'fail', meaning: 'A guide for language models.', fix: 'Switch llms.txt on.', message: 'The site sent <script>alert(1)</script>' },
    { id: 'x-robots-tag', title: 'No blocking X-Robots-Tag', status: 'pass', meaning: 'A noindex header hides the page.', fix: 'Remove it.', message: '' },
  ],
};

test('before the first run the score says Not run yet and offers Run', async () => {
  const html = await renderAgents('administrator');
  expect(html).toContain('Readiness score');
  expect(html).toContain('Not run yet');
  expect(html).toMatch(/<button[^>]*>Run<\/button>/);
});

test('the last run shows the score, the time and each check by group', async () => {
  const html = await renderAgents('administrator', {}, lastRun);
  expect(html).toContain('67<span class="ag-score-of">/100</span>');
  expect(html).toContain('2 of 3 checks pass. Checked ');
  expect(html).toContain('against https://example.org.');
  expect(html).toMatch(/<button[^>]*>Run again<\/button>/);
  const headings = ['What agents may do', 'What agents can read'].map((title) => html.indexOf(`<h3>${title}</h3>`));
  expect(headings).not.toContain(-1);
  expect(headings).toEqual([...headings].sort((a, b) => a - b));
  expect(html).toContain('Switch llms.txt on.');
  // Only the failing check links to its card, and the card has that id.
  expect(count(html, 'How to fix')).toBe(1);
  expect(html).toContain('href="#ag-card-llms-txt"');
  expect(html).toContain('id="ag-card-llms-txt"');
});

test('a check message from the site renders as text, not HTML', async () => {
  const html = await renderAgents('administrator', {}, lastRun);
  expect(html).toContain('The site sent &lt;script&gt;alert(1)&lt;/script&gt;');
  expect(html).not.toContain('<script>alert(1)</script>');
});

test('a user without the settings capability sees no readiness score', async () => {
  const html = await renderAgents('editor', {}, lastRun);
  expect(html).not.toContain('Readiness score');
});

const botsCard = (html: string) => {
  const title = html.indexOf('id="ag-bots-title"');
  const start = html.lastIndexOf('<article', title);
  const end = html.indexOf('</article>', title);
  if (title === -1 || start === -1 || end === -1) throw new Error('the signed bots card is not rendered');
  return html.slice(start, end + '</article>'.length);
};

test('with no signed bots seen the card shows the empty state and the explainer', async () => {
  const card = botsCard(await renderAgents('administrator'));
  expect(card).toContain('No signed bots seen in the last 30 days');
  expect(card).toContain('sign each request with Web Bot Auth');
  expect(card).toContain('so the names are unverified');
  expect(card).toContain('href="https://datatracker.ietf.org/doc/draft-meunier-web-bot-auth-architecture/"');
  expect(card).not.toContain('Not built yet');
});

test('a signed bot shows its unverified name, last seen time, count and last answer', async () => {
  const card = botsCard(
    await renderAgents('administrator', {}, null, [
      {
        agent: '<b>crawler.example</b>',
        key_id: '<span>poqkLGiym</span>',
        first_seen: '2026-12-18T10:00:00Z',
        last_seen: '2026-12-19T12:30:00Z',
        count: 1234,
        last_treatment: 'rate_limited',
      },
    ]),
  );
  expect(card).not.toContain('No signed bots seen');
  expect(card).toContain('Bot (unverified)');
  // The name is self-declared, so it renders as text, never as markup or a link.
  expect(card).toContain('&lt;b&gt;crawler.example&lt;/b&gt;');
  expect(card).not.toContain('href="https://crawler.example');
  expect(card).toContain('&lt;span&gt;poqkLGiym&lt;/span&gt;');
  const parsed = new DOMParser().parseFromString(card, 'text/html');
  const tbody = parsed.querySelector('tbody');
  expect(tbody).not.toBeNull();
  if (!tbody) throw new Error('the signed bots card has no table body');
  expect(tbody.querySelectorAll('a').length).toBe(0);
  expect(card).toContain(formatDateTime('2026-12-19T12:30:00Z'));
  expect(card).toContain((1234).toLocaleString());
  expect(card).toContain('Rate limited');
});

test('a user without the settings capability sees no signed bots card', async () => {
  for (const role of ['editor', 'author'] as const) {
    const html = await renderAgents(role);
    expect(html).not.toContain('id="ag-bots-title"');
    expect(html).not.toContain('Signed bots');
  }
});

async function settle(check: () => boolean, what: string) {
  for (let i = 0; i < 100; i++) {
    await act(async () => new Promise((resolve) => setTimeout(resolve, 1)));
    if (check()) return;
  }
  throw new Error(`timed out waiting for ${what}`);
}

test('a failing check with no card here says that no setting changes it', async () => {
  const failing = lastRun.checks.map((c) => ({ ...c, status: 'fail' as const }));
  const html = await renderAgents('administrator', {}, { ...lastRun, checks: failing });
  expect(count(html, 'How to fix')).toBe(2);
  expect(html).toContain('Remove it. No setting in the admin changes this.');
  expect(count(html, 'No setting in the admin changes this.')).toBe(1);
});

test('Run goes from the 404 of a site never checked, through the busy state, to the score and the cooldown', async () => {
  const calls: string[] = [];
  let answerRun: (r: Response) => void = () => {};
  globalThis.fetch = Object.assign(
    async (input: RequestInfo | URL, init?: RequestInit) => {
      const call = `${init?.method ?? 'GET'} ${String(input)}`;
      calls.push(call);
      if (call === 'GET /api/v1/admin/agent-readiness') return Response.json({ detail: 'no run yet' }, { status: 404 });
      if (call !== 'POST /api/v1/admin/agent-readiness/run') throw new Error(`unexpected ${call}`);
      return new Promise<Response>((resolve) => {
        answerRun = resolve;
      });
    },
    { preconnect: realFetch.preconnect },
  );
  const client = new QueryClient();
  const host = document.createElement('div');
  document.body.append(host);
  const mounted = createRoot(host);
  const run = () => {
    const found = host.querySelector('button');
    if (!found) throw new Error('no run button');
    return found;
  };
  try {
    await act(async () => {
      mounted.render(
        <QueryClientProvider client={client}>
          <ReadinessPanel />
        </QueryClientProvider>,
      );
    });
    await settle(() => host.textContent?.includes('Not run yet') === true, 'the empty state');
    expect(run().textContent).toBe('Run');

    await act(async () => run().click());
    await settle(() => run().textContent === 'Running…', 'the busy state');
    expect(run().getAttribute('aria-disabled')).toBe('true');
    expect(host.querySelector('section')?.getAttribute('aria-busy')).toBe('true');
    await act(async () => run().click());
    await act(async () => answerRun(Response.json({ data: lastRun })));
    await settle(() => run().textContent === 'Run again', 'the result');
    expect(host.textContent).toContain('67/100');
    expect(calls.filter((c) => c.startsWith('POST'))).toHaveLength(1);

    await act(async () => run().click());
    await settle(() => run().textContent === 'Running…', 'the second run');
    await act(async () => answerRun(Response.json({ detail: 'too many' }, { status: 429, headers: { 'Retry-After': '42' } })));
    await settle(() => host.querySelector('[role="alert"]') !== null, 'the refusal');
    expect(host.querySelector('[role="alert"]')?.textContent).toBe('Try again in 42 seconds.');
    expect(host.textContent).toContain('67/100');
    expect(run().disabled).toBe(false);
  } finally {
    await act(async () => mounted.unmount());
    host.remove();
  }
});

test('a failed refresh keeps the cached signed bots and warns that they may be stale', async () => {
  const bot: SignedBot = {
    agent: 'crawler.example',
    key_id: 'key-1',
    first_seen: '2026-12-18T10:00:00Z',
    last_seen: '2026-12-19T12:30:00Z',
    count: 12,
    last_treatment: 'served',
  };
  globalThis.fetch = Object.assign(async () => Response.json({ detail: 'boom' }, { status: 500 }), { preconnect: realFetch.preconnect });
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  client.setQueryData(signedBotsQuery.queryKey, [bot]);
  const host = document.createElement('div');
  document.body.append(host);
  const mounted = createRoot(host);
  try {
    await act(async () => {
      mounted.render(
        <QueryClientProvider client={client}>
          <SignedBotsCard />
        </QueryClientProvider>,
      );
    });
    expect(host.textContent).toContain('crawler.example');
    await act(async () => client.invalidateQueries({ queryKey: signedBotsQuery.queryKey }));
    await settle(() => host.textContent?.includes('Could not refresh signed bots') === true, 'the stale-refresh warning');
    expect(host.textContent).toContain('crawler.example');
    expect(host.textContent).toContain('The rows shown may be out of date.');
    expect(host.querySelector('table')).not.toBeNull();
  } finally {
    await act(async () => mounted.unmount());
    host.remove();
  }
});

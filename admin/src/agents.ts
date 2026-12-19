import { queryOptions } from '@tanstack/react-query';
import type { components, operations } from '../../web/src/lib/api/admin-schema';
import { api } from './api';

export type AgentSettings = components['schemas']['AgentSettings'];
export type SurfaceKey = keyof NonNullable<AgentSettings['surfaces']>;
export type JsonLdKey = keyof NonNullable<AgentSettings['json_ld']>;
export const surfaceKeys = ['markdown_copies', 'llms_txt', 'llms_full_txt', 'agents_md', 'sitemap_md', 'search_for_agents'] as const satisfies readonly SurfaceKey[];
export const jsonLdKeys = ['organization', 'website', 'article', 'breadcrumbs'] as const satisfies readonly JsonLdKey[];

// What the site does with a switch the settings leave unset: surfaceOn and
// jsonLdOn in web/src/lib/agentswitches.ts, and searchForAgents in
// api/internal/sitecache/discovery.go. agents.test.ts checks the web side.
export const switchDefaults: { surfaces: Record<SurfaceKey, boolean>; json_ld: Record<JsonLdKey, boolean> } = {
  surfaces: { markdown_copies: true, llms_txt: true, llms_full_txt: true, agents_md: true, sitemap_md: true, search_for_agents: false },
  json_ld: { organization: true, website: true, article: true, breadcrumbs: true },
};

// A switch on a card. `main` switches turn the whole card off when all are off;
// `preview` is the public file the switch controls.
export type AgentSwitch = ({ group: 'surfaces'; key: SurfaceKey } | { group: 'json_ld'; key: JsonLdKey }) & {
  label: string;
  off: string;
  main?: boolean;
  preview?: string;
};

export function switchOn(settings: AgentSettings, sw: AgentSwitch): boolean {
  return sw.group === 'surfaces'
    ? (settings.surfaces?.[sw.key] ?? switchDefaults.surfaces[sw.key])
    : (settings.json_ld?.[sw.key] ?? switchDefaults.json_ld[sw.key]);
}

const repo = 'https://github.com/sillcms/sill/blob/main/';

// A card's status comes from a probe of its public URL, from a stored switch,
// or is fixed until the slice that builds it lands.
export type AgentCard = {
  id: string;
  title: string;
  does: string;
  serves: string;
  source: string;
  probe?: string;
  extra?: string[];
  status?: 'on' | 'not-built';
  stored?: (settings: AgentSettings) => StoredRow[];
  switches?: AgentSwitch[];
};

export type StoredRow = { label: string; value: string };

function yesNo(value: boolean | undefined, yes = 'On', no = 'Off'): string {
  if (value === undefined) return 'Default';
  return value ? yes : no;
}

export const agentCards: AgentCard[] = [
  {
    id: 'ai-policy',
    title: 'AI usage policy',
    does: 'Tells AI companies whether they may use your pages for search, for answering a person\'s question and for training. It is written into robots.txt and the TDM reservation file.',
    serves: 'AI crawlers and the companies behind them.',
    probe: '/robots.txt',
    extra: ['/.well-known/tdmrep.json'],
    source: 'docs/guides/ai-policy.md',
    stored: (s) => [
      { label: 'AI search', value: yesNo(s.ai_policy?.search, 'Allowed', 'Not allowed') },
      { label: 'AI input', value: yesNo(s.ai_policy?.ai_input, 'Allowed', 'Not allowed') },
      { label: 'AI training', value: yesNo(s.ai_policy?.ai_train, 'Allowed', 'Not allowed') },
    ],
  },
  {
    id: 'crawler-rules',
    title: 'Crawler rules',
    does: 'Allows or blocks single AI crawlers by name, overriding the policy above. Each rule becomes a block in robots.txt.',
    serves: 'Named crawlers such as GPTBot or ClaudeBot.',
    probe: '/robots.txt',
    source: 'web/src/lib/aipolicy.ts',
    stored: (s) => {
      const rules = Object.entries(s.ai_crawlers ?? {});
      if (rules.length === 0) return [{ label: 'Rules', value: 'Default' }];
      return rules.map(([name, rule]) => ({ label: name, value: rule === 'allow' ? 'Allowed' : 'Blocked' }));
    },
  },
  {
    id: 'signed-bots',
    title: 'Signed bots',
    does: 'Recognises crawlers that sign their requests, so a real bot can be told from one using its name. Settings for it arrive in a later release.',
    serves: 'Crawlers that sign requests with Web Bot Auth.',
    status: 'not-built',
    source: 'api/internal/botauth/verify.go',
  },
  {
    id: 'markdown-copies',
    title: 'Markdown copies',
    does: 'Serves a plain Markdown copy of every page at the same address with .md on the end. Agents read it without the menus and scripts of the page.',
    serves: 'AI assistants and agents reading a single page.',
    source: 'web/src/pages/[...path].md.ts',
    switches: [
      {
        group: 'surfaces',
        key: 'markdown_copies',
        label: 'Serve Markdown copies',
        off: 'Off: every .md address answers 404, a request for Markdown gets the HTML page, and llms.txt and sitemap.md link the HTML pages instead.',
        main: true,
      },
    ],
  },
  {
    id: 'llms-txt',
    title: 'llms.txt',
    does: 'A plain-text guide to the site for language models, rebuilt on every publish. llms-full.txt adds the full text of each entry.',
    serves: 'Language models and the tools built on them.',
    probe: '/llms.txt',
    extra: ['/llms-full.txt'],
    source: 'web/src/pages/llms.txt.ts',
    switches: [
      { group: 'surfaces', key: 'llms_txt', label: 'Publish llms.txt', off: 'Off: /llms.txt answers 404 and AGENTS.md stops listing it.', main: true, preview: '/llms.txt' },
      { group: 'surfaces', key: 'llms_full_txt', label: 'Include full text', off: 'Off: /llms-full.txt answers 404 and AGENTS.md stops listing it.', preview: '/llms-full.txt' },
    ],
  },
  {
    id: 'agents-md',
    title: 'AGENTS.md',
    does: 'Explains to coding agents how to read and write this site: its APIs, formats and rules. It is built from the site settings.',
    serves: 'Coding agents working on or with the site.',
    probe: '/AGENTS.md',
    source: 'web/src/pages/AGENTS.md.ts',
    switches: [{ group: 'surfaces', key: 'agents_md', label: 'Publish AGENTS.md', off: 'Off: /AGENTS.md answers 404.', main: true, preview: '/AGENTS.md' }],
  },
  {
    id: 'api-catalog',
    title: 'API catalog',
    does: 'A machine-readable list of the public APIs, with the OpenAPI description beside it. Programs find the content, menu and search APIs without setup.',
    serves: 'Developers and agents that call the public API.',
    probe: '/.well-known/api-catalog',
    extra: ['/openapi.json'],
    source: 'api/internal/sitecache/discovery.go',
  },
  {
    id: 'mcp',
    title: 'MCP server',
    does: 'Lets AI assistants such as Claude read and write content through the Model Context Protocol. It runs on the admin API and needs an API token.',
    serves: 'AI assistants acting for an editor.',
    status: 'on',
    source: 'docs/guides/mcp.md',
  },
  {
    id: 'structured-data',
    title: 'Structured data',
    does: 'Adds JSON-LD to each page: the organisation, the website, articles and breadcrumbs. Search engines use it for rich results and AI search to understand the page.',
    serves: 'Search engines and AI search.',
    source: 'web/src/lib/jsonld.ts',
    switches: [
      { group: 'json_ld', key: 'organization', label: 'Organization', off: 'Safe to turn off: pages leave out the Organization block, and the other blocks stop naming it as publisher.', main: true },
      { group: 'json_ld', key: 'website', label: 'WebSite', off: 'Safe to turn off: pages leave out the WebSite block.', main: true },
      { group: 'json_ld', key: 'article', label: 'Page type (article or page)', off: 'Safe to turn off: pages leave out their BlogPosting or WebPage block.', main: true },
      { group: 'json_ld', key: 'breadcrumbs', label: 'Breadcrumbs', off: 'Safe to turn off: pages leave out the BreadcrumbList block.', main: true },
    ],
  },
  {
    id: 'sitemaps',
    title: 'Sitemaps',
    does: 'Lists every published page, one sitemap per language under a sitemap index, with hreflang links between translations. sitemap.md is the same list in Markdown.',
    serves: 'Search engines and agents crawling the whole site.',
    probe: '/sitemap-index.xml',
    extra: ['/sitemap.md'],
    source: 'web/src/pages/sitemap-index.xml.ts',
    switches: [{ group: 'surfaces', key: 'sitemap_md', label: 'Publish sitemap.md', off: 'Off: /sitemap.md answers 404 and AGENTS.md stops listing it. The XML sitemaps stay.', preview: '/sitemap.md' }],
  },
  {
    id: 'search-for-agents',
    title: 'Search for agents',
    does: 'A search address agents can call to find published entries. It gives the same results as the public search and shares its cache and rate limits. The API catalog lists it while it is on.',
    serves: 'AI assistants answering questions about the site.',
    source: 'docs/reference/public-api.md',
    switches: [
      {
        group: 'surfaces',
        key: 'search_for_agents',
        label: 'Answer searches from agents',
        off: 'Off, the default: /.well-known/search answers 404 and the API catalog leaves it out.',
        main: true,
        preview: '/.well-known/search?q=hello',
      },
    ],
  },
];

export function sourceURL(source: string): string {
  return source.startsWith('https://') ? source : repo + source.split('/').map(encodeURIComponent).join('/');
}

// A card is off when all its main switches are off, stored or by default.
export function storedOff(card: AgentCard, settings: AgentSettings): boolean {
  const main = (card.switches ?? []).filter((sw) => sw.main);
  return main.length > 0 && main.every((sw) => !switchOn(settings, sw));
}

export function publicURL(siteURL: string, path: string): string {
  return siteURL.replace(/\/+$/, '') + path;
}

export type Reach = { state: 'on' } | { state: 'down'; status?: number } | { state: 'unknown' };

type ProbeFetch = (url: string, init: RequestInit) => Promise<Response>;

// The admin runs on another origin than the public site, and most public files
// send no CORS headers, so a readable fetch fails even when the file is there.
// An opaque no-cors fetch still tells a server that answered from one that did
// not; when only that works the status stays unknown rather than "down".
export async function probe(url: string, fetcher: ProbeFetch = fetch, signal: AbortSignal | null = null): Promise<Reach> {
  try {
    const res = await fetcher(url, { cache: 'no-store', signal });
    return res.ok ? { state: 'on' } : { state: 'down', status: res.status };
  } catch (err) {
    if (signal?.aborted) throw err;
  }
  try {
    await fetcher(url, { cache: 'no-store', mode: 'no-cors', signal });
    return { state: 'unknown' };
  } catch (err) {
    if (signal?.aborted) throw err;
    return { state: 'down' };
  }
}

export type Reachability = operations['getAgentReachability']['responses'][200]['content']['application/json']['data'];
export type ReachState = Reachability['paths'][string];

// The public site sends no CORS headers on these files, so the API checks
// them from the server and the browser asks it once for all of them.
export const reachabilityQuery = queryOptions({
  queryKey: ['agents', 'reachability'],
  queryFn: async ({ signal }) => (await api<{ data: Reachability }>('/agents/reachability', { signal })).data,
  retry: false,
  staleTime: 30_000,
});

export function reachOf(state: ReachState | undefined): Reach {
  if (state === 'on') return { state: 'on' };
  if (state === 'not_reachable') return { state: 'down' };
  return { state: 'unknown' };
}

export type McpAddress = { state: 'public'; url: string } | { state: 'private' } | { state: 'unknown' };

// /.well-known/mcp exists only when MCP_PUBLIC_URL is set. Only a 404 the
// browser can read confirms the address is private; a reply it hides (no CORS
// header) looks the same for a 404 and for a gateway error, so it stays unknown.
export async function mcpAddress(siteURL: string, fetcher: ProbeFetch = fetch, signal: AbortSignal | null = null): Promise<McpAddress> {
  const url = publicURL(siteURL, '/.well-known/mcp');
  let res: Response;
  try {
    res = await fetcher(url, { cache: 'no-store', signal });
  } catch (err) {
    if (signal?.aborted) throw err;
    return { state: 'unknown' };
  }
  if (res.status === 404) return { state: 'private' };
  if (!res.ok) return { state: 'unknown' };
  const body: unknown = await res.json().catch(() => null);
  const endpoint = firstEndpoint(body);
  return endpoint ? { state: 'public', url: endpoint } : { state: 'unknown' };
}

function firstEndpoint(body: unknown): string | undefined {
  if (typeof body !== 'object' || body === null || !('servers' in body) || !Array.isArray(body.servers)) return undefined;
  const server: unknown = body.servers[0];
  if (typeof server !== 'object' || server === null || !('endpoint' in server)) return undefined;
  return typeof server.endpoint === 'string' ? server.endpoint : undefined;
}

export const mcpAddressQuery = (siteURL: string) =>
  queryOptions({
    queryKey: ['agents', 'mcp', siteURL],
    queryFn: ({ signal }) => mcpAddress(siteURL, fetch, signal),
    retry: false,
    staleTime: 30_000,
  });

// "N of M ready" counts the cards checked against the public site.
export function readiness(reaches: (Reach | undefined)[]): { ready: number; unknown: number; total: number } {
  const count = (state: Reach['state']) => reaches.filter((r) => r?.state === state).length;
  return { ready: count('on'), unknown: count('unknown'), total: reaches.length };
}

import { queryOptions } from '@tanstack/react-query';
import type { components, operations } from '../../web/src/lib/api/admin-schema';
import { api } from './api';

export type AgentSettings = components['schemas']['AgentSettings'];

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
    stored: (s) => [{ label: 'Setting', value: yesNo(s.surfaces?.markdown_copies) }],
  },
  {
    id: 'llms-txt',
    title: 'llms.txt',
    does: 'A plain-text guide to the site for language models, rebuilt on every publish. llms-full.txt adds the full text of each entry.',
    serves: 'Language models and the tools built on them.',
    probe: '/llms.txt',
    extra: ['/llms-full.txt'],
    source: 'web/src/pages/llms.txt.ts',
    stored: (s) => [
      { label: 'llms.txt', value: yesNo(s.surfaces?.llms_txt) },
      { label: 'Full text', value: yesNo(s.surfaces?.llms_full_txt) },
    ],
  },
  {
    id: 'agents-md',
    title: 'AGENTS.md',
    does: 'Explains to coding agents how to read and write this site: its APIs, formats and rules. It is built from the site settings.',
    serves: 'Coding agents working on or with the site.',
    probe: '/AGENTS.md',
    source: 'web/src/pages/AGENTS.md.ts',
    stored: (s) => [{ label: 'Setting', value: yesNo(s.surfaces?.agents_md) }],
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
    stored: (s) => [
      { label: 'Organization', value: yesNo(s.json_ld?.organization) },
      { label: 'WebSite', value: yesNo(s.json_ld?.website) },
      { label: 'Article', value: yesNo(s.json_ld?.article) },
      { label: 'Breadcrumbs', value: yesNo(s.json_ld?.breadcrumbs) },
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
    stored: (s) => [{ label: 'sitemap.md', value: yesNo(s.surfaces?.sitemap_md) }],
  },
  {
    id: 'search-for-agents',
    title: 'Search for agents',
    does: 'A search endpoint agents can call to find entries by meaning. It arrives in a later release.',
    serves: 'AI assistants answering questions about the site.',
    status: 'not-built',
    source: 'https://github.com/sillcms/sill/issues/51',
  },
];

export function sourceURL(source: string): string {
  return source.startsWith('https://') ? source : repo + source.split('/').map(encodeURIComponent).join('/');
}

// A switch stored as false turns a card off; nothing stored means its default (on).
export function storedOff(card: AgentCard, settings: AgentSettings): boolean {
  if (card.id === 'markdown-copies') return settings.surfaces?.markdown_copies === false;
  if (card.id === 'structured-data') {
    const j = settings.json_ld ?? {};
    return j.organization === false && j.website === false && j.article === false && j.breadcrumbs === false;
  }
  return false;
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

type Reachability = operations['getAgentReachability']['responses'][200]['content']['application/json']['data'];
export type ReachState = Reachability[string];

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

// /.well-known/mcp exists only when MCP_PUBLIC_URL is set, and its handler
// always allows any origin. So a reply the browser hides (the site's own 404
// has no CORS header) means the file is not there: the address is private.
export async function mcpAddress(siteURL: string, fetcher: ProbeFetch = fetch, signal: AbortSignal | null = null): Promise<McpAddress> {
  const url = publicURL(siteURL, '/.well-known/mcp');
  let res: Response;
  try {
    res = await fetcher(url, { cache: 'no-store', signal });
  } catch (err) {
    if (signal?.aborted) throw err;
    const reach = await probe(url, fetcher, signal);
    return reach.state === 'unknown' ? { state: 'private' } : { state: 'unknown' };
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

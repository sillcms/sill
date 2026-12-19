import { expect, test } from 'bun:test';
import { existsSync } from 'node:fs';
import { join } from 'node:path';
import { agentCards, jsonLdKeys, mcpAddress, probe, reachOf, readiness, sourceURL, storedOff, surfaceKeys, switchDefaults } from './agents';
import { settingsSections } from './settings-sections';

const root = join(import.meta.dir, '..', '..');

test('the Agents tab comes right after Publishing', () => {
  const ids = settingsSections.map((s) => s.id);
  expect(ids.indexOf('agents')).toBe(ids.indexOf('publishing') + 1);
  expect(settingsSections.find((s) => s.id === 'agents')?.to).toBe('/settings/agents');
});

test('every card links to a source file that exists in the repository', () => {
  for (const card of agentCards) {
    const url = sourceURL(card.source);
    expect(url.startsWith('https://github.com/sillcms/sill/')).toBe(true);
    if (!card.source.startsWith('https://')) expect(existsSync(join(root, card.source))).toBe(true);
  }
  expect(sourceURL('web/src/pages/[...path].md.ts')).toBe(
    'https://github.com/sillcms/sill/blob/main/web/src/pages/%5B...path%5D.md.ts',
  );
});

// Signed bots has its own card below the grid (#627).
test('the cards #51 names are all present', () => {
  expect(agentCards.map((c) => c.id)).toEqual([
    'ai-policy', 'crawler-rules', 'markdown-copies', 'llms-txt', 'agents-md',
    'api-catalog', 'mcp', 'structured-data', 'sitemaps', 'search-for-agents',
  ]);
});

const res = (status: number, body = '') => new Response(body, { status });

test('the switch defaults are what the site does with nothing stored', async () => {
  // Loaded by path so the admin type check does not follow the site's imports.
  const sitePath = join(root, 'web', 'src', 'lib', 'agentswitches.ts');
  const { jsonLdOn, surfaceOn } = await import(sitePath);
  for (const key of jsonLdKeys) expect(switchDefaults.json_ld[key]).toBe(jsonLdOn({ agent_settings: {} }, key));
  for (const key of surfaceKeys) {
    if (key !== 'search_for_agents') expect(switchDefaults.surfaces[key]).toBe(surfaceOn({ agent_settings: {} }, key));
  }
  // The front door reads this one (sitecache/discovery.go); it is off unless stored.
  expect(switchDefaults.surfaces.search_for_agents).toBe(false);
});

test('every switch appears on exactly one card', () => {
  const keys = agentCards.flatMap((c) => c.switches ?? []).map((sw) => `${sw.group}.${sw.key}`);
  expect(keys.sort()).toEqual([...surfaceKeys.map((k) => `surfaces.${k}`), ...jsonLdKeys.map((k) => `json_ld.${k}`)].sort());
});

test('a card is off when its main switches are off, by setting or by default', () => {
  const card = (id: string) => {
    const found = agentCards.find((c) => c.id === id);
    if (!found) throw new Error(`no ${id} card`);
    return found;
  };
  expect(storedOff(card('llms-txt'), {})).toBe(false);
  expect(storedOff(card('llms-txt'), { surfaces: { llms_full_txt: false } })).toBe(false);
  expect(storedOff(card('llms-txt'), { surfaces: { llms_txt: false } })).toBe(true);
  expect(storedOff(card('search-for-agents'), {})).toBe(true);
  expect(storedOff(card('search-for-agents'), { surfaces: { search_for_agents: true } })).toBe(false);
  expect(storedOff(card('structured-data'), { json_ld: { breadcrumbs: false } })).toBe(false);
  expect(storedOff(card('sitemaps'), { surfaces: { sitemap_md: false } })).toBe(false);
});

test('a readable 200 is on and another status is not reachable', async () => {
  expect(await probe('https://s.example/llms.txt', async () => res(200))).toEqual({ state: 'on' });
  expect(await probe('https://s.example/llms.txt', async () => res(502))).toEqual({ state: 'down', status: 502 });
});

test('a CORS-blocked file that answers opaquely is unknown, a dead site is not reachable', async () => {
  const corsBlocked = async (_: string, init: RequestInit) => {
    if (init.mode === 'no-cors') return new Response(null, { status: 200 });
    throw new TypeError('Failed to fetch');
  };
  expect(await probe('https://s.example/robots.txt', corsBlocked)).toEqual({ state: 'unknown' });
  const dead = async () => { throw new TypeError('Failed to fetch'); };
  expect(await probe('https://s.example/robots.txt', dead)).toEqual({ state: 'down' });
});

test('the MCP address comes from /.well-known/mcp, and a readable 404 means private, a hidden reply stays unknown', async () => {
  let asked = '';
  const card = async (url: string) => {
    asked = url;
    return res(200, JSON.stringify({ servers: [{ endpoint: 'https://cms.example.com/mcp' }] }));
  };
  expect(await mcpAddress('https://s.example/', card)).toEqual({ state: 'public', url: 'https://cms.example.com/mcp' });
  expect(asked).toBe('https://s.example/.well-known/mcp');
  expect(await mcpAddress('https://s.example', async () => res(404))).toEqual({ state: 'private' });
  expect(await mcpAddress('https://s.example', async () => { throw new TypeError('x'); })).toEqual({ state: 'unknown' });
  const hidden404 = async (_: string, init: RequestInit) => {
    if (init.mode === 'no-cors') return new Response(null, { status: 200 });
    throw new TypeError('Failed to fetch');
  };
  expect(await mcpAddress('https://s.example', hidden404)).toEqual({ state: 'unknown' });
});

test('stored values show, and Default when nothing is stored', () => {
  const policy = agentCards.find((c) => c.id === 'ai-policy');
  expect(policy?.stored?.({})).toEqual([
    { label: 'AI search', value: 'Default' },
    { label: 'AI input', value: 'Default' },
    { label: 'AI training', value: 'Default' },
  ]);
  expect(policy?.stored?.({ ai_policy: { ai_train: false } })[2]).toEqual({ label: 'AI training', value: 'Not allowed' });
  const crawlers = agentCards.find((c) => c.id === 'crawler-rules');
  expect(crawlers?.stored?.({ ai_crawlers: { GPTBot: 'block' } })).toEqual([{ label: 'GPTBot', value: 'Blocked' }]);
  const md = agentCards.find((c) => c.id === 'markdown-copies');
  if (!md) throw new Error('no markdown card');
  expect(storedOff(md, {})).toBe(false);
  expect(storedOff(md, { surfaces: { markdown_copies: false } })).toBe(true);
});

test('only reachable URLs count as ready', () => {
  expect(readiness([{ state: 'on' }, { state: 'unknown' }, { state: 'down' }, undefined])).toEqual({ ready: 1, unknown: 1, total: 4 });
});

test('the server check maps to on, not reachable and unknown', () => {
  expect(reachOf('on')).toEqual({ state: 'on' });
  expect(reachOf('not_reachable')).toEqual({ state: 'down' });
  expect(reachOf('error')).toEqual({ state: 'unknown' });
  expect(reachOf('unknown')).toEqual({ state: 'unknown' });
  expect(reachOf(undefined)).toEqual({ state: 'unknown' });
});

test('every probed card names a path the server checks', () => {
  const checked = ['/robots.txt', '/llms.txt', '/AGENTS.md', '/.well-known/api-catalog', '/sitemap-index.xml'];
  for (const card of agentCards) if (card.probe) expect(checked).toContain(card.probe);
});

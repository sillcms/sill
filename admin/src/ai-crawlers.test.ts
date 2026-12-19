/// <reference types="bun" />
import { expect, test } from 'bun:test';
import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { ADMIN_CRAWLERS, agentPolicyFormValues, agentPolicyInput, crawlerAllowed, effectiveSwitch } from './ai-crawlers';
import type { SiteSettings } from './settings';

const defaults = { search: true, ai_input: true, ai_train: false };

function settings(agent_settings: SiteSettings['agent_settings']): SiteSettings {
  return {
    seo_templates: {},
    default_language: 'en',
    google_site_verification: '',
    bing_site_verification: '',
    timezone: 'UTC',
    site_url: 'https://example.org',
    maintenance_mode: false,
    robots_txt: '',
    scheduled_publishing: true,
    require_approval: false,
    render_mode: null,
    effective_render_mode: 'live',
    language_fallback: { post: 'hide', page: 'hide' },
    agent_settings,
    ai_policy_default: defaults,
    languages: { en: { site_name: 'Example', tagline: '', description: '', home_entry_id: null } },
    updated_at: '2026-12-19T10:00:00Z',
  };
}

// Reads every entry of AI_CRAWLERS, whatever its line breaks, and refuses a list it cannot read in full.
function webCrawlers(src: string): string[][] {
  const start = src.indexOf('AI_CRAWLERS: readonly AICrawler[] = [');
  const end = src.indexOf('] as const;', start);
  if (start < 0 || end < 0) throw new Error('AI_CRAWLERS not found in web/src/lib/aipolicy.ts');
  const body = src
    .slice(start, end)
    .split('\n')
    .filter((line) => !line.trim().startsWith('//'))
    .join('\n');
  const entries = [...body.matchAll(/\{([^{}]*)\}/g)].map((m) => m[1] ?? '');
  expect(entries.length).toBe(body.split('userAgent').length - 1);
  return entries.map((entry) => ['userAgent', 'purpose', 'source'].map((key) => entry.match(new RegExp(`${key}:\\s*"([^"]+)"`))?.[1] ?? `missing ${key}`));
}

const aipolicySource = () => readFileSync(join(import.meta.dir, '..', '..', 'web', 'src', 'lib', 'aipolicy.ts'), 'utf8');
const adminList = () => ADMIN_CRAWLERS.map((c) => [c.userAgent, c.purpose, c.source]);

test('the admin crawler list matches AI_CRAWLERS in the renderer', () => {
  const web = webCrawlers(aipolicySource());
  expect(web.length).toBeGreaterThan(0);
  expect(adminList()).toEqual(web);
});

test('the drift check fails when the renderer gains, loses or changes a crawler', () => {
  const src = aipolicySource();
  const fake = `  {\n    userAgent: "FakeBot",\n    purpose: "search",\n    source: "https://example.org/fakebot",\n  },\n`;
  const gained = src.replace('] as const;', `${fake}] as const;`);
  expect(webCrawlers(gained)).not.toEqual(adminList());
  expect(webCrawlers(gained)).toHaveLength(ADMIN_CRAWLERS.length + 1);
  expect(webCrawlers(src.replace(/^ *\{ userAgent: "CCBot".*\n/m, ''))).toHaveLength(ADMIN_CRAWLERS.length - 1);
  expect(webCrawlers(src.replace('userAgent: "GPTBot", purpose: "ai-train"', 'userAgent: "GPTBot", purpose: "search"'))).not.toEqual(adminList());
});

test('with nothing stored every switch follows the server default and every crawler the policy', () => {
  const values = agentPolicyFormValues({ ai_policy: {}, ai_crawlers: {} });
  expect([values.search, values.ai_input, values.ai_train]).toEqual([null, null, null]);
  expect(effectiveSwitch(values, defaults, 'ai_train')).toBe(false);
  expect(effectiveSwitch(values, { ...defaults, ai_train: true }, 'ai_train')).toBe(true);
  expect(Object.values(values.crawlers).every((c) => c === 'follow')).toBe(true);
  expect(Object.keys(values.crawlers)).toHaveLength(ADMIN_CRAWLERS.length);
});

test('a crawler rule wins over its purpose, as in robots.txt', () => {
  const values = agentPolicyFormValues({ ai_policy: { ai_train: true }, ai_crawlers: { GPTBot: 'block' } });
  const byName = (name: string) => {
    const crawler = ADMIN_CRAWLERS.find((c) => c.userAgent === name);
    if (!crawler) throw new Error(name);
    return crawlerAllowed(values, defaults, crawler);
  };
  expect(byName('GPTBot')).toBe(false);
  expect(byName('ClaudeBot')).toBe(true);
  const allowOne = agentPolicyFormValues({ ai_policy: {}, ai_crawlers: { CCBot: 'allow' } });
  const ccbot = ADMIN_CRAWLERS.find((c) => c.userAgent === 'CCBot');
  const gptbot = ADMIN_CRAWLERS.find((c) => c.userAgent === 'GPTBot');
  if (!ccbot || !gptbot) throw new Error('crawler missing');
  expect(crawlerAllowed(allowOne, defaults, ccbot)).toBe(true);
  expect(crawlerAllowed(allowOne, defaults, gptbot)).toBe(false);
});

test('the save sends only set switches and rules, keeps the other agent settings and the read version', () => {
  const stored = settings({ ai_policy: { search: false }, ai_crawlers: { CCBot: 'allow' }, surfaces: { llms_txt: false }, json_ld: { article: false } });
  const values = agentPolicyFormValues(stored.agent_settings);
  values.search = null;
  values.ai_train = true;
  values.crawlers.CCBot = 'follow';
  values.crawlers.GPTBot = 'block';
  const input = agentPolicyInput(stored, values, stored.updated_at);
  expect(input.updated_at).toBe('2026-12-19T10:00:00Z');
  expect(input.agent_settings).toEqual({
    ai_policy: { ai_train: true },
    ai_crawlers: { GPTBot: 'block' },
    surfaces: { llms_txt: false },
    json_ld: { article: false },
  });
  expect(input.languages?.en?.site_name).toBe('Example');
  expect(input.site_url).toBe('https://example.org');
});

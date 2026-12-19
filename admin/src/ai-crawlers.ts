import { z } from 'zod';
import { type AgentSettings, jsonLdKeys, surfaceKeys, switchDefaults } from './agents';
import type { SiteSettings, SiteSettingsInput } from './settings';
import { settingsFormValues, settingsInput } from './settings';

export type CrawlerPurpose = 'search' | 'ai-input' | 'ai-train';

export type AdminCrawler = { userAgent: string; purpose: CrawlerPurpose; source: string; note: string };

// The renderer's AI_CRAWLERS in web/src/lib/aipolicy.ts is the source of this
// list; ai-crawlers.test.ts fails when the user agents, purposes or sources
// differ. The admin keeps a copy because that module reads process.env and
// the admin bundle has no Node globals. The note is admin-only text.
export const ADMIN_CRAWLERS: readonly AdminCrawler[] = [
  { userAgent: 'GPTBot', purpose: 'ai-train', source: 'https://developers.openai.com/api/docs/bots', note: 'OpenAI collects pages to train its models.' },
  { userAgent: 'ClaudeBot', purpose: 'ai-train', source: 'https://support.anthropic.com/en/articles/8896518-does-anthropic-crawl-data-from-the-web-and-how-can-site-owners-block-the-crawler', note: 'Anthropic collects pages to train its models.' },
  { userAgent: 'Google-Extended', purpose: 'ai-train', source: 'https://developers.google.com/crawling/docs/google-extended', note: 'Google training and Gemini grounding; Google Search is not affected.' },
  { userAgent: 'CCBot', purpose: 'ai-train', source: 'https://commoncrawl.org/ccbot', note: 'Common Crawl builds an open web archive many models train on.' },
  { userAgent: 'Applebot-Extended', purpose: 'ai-train', source: 'https://support.apple.com/en-us/119829', note: 'Apple training use; Applebot search is not affected.' },
  { userAgent: 'Bytespider', purpose: 'ai-train', source: 'https://darkvisitors.com/agents/bytespider', note: 'ByteDance collects pages for its models; it publishes no documentation.' },
  { userAgent: 'Meta-ExternalAgent', purpose: 'ai-train', source: 'https://developers.facebook.com/docs/sharing/webmasters/web-crawlers', note: 'Meta collects pages to train its models.' },
  { userAgent: 'OAI-SearchBot', purpose: 'search', source: 'https://developers.openai.com/api/docs/bots', note: 'Finds pages for ChatGPT search results.' },
  { userAgent: 'Claude-SearchBot', purpose: 'search', source: 'https://support.anthropic.com/en/articles/8896518-does-anthropic-crawl-data-from-the-web-and-how-can-site-owners-block-the-crawler', note: 'Finds pages for Claude search results.' },
  { userAgent: 'PerplexityBot', purpose: 'search', source: 'https://docs.perplexity.ai/guides/bots', note: 'Finds pages for Perplexity search results.' },
  { userAgent: 'ChatGPT-User', purpose: 'ai-input', source: 'https://developers.openai.com/api/docs/bots', note: 'Fetches a page when a ChatGPT user asks for it.' },
  { userAgent: 'Claude-User', purpose: 'ai-input', source: 'https://support.anthropic.com/en/articles/8896518-does-anthropic-crawl-data-from-the-web-and-how-can-site-owners-block-the-crawler', note: 'Fetches a page when a Claude user asks for it.' },
  { userAgent: 'Perplexity-User', purpose: 'ai-input', source: 'https://docs.perplexity.ai/guides/bots', note: 'Fetches a page when a Perplexity user asks for it.' },
];

export const policySwitches = [
  {
    key: 'search',
    purpose: 'search',
    label: 'AI search',
    help: 'Lets AI search engines show and link your pages in answers. Off also asks ordinary search engines, Google included, not to use the pages for search.',
  },
  {
    key: 'ai_input',
    purpose: 'ai-input',
    label: 'AI input',
    help: 'Lets an assistant read a page when a person asks it to, for example to summarise it.',
  },
  {
    key: 'ai_train',
    purpose: 'ai-train',
    label: 'AI training',
    help: 'Lets AI companies use your pages to train their models.',
  },
] as const;

export type PolicyKey = (typeof policySwitches)[number]['key'];

const crawlerChoice = z.enum(['follow', 'allow', 'block']);
export type CrawlerChoice = z.infer<typeof crawlerChoice>;

// null means nothing stored: the switch follows the server default.
export const AgentPolicyFormSchema = z.object({
  search: z.boolean().nullable(),
  ai_input: z.boolean().nullable(),
  ai_train: z.boolean().nullable(),
  crawlers: z.record(z.string(), crawlerChoice),
  surfaces: z.object({
    markdown_copies: z.boolean(),
    llms_txt: z.boolean(),
    llms_full_txt: z.boolean(),
    agents_md: z.boolean(),
    sitemap_md: z.boolean(),
    search_for_agents: z.boolean(),
  }),
  json_ld: z.object({ organization: z.boolean(), website: z.boolean(), article: z.boolean(), breadcrumbs: z.boolean() }),
});
export type AgentPolicyFormValues = z.infer<typeof AgentPolicyFormSchema>;

export function agentPolicyFormValues(agents: AgentSettings): AgentPolicyFormValues {
  const crawlers: Record<string, CrawlerChoice> = {};
  for (const c of ADMIN_CRAWLERS) crawlers[c.userAgent] = agents.ai_crawlers?.[c.userAgent] ?? 'follow';
  return {
    search: agents.ai_policy?.search ?? null,
    ai_input: agents.ai_policy?.ai_input ?? null,
    ai_train: agents.ai_policy?.ai_train ?? null,
    crawlers,
    surfaces: { ...switchDefaults.surfaces, ...agents.surfaces },
    json_ld: { ...switchDefaults.json_ld, ...agents.json_ld },
  };
}

// A switch nobody set stays unset while it keeps its default, so the stored
// settings only record what an administrator chose.
function storedSwitches<K extends string>(
  keys: readonly K[],
  stored: Partial<Record<K, boolean>> | undefined,
  values: Record<K, boolean>,
  defaults: Record<K, boolean>,
): Partial<Record<K, boolean>> {
  const out: Partial<Record<K, boolean>> = { ...stored };
  for (const key of keys) {
    if (stored?.[key] !== undefined || values[key] !== defaults[key]) out[key] = values[key];
  }
  return out;
}

export type PolicyDefault = SiteSettings['ai_policy_default'];

export function effectiveSwitch(values: AgentPolicyFormValues, defaults: PolicyDefault, key: PolicyKey): boolean {
  return values[key] ?? defaults[key];
}

const purposeKey: Record<CrawlerPurpose, PolicyKey> = { search: 'search', 'ai-input': 'ai_input', 'ai-train': 'ai_train' };

export function purposeLabel(purpose: CrawlerPurpose): string {
  return policySwitches.find((s) => s.key === purposeKey[purpose])?.label ?? purpose;
}

// Mirrors crawlerAllowed in web/src/lib/aipolicy.ts: a crawler's own rule wins
// over the switch for its purpose.
export function crawlerAllowed(values: AgentPolicyFormValues, defaults: PolicyDefault, crawler: AdminCrawler): boolean {
  const choice = values.crawlers[crawler.userAgent] ?? 'follow';
  if (choice !== 'follow') return choice === 'allow';
  return effectiveSwitch(values, defaults, purposeKey[crawler.purpose]);
}

// The settings PUT replaces every field and the whole agent_settings object,
// so the save sends the stored values back with only the policy and crawler
// rules changed.
export function agentPolicyInput(settings: SiteSettings, values: AgentPolicyFormValues, updatedAt: string | undefined): SiteSettingsInput {
  const ai_policy: NonNullable<AgentSettings['ai_policy']> = {};
  for (const { key } of policySwitches) {
    const value = values[key];
    if (value !== null) ai_policy[key] = value;
  }
  const ai_crawlers: NonNullable<AgentSettings['ai_crawlers']> = {};
  for (const [name, choice] of Object.entries(values.crawlers)) {
    if (choice !== 'follow') ai_crawlers[name] = choice;
  }
  return {
    ...settingsInput(settingsFormValues(settings, []), updatedAt),
    agent_settings: {
      ...settings.agent_settings,
      ai_policy,
      ai_crawlers,
      surfaces: storedSwitches(surfaceKeys, settings.agent_settings.surfaces, values.surfaces, switchDefaults.surfaces),
      json_ld: storedSwitches(jsonLdKeys, settings.agent_settings.json_ld, values.json_ld, switchDefaults.json_ld),
    },
  };
}

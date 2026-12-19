import { parseAIPolicyEnv } from "../../aipolicy-env.mjs";
import type { components } from "./api/public-schema";

export type AIPolicyPurpose = "search" | "ai-input" | "ai-train";

export type AgentSettings = components["schemas"]["AgentSettings"];
export type CrawlerRule = "allow" | "block";

export interface AIPolicy {
  search: boolean;
  input: boolean;
  train: boolean;
  /** Per-crawler rules keyed by user agent; a rule overrides the crawler's purpose. */
  crawlers?: Record<string, CrawlerRule>;
}

export interface AICrawler {
  userAgent: string;
  purpose: AIPolicyPurpose;
  source: string;
}

export const AI_CRAWLERS: readonly AICrawler[] = [
  { userAgent: "GPTBot", purpose: "ai-train", source: "https://developers.openai.com/api/docs/bots" },
  { userAgent: "ClaudeBot", purpose: "ai-train", source: "https://support.anthropic.com/en/articles/8896518-does-anthropic-crawl-data-from-the-web-and-how-can-site-owners-block-the-crawler" },
  { userAgent: "Google-Extended", purpose: "ai-train", source: "https://developers.google.com/crawling/docs/google-extended" },
  { userAgent: "CCBot", purpose: "ai-train", source: "https://commoncrawl.org/ccbot" },
  { userAgent: "Applebot-Extended", purpose: "ai-train", source: "https://support.apple.com/en-us/119829" },
  // ByteDance publishes no crawler documentation; this is a third-party directory entry.
  { userAgent: "Bytespider", purpose: "ai-train", source: "https://darkvisitors.com/agents/bytespider" },
  { userAgent: "Meta-ExternalAgent", purpose: "ai-train", source: "https://developers.facebook.com/docs/sharing/webmasters/web-crawlers" },
  { userAgent: "OAI-SearchBot", purpose: "search", source: "https://developers.openai.com/api/docs/bots" },
  { userAgent: "Claude-SearchBot", purpose: "search", source: "https://support.anthropic.com/en/articles/8896518-does-anthropic-crawl-data-from-the-web-and-how-can-site-owners-block-the-crawler" },
  { userAgent: "PerplexityBot", purpose: "search", source: "https://docs.perplexity.ai/guides/bots" },
  { userAgent: "ChatGPT-User", purpose: "ai-input", source: "https://developers.openai.com/api/docs/bots" },
  { userAgent: "Claude-User", purpose: "ai-input", source: "https://support.anthropic.com/en/articles/8896518-does-anthropic-crawl-data-from-the-web-and-how-can-site-owners-block-the-crawler" },
  { userAgent: "Perplexity-User", purpose: "ai-input", source: "https://docs.perplexity.ai/guides/bots" },
] as const;

export function readAIPolicy(env: Record<string, string | undefined> = process.env): AIPolicy {
  return parseAIPolicyEnv(env);
}

/**
 * Resolves the policy the site publishes: each stored value wins, then its
 * environment variable, then the built-in default.
 */
export function resolveAIPolicy(
  stored: AgentSettings | undefined,
  env: Record<string, string | undefined> = process.env,
): AIPolicy {
  const fromEnv = parseAIPolicyEnv(env);
  const policy: AIPolicy = {
    search: stored?.ai_policy?.search ?? fromEnv.search,
    input: stored?.ai_policy?.ai_input ?? fromEnv.input,
    train: stored?.ai_policy?.ai_train ?? fromEnv.train,
  };
  const crawlers = stored?.ai_crawlers;
  if (crawlers && Object.keys(crawlers).length > 0) policy.crawlers = { ...crawlers };
  return policy;
}

export function contentSignal(policy: AIPolicy): string {
  return `search=${policy.search ? "yes" : "no"}, ai-input=${policy.input ? "yes" : "no"}, ai-train=${policy.train ? "yes" : "no"}`;
}

function crawlerAllowed(policy: AIPolicy, crawler: AICrawler): boolean {
  const rule = policy.crawlers?.[crawler.userAgent];
  if (rule) return rule === "allow";
  const purpose = crawler.purpose;
  if (purpose === "search") return policy.search;
  if (purpose === "ai-input") return policy.input;
  return policy.train;
}

export function robotsText(policy: AIPolicy, sitemapURL: URL, noindex = false): string {
  if (noindex) return "User-agent: *\nDisallow: /\n";

  const lines = ["User-agent: *", "Allow: /", `Content-Signal: ${contentSignal(policy)}`];
  for (const crawler of AI_CRAWLERS) {
    if (!crawlerAllowed(policy, crawler)) {
      lines.push("", `User-agent: ${crawler.userAgent}`, "Disallow: /");
    }
  }
  lines.push("", `Sitemap: ${sitemapURL.href}`);
  return `${lines.join("\n")}\n`;
}

export function tdmReservation(policy: AIPolicy): Array<{ location: string; "tdm-reservation": 0 | 1 }> {
  return [{ location: "/", "tdm-reservation": policy.train ? 0 : 1 }];
}

export function staticHeaders(policy: AIPolicy, noindex = false): string {
  const lines = ["/*", `  Content-Signal: ${contentSignal(policy)}`, `  Speculation-Rules: "/speculationrules.json"`];
  if (noindex) lines.push("  X-Robots-Tag: noindex, nofollow");
  lines.push("", "/speculationrules.json", "  Content-Type: application/speculationrules+json");
  return `${lines.join("\n")}\n`;
}

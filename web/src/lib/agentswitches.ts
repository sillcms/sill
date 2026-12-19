// The stored surface and JSON-LD switches. No environment variable sets them:
// a switch the settings leave unset is on.
import type { AgentSettings } from "./aipolicy";
import { cacheTagsHeader, siteCacheTags } from "./cache-tags";

export type AgentSurface = "markdown_copies" | "llms_txt" | "llms_full_txt" | "agents_md" | "sitemap_md";
export type JsonLdType = "organization" | "website" | "article" | "breadcrumbs";

type WithAgentSettings = { agent_settings?: AgentSettings } | undefined;

export function surfaceOn(settings: WithAgentSettings, surface: AgentSurface): boolean {
  return settings?.agent_settings?.surfaces?.[surface] ?? true;
}

export function jsonLdOn(settings: WithAgentSettings, type: JsonLdType): boolean {
  return settings?.agent_settings?.json_ld?.[type] ?? true;
}

/** The answer for an agent file that is switched off; a static build writes no file for it. */
export function surfaceOff(): Response {
  return new Response(null, { status: 404, headers: { "X-Cache-Tags": cacheTagsHeader(siteCacheTags()) } });
}

/**
 * Tells the front door that an entry page has no Markdown copy, so it adds no
 * Link header and serves the HTML to a visitor who asks for Markdown.
 */
export const markdownCopiesHeader = "X-Markdown-Copies";

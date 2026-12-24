import { contentSignal, type AIPolicy } from "./aipolicy";
import { surfaceOn, type AgentSurface } from "./agentswitches";
import type { ContentModel, Entry, Language, SiteSettings } from "./cms";
import { escapeMarkdownInline, escapeMarkdownLine, languageName, siteSummary } from "./llms";
import { markdownMirrorPath } from "./markdown";
import { entryPath, homePath } from "./paths";

type MirrorExample = { htmlPath: string; markdownPath: string };

const indexes: { path: string; surface?: AgentSurface; text: string }[] = [
  { path: "/llms.txt", surface: "llms_txt", text: "a compact plain-text index of published entries." },
  { path: "/llms-full.txt", surface: "llms_full_txt", text: "every published entry as markdown, truncated when needed to stay under 5 MB." },
  { path: "/sitemap.md", surface: "sitemap_md", text: "a markdown index of entry mirror URLs." },
  { path: "/sitemap-index.xml", text: "the XML index of per-language sitemaps." },
];

function absolute(path: string, site: string | URL): string {
  return new URL(path, site).href;
}

function mirrorExample(entries: Entry[], langs: Language[], settings?: SiteSettings, model?: ContentModel): MirrorExample | undefined {
  const active = new Set(langs.map((lang) => lang.code));
  const candidates = entries
    .filter((entry) => active.has(entry.lang))
    .map((entry) => {
      const htmlPath = entryPath(entry, langs, settings, model);
      return { entry, htmlPath, markdownPath: markdownMirrorPath(htmlPath) };
    })
    .filter((candidate) => candidate.markdownPath !== "");
  const entriesOnly = candidates.filter((candidate) => candidate.htmlPath !== homePath(candidate.entry.lang, langs));
  const pool = entriesOnly.length > 0 ? entriesOnly : candidates;
  return pool
    .sort((a, b) => a.htmlPath.localeCompare(b.htmlPath))
    .map(({ htmlPath, markdownPath }) => ({ htmlPath, markdownPath }))[0];
}

function entryMarkdownUsage(entries: Entry[], langs: Language[], site: string | URL, settings?: SiteSettings, model?: ContentModel): string[] {
  const lines = [
    "",
    "### Entry markdown",
    "",
    "Every published entry with a page of its own has a markdown representation. Use the entry's HTML path with its trailing slash replaced by `.md`; the root path uses `index.md`, and language prefixes stay in the path. The one exception is a default-language page with the slug `index`: its `.md` path belongs to the home page, so it has no markdown mirror.",
  ];
  const example = mirrorExample(entries, langs, settings, model);
  if (example) {
    lines.push(
      "",
      `For example, this site answers \`${example.htmlPath}\`; these requests return its markdown:`,
      "",
      "```sh",
      `curl ${absolute(example.markdownPath, site)}`,
      `curl -H "Accept: text/markdown" ${absolute(example.htmlPath, site)}`,
      "```",
    );
  } else {
    lines.push("", "No published entry is available yet, so no entry markdown example is listed.");
  }
  return lines;
}

export function agentsMarkdown(
  entries: Entry[],
  langs: Language[],
  site: string | URL,
  siteName: string,
  configuredDescription: string,
  policy: AIPolicy,
  settings?: SiteSettings,
  model?: ContentModel,
): string {
  const lines = [`# ${escapeMarkdownInline(siteName)}`];
  const summary = siteSummary(entries, langs, configuredDescription, settings);
  if (summary) lines.push("", escapeMarkdownLine(summary));

  lines.push(
    "",
    "## Setup",
    "",
    "No account or API key is needed to read this site.",
    "",
    "Languages and URL prefixes:",
    "",
  );
  for (const lang of langs) {
    const label = `${escapeMarkdownInline(languageName(lang.code))} (\`${lang.code}\`)`;
    const suffix = lang.is_default ? " (default language)" : "";
    lines.push(`- ${label}: \`${homePath(lang.code, langs)}\`${suffix}`);
  }

  lines.push("", "## Usage");
  if (surfaceOn(settings, "markdown_copies")) lines.push(...entryMarkdownUsage(entries, langs, site, settings, model));

  const published = indexes
    .filter((index) => !index.surface || surfaceOn(settings, index.surface))
    .map((index) => (index.path === "/sitemap.md" && !surfaceOn(settings, "markdown_copies") ? { ...index, text: "a markdown index of entry pages." } : index));
  lines.push(
    "",
    "### Indexes and sitemaps",
    "",
    ...published.map((index) => `- \`${index.path}\`: ${index.text}`),
    "",
    "```sh",
    ...published.map((index) => `curl ${absolute(index.path, site)}`),
    "```",
    "",
    "## Configuration",
    "",
    `The resolved \`Content-Signal\` policy is \`${contentSignal(policy)}\`.`,
    "",
    "- `search`: search and AI answer use.",
    "- `ai-input`: user-triggered retrieval.",
    "- `ai-train`: model training.",
    "",
    "`/robots.txt` is the authoritative machine-readable usage policy. It carries the same `Content-Signal` value and any crawler-specific restrictions.",
  );
  return `${lines.join("\n")}\n`;
}

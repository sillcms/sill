// Agent-facing indexes of the published site. Kept free of Astro APIs so Bun
// tests can exercise the exact output formats.
import { surfaceOn } from "./agentswitches";
import { builtinContentModel, type ContentModel, type Entry, type Language, type SiteSettings } from "./cms";
import { entryMarkdown, markdownMirrorPath } from "./markdown";
import { entryPath, isConfiguredHome, servedEntries } from "./paths";

export const llmsFullByteLimit = 5 * 1024 * 1024;

const encoder = new TextEncoder();
const byteLength = (value: string) => encoder.encode(value).length;

const displayNames = typeof Intl.DisplayNames === "function"
  ? new Intl.DisplayNames(["en"], { type: "language" })
  : undefined;

export function languageName(code: string): string {
  return displayNames?.of(code) ?? code;
}

function oneLine(value: string): string {
  return value.replace(/\s+/g, " ").trim();
}

export function escapeMarkdownInline(value: string): string {
  return oneLine(value)
    .replace(/([\\`*_[\]<>])/g, "\\$1")
    .replace(/&(?=#?[A-Za-z0-9]+;)/g, "\\&")
    .replace(/!(?=\\\[)/g, "\\!");
}

// Text that starts a line must not open a heading, list, quote, table or rule.
export function escapeMarkdownLine(value: string): string {
  return escapeMarkdownInline(value)
    .replace(/^([#+=|~-])/, "\\$1")
    .replace(/^(\d+)([.)])/, "$1\\$2");
}

function absolute(path: string, site: string | URL): string {
  return new URL(path, site).href;
}

function mirrorURL(entry: Entry, langs: Language[], site: string | URL, settings?: SiteSettings, model?: ContentModel): string {
  const mirror = markdownMirrorPath(entryPath(entry, langs, settings, model));
  return mirror ? absolute(mirror, site) : "";
}

function linkLine(entry: Entry, url: string): string {
  const description = escapeMarkdownInline(entry.seo.description ?? "");
  return `- [${escapeMarkdownInline(entry.title)}](${url})${description ? `: ${description}` : ""}`;
}

// With Markdown copies off, the indexes link each entry's page instead.
function entryMirrorLine(entry: Entry, langs: Language[], site: string | URL, settings?: SiteSettings, model?: ContentModel): string {
  const url = surfaceOn(settings, "markdown_copies") ? mirrorURL(entry, langs, site, settings, model) : canonicalURL(entry, langs, site, settings, model);
  return url ? linkLine(entry, url) : "";
}

function languageOrder(langs: Language[]): Map<string, number> {
  return new Map(langs.map((lang, index) => [lang.code, index]));
}

function entriesInLanguageOrder(entries: Entry[], langs: Language[]): Entry[] {
  const order = languageOrder(langs);
  return entries
    .filter((entry) => order.has(entry.lang))
    .map((entry, index) => ({ entry, index }))
    .sort((a, b) =>
      (order.get(a.entry.lang) ?? langs.length) - (order.get(b.entry.lang) ?? langs.length) || a.index - b.index
    )
    .map(({ entry }) => entry);
}

function homeDescription(entries: Entry[], langs: Language[], settings?: SiteSettings): string {
  const defaultLang = langs.find((lang) => lang.is_default)?.code ?? langs[0]?.code;
  const homes = servedEntries(entries, settings).filter((entry) => isConfiguredHome(entry, settings) || (entry.type === "page" && entry.slug === "home"));
  const home = homes.find((entry) => entry.lang === defaultLang) ?? homes[0];
  return oneLine(home?.seo.description ?? "");
}

export function llmsCacheTags(langs: Language[], model?: ContentModel): string[] {
  const types = (model ?? builtinContentModel).types.map((type) => type.key);
  return ["site", ...langs.flatMap((lang) => types.map((type) => `list:${type}:${lang.code}`))];
}

export function siteSummary(entries: Entry[], langs: Language[], configuredDescription = "", settings?: SiteSettings): string {
  return oneLine(configuredDescription) || homeDescription(entries, langs, settings);
}

export function llmsText(
  entries: Entry[],
  langs: Language[],
  site: string | URL,
  siteName: string,
  configuredDescription = "",
  settings?: SiteSettings,
  model?: ContentModel,
): string {
  const lines = [`# ${escapeMarkdownInline(siteName)}`];
  const summary = siteSummary(entries, langs, configuredDescription, settings);
  if (summary) lines.push("", `> ${escapeMarkdownLine(summary)}`);
  const served = servedEntries(entries, settings);

  for (const lang of langs) {
    lines.push("", `## ${escapeMarkdownInline(languageName(lang.code))}`, "");
    const ofType = (key: string) => served.filter((entry) => entry.lang === lang.code && entry.type === key);
    const newest = (model ?? builtinContentModel).types
      .filter((type) => type.key !== "page")
      .flatMap((type) => ofType(type.key).sort((a, b) => (b.published_at ?? "").localeCompare(a.published_at ?? "")).slice(0, 50));
    for (const entry of [...ofType("page"), ...newest]) {
      const line = entryMirrorLine(entry, langs, site, settings, model);
      if (line) lines.push(line);
    }
  }
  return `${lines.join("\n")}\n`;
}

function canonicalURL(entry: Entry, langs: Language[], site: string | URL, settings?: SiteSettings, model?: ContentModel): string {
  const path = entryPath(entry, langs, settings, model);
  if (!path) return "";
  if (entry.seo.canonical) return entry.seo.canonical;
  return absolute(path, site);
}

const cutLine = "Truncated: remaining entries omitted to stay under the 5 MB limit.\n";

export function llmsFullText(
  entries: Entry[],
  langs: Language[],
  site: string | URL,
  byteLimit = llmsFullByteLimit,
  settings?: SiteSettings,
  model?: ContentModel,
): string {
  const separator = "\n---\n\n";
  const budget = Math.max(0, byteLimit - byteLength(`\n${cutLine}`));
  const parts: string[] = [];
  // How many of the parts still fit with the cut line behind them.
  let fitting = 0;
  let size = 0;
  for (const entry of entriesInLanguageOrder(servedEntries(entries, settings), langs)) {
    if (entryPath(entry, langs, settings, model) === "") continue;
    const part = entryMarkdown(entry, canonicalURL(entry, langs, site, settings, model), site, model?.types.find((type) => type.key === entry.type));
    size += byteLength(parts.length ? separator + part : part);
    if (size > byteLimit) {
      const output = parts.slice(0, fitting).join(separator);
      return `${output}${output ? "\n" : ""}${cutLine}`;
    }
    parts.push(part);
    if (size <= budget) fitting = parts.length;
  }
  return parts.join(separator);
}

export function sitemapMarkdown(entries: Entry[], langs: Language[], site: string | URL, settings?: SiteSettings, model?: ContentModel): string {
  const lines = ["# Sitemap"];
  for (const lang of langs) {
    lines.push("", `## ${escapeMarkdownInline(languageName(lang.code))}`, "");
    for (const entry of servedEntries(entries, settings).filter((candidate) => candidate.lang === lang.code)) {
      const line = entryMirrorLine(entry, langs, site, settings, model);
      if (line) lines.push(line);
    }
  }
  return `${lines.join("\n")}\n`;
}

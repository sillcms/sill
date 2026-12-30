// Read-only client for the CMS public API. In static mode it runs at build
// time; in server mode it runs inside the private renderer.
export type Language = { code: string; url_prefix: string; is_default: boolean; direction: "ltr" | "rtl" };
export type Seo = { title?: string; description?: string; canonical?: string; robots?: string; og_image?: string; ai_usage?: EntryAIUsage };
export type ContentField = components["schemas"]["ContentField"];
export type ContentType = components["schemas"]["ContentType"];
export type ContentModel = components["schemas"]["ContentModel"];
export type ContentTaxonomy = components["schemas"]["ContentTaxonomy"];
// Used when pure path helpers run without the fetched model, such as in tests.
export const builtinContentModel: ContentModel = {
  model_hash: "8561b1cf9fab086b742e9f00f9044d85312900f28d550985e1a8f537f0ca6bcc",
  types: [
    {
      key: "post",
      label: "Posts",
      singular: "post",
      plural: "posts",
      icon: "newspaper",
      drafts: true,
      revisions: true,
      preview: true,
      search: true,
      seo: true,
      url_pattern: "/blog/{slug}",
      list_columns: ["title", "stage", "author", "note", "by", "updated"],
      fields: [],
    },
    {
      key: "page",
      label: "Pages",
      singular: "page",
      plural: "pages",
      icon: "file-text",
      drafts: true,
      revisions: true,
      preview: true,
      search: true,
      seo: true,
      url_pattern: "/{slug}",
      list_columns: ["title", "stage", "author", "note", "by", "updated"],
      fields: [],
    },
  ],
};
export type Entry = {
  id: string;
  type: string;
  slug: string;
  lang: string;
  translation_group: string;
  url?: string;
  title: string;
  body: PTBlock[];
  fields?: Record<string, unknown>;
  seo: Seo;
  // Cover.version of the uploaded file seo.og_image names.
  og_image_version?: string;
  excerpt?: string;
  cover?: Cover | null;
  published_at?: string;
  updated_at: string;
  comments_closed?: boolean;
  translations?: TranslationRef[];
  terms?: EntryTerm[];
};
export type Cover = { id: string; url: string; mime: string; width?: number; height?: number; alt: string; blurhash?: string; dominant_color?: string; focal_x?: number; focal_y?: number; version?: string };
export type SearchHit = {
  type: string;
  slug: string;
  title: string;
  excerpt: string;
  rank: number;
  url: string;
  published_at?: string;
};
export type SearchResult = { ok: true; hits: SearchHit[] } | { ok: false; reason: "invalid" | "busy" };
export type TranslationRef = { lang: string; slug: string; url?: string };
// category, tag, or the key of a taxonomy the content model declares.
export type Taxonomy = string;
export type TermSeo = { title?: string; description?: string; robots?: string };
export type Term = {
  id: string;
  taxonomy: Taxonomy;
  lang: string;
  slug: string;
  name: string;
  description: string;
  seo?: TermSeo;
  translation_group: string;
  count?: number;
};
export type TermTranslation = { id: string; lang: string; slug: string; count?: number; robots?: string };
export type EntryTerm = Pick<Term, "id" | "taxonomy" | "slug" | "name">;
// The archive's term carries its own published-entry count, as each translation does.
export type TermArchive = { term: Term; entries: Entry[]; translations: TermTranslation[] };
export type Redirect = {
  id: string;
  source_path: string;
  target: string;
  status: 301 | 302 | 307 | 410 | 451;
  only_when_missing: boolean;
  created_at: string;
  updated_at: string;
};
export type PublicComment = components["schemas"]["PublicComment"];
export type PublicCommentList = components["schemas"]["PublicCommentList"];
export type PublicCommentsSettings = components["schemas"]["PublicCommentsSettings"];
// The trusted form endpoints are deliberately not in the public OpenAPI document.
export type CommentFormTarget = {
  entry_id: string;
  lang: string;
  title: string;
  path: string;
  token: string;
  parent?: Pick<PublicComment, "id" | "name" | "body" | "created_at">;
};
export type MenuItem = { label: string; href?: string; new_tab: boolean; children?: MenuItem[] };
export type Menu = { id?: string; location: string; lang: string; name: string; items: MenuItem[] };
export type PTSpan = { _type: "span"; text: string; marks?: string[] };
// An inserted global: names the global by key; lib/globals.ts puts its current
// value in place before the body is rendered.
export type PTGlobalRef = { _type: "global"; _key?: string; key: string };
export type PTBlock = {
  _type: string;
  _key?: string;
  src?: string;
  alt?: string;
  decorative?: boolean;
  caption?: string;
  width?: number;
  height?: number;
  blurhash?: string;
  dominant_color?: string;
  version?: string;
  style?: string;
  listItem?: "bullet" | "number";
  itemKind?: "check" | "caveat";
  level?: number;
  children?: (PTSpan | PTGlobalRef)[];
  markDefs?: { _key: string; _type: string; href?: string }[];
  code?: string;
  language?: string;
  // Page sections and later block shapes carry fields of their own; lib/sections.ts reads them.
  [field: string]: unknown;
};

import { AsyncLocalStorage } from "node:async_hooks";
import { resolveAIPolicy, type AgentSettings, type AIPolicy, type EntryAIUsage } from "./aipolicy";
import { ApiError, createClient, type PublicPaths } from "./api/client";
import type { components } from "./api/public-schema";
import { cacheTagsHeader, siteCacheTags } from "./cache-tags";
import { isStaticOutput } from "./mode";

export { entryPath } from "./paths";

const base = process.env.CMS_API_URL ?? import.meta.env?.CMS_API_URL ?? "http://localhost:8795";
const publicAPIBase = new URL("/api/public/v1", base).href;

async function request(path: string): Promise<Response> {
  const signal = requestSettings.getStore()?.signal;
  return signal ? fetch(publicAPIBase + path, { signal }) : fetch(publicAPIBase + path);
}

async function get<T>(path: string): Promise<T> {
  const res = await request(path);
  if (!res.ok) throw new Error(`CMS ${path}: ${res.status}`);
  return (await res.json()) as T;
}

async function getOptional<T>(path: string): Promise<T | null> {
  const res = await request(path);
  if (res.status === 404) return null;
  if (!res.ok) throw new Error(`CMS ${path}: ${res.status}`);
  return (await res.json()) as T;
}

const esc = encodeURIComponent;

export const languages = async () => (await get<{ data: Language[] }>("/languages")).data;

// The declared content model. It is in memory in the API, so this read costs no database query.
export const contentModel = async () => (await get<{ data: ContentModel }>("/content-model")).data;

type EntriesPage = { data: Entry[]; next_cursor: string | null; counts: Record<string, number> };
type ListPosition = { limit: number; page?: number; cursor?: string | null };

const positionQuery = ({ limit, page, cursor }: ListPosition) => `limit=${limit}${page ? `&page=${page}` : ""}${cursor ? `&cursor=${esc(cursor)}` : ""}`;

// Only a numbered page uses the counts; reading a whole list leaves them out.
const entriesPageRaw = async (lang: string, type: string, position: ListPosition, resolveMedia = false) =>
  await get<EntriesPage>(
    `/entries?lang=${esc(lang)}&type=${esc(type)}&${positionQuery(position)}${position.page ? "" : "&counts=false"}${resolveMedia ? "&resolve_media=true" : ""}`,
  );

// How far into a list the API numbers pages: MaxPagedEntries in
// api/internal/publicapi/routes.go.
const maxPagedEntries = 100_000;

// One numbered page of a list, with one request. Only a page further into a
// list than the API numbers them reads on with the cursor from the last
// numbered one.
async function readPage<Page extends EntriesPage, Gone extends null = never>(
  read: (position: ListPosition) => Promise<Page | Gone>,
  total: (first: Page) => number | undefined,
  limit: number,
  page: number,
): Promise<{ first: Page; rows: Entry[] } | Gone> {
  const numbered = Math.min(page, Math.floor(maxPagedEntries / limit));
  const first = await read({ limit, page: numbered });
  if (first === null) return first;
  const skipped = (page - numbered) * limit;
  const rows = [...first.data];
  let cursor = (page - 1) * limit < (total(first) ?? 0) ? first.next_cursor : null;
  while (cursor && rows.length < skipped + limit) {
    const next = await read({ limit: Math.min(100, skipped + limit - rows.length), cursor });
    if (next === null) return next;
    rows.push(...next.data);
    cursor = next.next_cursor;
  }
  return { first, rows: rows.slice(skipped, skipped + limit) };
}

async function allEntries(lang: string, type: string, resolveMedia: boolean): Promise<Entry[]> {
  const rows: Entry[] = [];
  let cursor: string | null = null;
  do {
    const page: EntriesPage = await entriesPageRaw(lang, type, { limit: 100, cursor }, resolveMedia);
    rows.push(...page.data);
    cursor = page.next_cursor;
  } while (cursor);
  return rows;
}

const newestFirst = (a: Entry, b: Entry) => (b.published_at ?? "").localeCompare(a.published_at ?? "") || b.id.localeCompare(a.id);

// With resolveMedia, body images carry the media library's text and
// placeholders, as on the single-entry route; static entry pages need them.
export const entries = async (lang = "", type = "", { resolveMedia = false } = {}) => {
  if (lang) return allEntries(lang, type, resolveMedia);
  const langs = await languages();
  const lists = await Promise.all(langs.map((language) => allEntries(language.code, type, resolveMedia)));
  // A language's list can borrow default-language entries; each entry counts once, under its own language.
  return lists.flatMap((list, index) => list.filter((entry) => entry.lang === langs[index]?.code)).sort(newestFirst);
};

// One numbered page of published entries plus the published count per language.
export const entriesPage = async (lang: string, type: string, limit: number, page: number) => {
  const { first, rows } = await readPage<EntriesPage>((position) => entriesPageRaw(lang, type, position), (answer) => answer.counts[lang], limit, page);
  return { data: rows, counts: first.counts };
};

export const menu = async (location: string, lang: string) =>
  (await getOptional<{ data: Menu }>(`/menus/${esc(location)}/${esc(lang)}`))?.data ?? null;
// Public globals by key in one language; an inactive language has none.
export const globalValues = async (lang: string): Promise<Record<string, unknown>> =>
  (await getOptional<{ data: Record<string, unknown> }>(`/globals/${esc(lang)}`))?.data ?? {};
export const redirects = async () => (await get<{ data: Redirect[] }>("/redirects")).data;

// The front door sends its site key with each render; passing it on marks the
// search as already limited per visitor at the door, so the API does not count
// every visitor in this renderer's one bucket.
export const siteKeyHeader = "x-sill-site-key";

export async function searchEntries(lang: string, query: string, limit = 20, fetcher?: typeof fetch, siteKey?: string | null): Promise<SearchResult> {
  const api = createClient<PublicPaths>({
    baseUrl: publicAPIBase,
    fetch: fetcher ?? fetch,
    ...(siteKey ? { headers: { [siteKeyHeader]: siteKey } } : {}),
  });
  try {
    const result = await api("get", "/search", { query: { q: query, lang, limit } });
    return { ok: true, hits: result.data };
  } catch (error) {
    if (error instanceof ApiError) {
      if (error.status === 422) return { ok: false, reason: "invalid" };
      if (error.status === 429 || error.status === 503) return { ok: false, reason: "busy" };
    }
    throw error;
  }
}

const termPageSize = 100;

// Every term in every language, with its published-entry count. Terms of a
// taxonomy without archives are in it too; termPath gives those no address.
export async function terms(): Promise<Term[]> {
  const langs = await languages();
  const lists = await Promise.all(
    langs.map(async (language) => {
      const out: Term[] = [];
      let cursor: string | undefined;
      do {
        const page = await get<{ data: Term[]; next_cursor: string | null }>(
          `/terms?lang=${esc(language.code)}&limit=${termPageSize}${cursor ? `&cursor=${esc(cursor)}` : ""}`,
        );
        out.push(...page.data);
        cursor = page.next_cursor ?? undefined;
      } while (cursor);
      return out;
    }),
  );
  return lists
    .flat()
    .sort((a, b) => a.taxonomy.localeCompare(b.taxonomy) || a.lang.localeCompare(b.lang) || a.name.localeCompare(b.name) || a.id.localeCompare(b.id));
}

type TermArchivePage = EntriesPage & { term: Term; translations: TermTranslation[] };

const termArchivePage = async (taxonomy: Taxonomy, lang: string, slug: string, position: ListPosition) =>
  await getOptional<TermArchivePage>(`/terms/${esc(taxonomy)}/${esc(lang)}/${esc(slug)}/entries?${positionQuery(position)}`);

export async function termArchive(taxonomy: Taxonomy, lang: string, slug: string, limit: number, page: number): Promise<TermArchive | null> {
  const list = await readPage<TermArchivePage, null>((position) => termArchivePage(taxonomy, lang, slug, position), (first) => first.term.count, limit, page);
  return list && { term: list.first.term, entries: list.rows, translations: list.first.translations };
}

// Approved visitor comments of one published entry. A failed read is null so
// the page can render without caching that failure as an empty comment list.
export async function approvedComments(entry: string): Promise<PublicCommentList | null> {
  const api = createClient<PublicPaths>({ baseUrl: publicAPIBase });
  try {
    const signal = requestSettings.getStore()?.signal;
    return await api("get", "/comments/{entry}", { path: { entry }, ...(signal ? { signal } : {}) });
  } catch (error) {
    if (isStaticOutput) throw error;
    return null;
  }
}

// readCommentFormTarget asks the API whether this visitor may write on the
// entry and returns the token of exactly this rendered form. The endpoint is
// internal to renderer and front door; the key the door sets authenticates it.
export async function commentFormTarget(entry: string, replyTo: string | null, siteKey: string | null, signal?: AbortSignal): Promise<CommentFormTarget | null> {
  const address = new URL(`${base.replace(/\/$/, "")}/api/internal/comments/form/${encodeURIComponent(entry)}`);
  if (replyTo) address.searchParams.set("reply_to", replyTo);
  const res = await fetch(address, { headers: siteKey ? { [siteKeyHeader]: siteKey } : {}, ...(signal ? { signal } : {}) });
  if (res.status === 404) return null;
  if (!res.ok) throw new Error(`CMS comment form: ${res.status}`);
  const payload: { data: CommentFormTarget } = await res.json();
  return payload.data;
}

// submitCommentForm forwards the form exactly as the browser encoded it, so no
// renderer parsing changes the bytes the API validates. The answer is returned
// uninterpreted because validation problems carry the field the page re-renders.
export async function submitCommentForm(entry: string, body: string, siteKey: string | null, signal?: AbortSignal): Promise<Response> {
  return await fetch(`${base.replace(/\/$/, "")}/api/internal/comments/submit/${encodeURIComponent(entry)}`, {
    method: "POST",
    headers: { "content-type": "application/x-www-form-urlencoded", ...(siteKey ? { [siteKeyHeader]: siteKey } : {}) },
    body,
    ...(signal ? { signal } : {}),
  });
}

export async function publishedEntry(
  type: string,
  lang: string,
  slug: string,
): Promise<{ entry: Entry; translations: TranslationRef[]; terms: EntryTerm[] } | null> {
  const result = await getOptional<{ data: Entry }>(`/entries/${esc(type)}/${esc(lang)}/${esc(slug)}`);
  return result ? { entry: result.data, translations: result.data.translations ?? [], terms: result.data.terms ?? [] } : null;
}

export type PreviewResult =
  | { state: "ok"; entry: Entry; translations: TranslationRef[]; terms: EntryTerm[]; releaseEntries?: Entry[] }
  | { state: "expired" }
  | { state: "signed-out" }
  | { state: "forbidden" }
  | { state: "not-found" };

// Resolves a share link's token into the entry's working copy, or for a release
// link into every entry in the release with its pinned content (releaseEntries,
// the first of which is also entry). The API counts
// each call as one open. The token goes in the body so request logs never hold it.
// A live preview token answers 401 once the editor's session has ended and
// 403 once the editor may no longer edit the entry.
export async function previewEntry(token: string, fetcher: typeof fetch = fetch): Promise<PreviewResult> {
  const opened = await openPreview(token, fetcher);
  if ("state" in opened) return opened;
  const { data, entries } = opened;
  if (!data) return { state: "not-found" };
  const result = { state: "ok", entry: data, translations: data.translations ?? [], terms: data.terms ?? [] } as const;
  return entries ? { ...result, releaseEntries: entries } : result;
}

type RefusedPreview = Exclude<PreviewResult, { state: "ok" }>;

/** Resolves the token of a theme an administrator is trying out. A token of any other preview is not found. */
export async function previewTheme(token: string, fetcher: typeof fetch = fetch): Promise<{ state: "ok"; theme: SiteTheme } | RefusedPreview> {
  const opened = await openPreview(token, fetcher);
  if ("state" in opened) return opened;
  return opened.theme ? { state: "ok", theme: opened.theme } : { state: "not-found" };
}

async function openPreview(token: string, fetcher: typeof fetch): Promise<{ data?: Entry; entries?: Entry[]; theme?: SiteTheme } | RefusedPreview> {
  const res = await fetcher(`${publicAPIBase}/preview`, {
    method: "POST",
    headers: { "content-type": "application/json" },
    body: JSON.stringify({ token }),
  });
  if (res.status === 410) return { state: "expired" };
  if (res.status === 401) return { state: "signed-out" };
  if (res.status === 403) return { state: "forbidden" };
  if (res.status === 404) return { state: "not-found" };
  if (!res.ok) throw new Error(`CMS /preview: ${res.status}`);
  return await res.json();
}

export type HomeRef = { type: string; slug: string };
export type LanguageSettings = { site_name?: string; tagline?: string; description?: string; home?: HomeRef };
export type SeoTypeDefaults = { title?: string; description?: string; noindex?: boolean };
export type TermSeoTemplates = {
  title?: string;
  description?: string;
  category?: SeoTypeDefaults;
  tag?: SeoTypeDefaults;
  post?: SeoTypeDefaults;
  page?: SeoTypeDefaults;
  [key: string]: string | SeoTypeDefaults | undefined;
};
export type LanguageFallback = Record<string, "hide" | "default">;
export type AnalyticsSettings = { provider: string; site_id: string };
/** An image chosen for a theme option; url is its site path. */
export type ThemeImage = { url: string; width?: number; height?: number; version?: string };
/** The theme chosen in the admin with its option values, or no value while SITE_THEME decides. */
export type SiteTheme = { key: string; options: Record<string, string | ThemeImage> };
export type SiteSettings = {
  theme?: SiteTheme;
  analytics?: AnalyticsSettings | null;
  google_site_verification?: string;
  bing_site_verification?: string;
  seo_templates?: TermSeoTemplates;
  default_share_image?: string;
  /** The square PNG chosen in Settings; url is its site path. */
  site_icon?: ThemeImage;
  language_fallback?: LanguageFallback;
  robots_txt?: string;
  languages: Record<string, LanguageSettings>;
  agent_settings?: AgentSettings;
  /** Set when agent settings are stored but the API cannot decode them; agent_settings is then absent. */
  agent_settings_unreadable?: boolean;
  comments?: PublicCommentsSettings;
};

type SettingsRead = { read: number; settings: Promise<SiteSettings> };

// A static build renders every page from one snapshot, so it asks once.
let buildSettings: SettingsRead | undefined;
let loadedBuildSettings: SiteSettings | undefined;
// In server mode one request reads the settings once: the middleware needs the
// AI policy for Content-Signal and must not add a second read to the page's.
// signal aborts when the front door stops waiting, which ends the request's reads.
// theme is what a theme preview draws the site with; a rewritten request keeps it.
const requestSettings = new AsyncLocalStorage<{ signal: AbortSignal | undefined; theme?: SiteTheme | undefined; preview: boolean; settings?: SettingsRead; loaded?: SiteSettings; aiPolicy?: Promise<SiteAIPolicy> }>();

function startSettingsRead(): SettingsRead {
  const read = ++readsStarted;
  return { read, settings: (async () => rememberSettings(read, (await get<{ data: SiteSettings }>("/settings")).data))() };
}

// Unreadable agent settings are not "nothing stored": they may reserve any use,
// so every use counts as reserved. That holds without the last policy read,
// which sitePolicy in api/internal/seocheck/seocheck.go cannot know. The
// surface and JSON-LD switches stay as last read.
function rememberSettings(read: number, settings: SiteSettings): SiteSettings {
  if (read > lastSettingsRead) {
    lastSettingsRead = read;
    lastRobotsTxt = settings.robots_txt;
  }
  if (settings.agent_settings_unreadable) {
    const reserved = { search: false, ai_input: false, ai_train: false };
    return { ...settings, agent_settings: { ...lastAgentSettings, ai_policy: reserved, ai_crawlers: {} } };
  }
  if (read > lastAgentSettingsRead) {
    lastAgentSettingsRead = read;
    lastAgentSettings = settings.agent_settings;
  }
  return settings;
}

/** The custom robots.txt of the last settings read that succeeded, for an outage. */
export function lastStoredRobotsTxt(): string | undefined {
  return lastRobotsTxt;
}

function currentSettingsRead(): SettingsRead {
  if (isStaticOutput) {
    buildSettings ??= startSettingsRead();
    return buildSettings;
  }
  const scope = requestSettings.getStore();
  if (!scope) return startSettingsRead();
  scope.settings ??= startSettingsRead();
  return scope.settings;
}

/** preview marks a request for a preview's address, whose pages leave analytics out. */
export function withRequestSettings<T>(fn: () => T, signal?: AbortSignal, preview = false): T {
  const outer = requestSettings.getStore();
  return requestSettings.run({ signal, theme: outer?.theme, preview: preview || outer?.preview === true }, fn);
}

/** Draws the rest of this request with theme instead of the site's own, as a preview. */
export function previewWithTheme(theme: SiteTheme): void {
  const scope = requestSettings.getStore();
  if (!scope) throw new Error("a theme preview needs a request");
  scope.theme = theme;
  scope.preview = true;
}

/** Reads outside this request's shared settings, for an internal answer that must reflect a just-saved theme. */
export async function freshSiteSettings(): Promise<SiteSettings> {
  return startSettingsRead().settings;
}

export async function siteSettings(): Promise<SiteSettings> {
  const read = await currentSettingsRead().settings;
  const scope = requestSettings.getStore();
  const settings = scope?.preview ? { ...read, ...(scope.theme && { theme: scope.theme }), analytics: null } : read;
  if (isStaticOutput) loadedBuildSettings = settings;
  else if (scope) scope.loaded = settings;
  return settings;
}

/** The settings the page already read, for a component that is not handed them. It never reads them itself. */
export function loadedSettings(): SiteSettings | undefined {
  return isStaticOutput ? loadedBuildSettings : requestSettings.getStore()?.loaded;
}

/** The policy to publish; stored is false when the settings read failed and the policy is the last stored one or the environment's. */
export type SiteAIPolicy = { policy: AIPolicy; stored: boolean };

// The last policy read from the stored settings. An outage serves it, so an
// owner's opt-out is not reversed by the environment defaults.
let lastStoredPolicy: AIPolicy | undefined;
// Reads can finish out of order; only a read started after the remembered one
// may replace it, so a slow read from before a save can't restore the old policy.
let readsStarted = 0;
let lastStoredRead = 0;
let lastSettingsRead = 0;
let lastAgentSettingsRead = 0;
let lastAgentSettings: AgentSettings | undefined;
let lastRobotsTxt: string | undefined;

/** Forgets the last stored policy, agent settings and robots.txt, as at renderer start. For tests. */
export function resetLastStoredAIPolicy(): void {
  lastStoredPolicy = undefined;
  lastStoredRead = 0;
  lastSettingsRead = 0;
  lastAgentSettingsRead = 0;
  lastAgentSettings = undefined;
  lastRobotsTxt = undefined;
}

// robots.txt and the AI signals never fail on a settings read: some crawlers
// treat a failing robots.txt as "disallow everything".
export function siteAIPolicy(): Promise<SiteAIPolicy> {
  const resolve = async (): Promise<SiteAIPolicy> => {
    const settingsRead = currentSettingsRead();
    try {
      const policy = resolveAIPolicy((await settingsRead.settings).agent_settings);
      if (settingsRead.read > lastStoredRead) {
        lastStoredPolicy = policy;
        lastStoredRead = settingsRead.read;
      }
      return { policy, stored: true };
    } catch (error) {
      const kept = lastStoredPolicy;
      console.warn(`site settings unavailable, publishing the ${kept ? "last stored" : "environment"} AI policy: ${String(error)}`);
      return { policy: kept ?? resolveAIPolicy(undefined), stored: false };
    }
  };
  const scope = requestSettings.getStore();
  if (!scope) return resolve();
  scope.aiPolicy ??= resolve();
  return scope.aiPolicy;
}

/**
 * Cache headers for a response built from the AI policy. The stored policy is
 * cached under site, which every settings save purges; the environment
 * fallback (last stored or environment) is never cached, so the stored policy returns once the API does.
 */
export function aiPolicyCacheHeaders({ stored }: SiteAIPolicy): Record<string, string> {
  return stored ? { "X-Cache-Tags": cacheTagsHeader(siteCacheTags()) } : { "Cache-Control": "no-store" };
}

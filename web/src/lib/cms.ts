// Read-only client for the CMS public API. In static mode it runs at build
// time; in server mode it runs inside the private renderer. The token never
// reaches the browser.
export type Language = { code: string; url_prefix: string; is_default: boolean; direction: "ltr" | "rtl" };
export type Seo = { title?: string; description?: string; canonical?: string; robots?: string; og_image?: string };
export type Entry = {
  id: string;
  type: "post" | "page";
  slug: string;
  lang: string;
  translation_group: string;
  title: string;
  body: PTBlock[];
  seo: Seo;
  published_at?: string;
  updated_at: string;
};
export type SearchHit = {
  type: "post" | "page";
  slug: string;
  title: string;
  excerpt: string;
  rank: number;
  url: string;
  published_at?: string;
};
export type SearchResult = { ok: true; hits: SearchHit[] } | { ok: false; reason: "invalid" | "busy" };
export type TranslationRef = { lang: string; slug: string };
export type Taxonomy = "category" | "tag";
export type TermSeo = { title?: string; description?: string };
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
export type TermTranslation = { id: string; lang: string; slug: string; count?: number };
export type EntryTerm = Pick<Term, "id" | "taxonomy" | "slug" | "name">;
// The archive's term carries its own published-entry count, as each translation does.
export type TermArchive = { term: Term; entries: Entry[]; translations: TermTranslation[] };
export type Redirect = {
  id: string;
  source_path: string;
  target: string;
  status: 301 | 302 | 307 | 410 | 451;
  created_at: string;
  updated_at: string;
};
export type MenuItem = { label: string; href?: string; new_tab: boolean; children?: MenuItem[] };
export type Menu = { id?: string; location: string; lang: string; name: string; items: MenuItem[] };
export type PTSpan ={ _type: "span"; text: string; marks?: string[] };
export type PTBlock = {
  _type: string;
  _key?: string;
  src?: string;
  alt?: string;
  caption?: string;
  width?: number;
  height?: number;
  style?: string;
  listItem?: "bullet" | "number";
  level?: number;
  children?: PTSpan[];
  markDefs?: { _key: string; _type: string; href?: string }[];
  code?: string;
  language?: string;
};

import { ApiError, createClient, type PublicPaths } from "./api/client";
import { isStaticOutput } from "./mode";

export { entryPath } from "./paths";

const base = process.env.CMS_API_URL ?? import.meta.env?.CMS_API_URL ?? "http://localhost:8795";
const publicAPIBase = new URL("/api/public/v1", base).href;
const token = process.env.CMS_PUBLIC_TOKEN ?? import.meta.env?.CMS_PUBLIC_TOKEN ?? "";

async function request(path: string): Promise<Response> {
  return fetch(new URL(path, base), { headers: { Authorization: `Bearer ${token}` } });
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

export const languages = async () => (await get<{ data: Language[] }>("/api/v1/public/languages")).data;
export const entries = async (lang = "", type = "") =>
  (await get<{ data: Entry[] }>(`/api/v1/public/entries?lang=${esc(lang)}&type=${esc(type)}`)).data;
// One page of published entries plus the published count per language.
export const entriesPage = async (lang: string, type: string, limit: number, offset: number) =>
  await get<{ data: Entry[]; counts: Record<string, number> }>(
    `/api/v1/public/entries?lang=${esc(lang)}&type=${esc(type)}&limit=${limit}&offset=${offset}`,
  );
export const menu = async (location: string, lang: string) =>
  (await getOptional<{ data: Menu }>(`/api/v1/public/menus/${esc(location)}/${esc(lang)}`))?.data ?? null;
export const redirects = async () => (await get<{ data: Redirect[] }>("/api/v1/public/redirects")).data;

export async function searchEntries(lang: string, query: string, limit = 20, fetcher?: typeof fetch): Promise<SearchResult> {
  const api = createClient<PublicPaths>({ baseUrl: publicAPIBase, fetch: fetcher ?? fetch });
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

// Every term in every language, with its published-entry count.
export async function terms(): Promise<Term[]> {
  const out: Term[] = [];
  for (let offset = 0; ; offset += termPageSize) {
    const page = (await get<{ data: Term[] }>(`/api/v1/public/terms?limit=${termPageSize}&offset=${offset}`)).data;
    out.push(...page);
    if (page.length < termPageSize) return out;
  }
}

export async function termArchive(taxonomy: Taxonomy, lang: string, slug: string, limit: number, offset: number): Promise<TermArchive | null> {
  const result = await getOptional<{ data: Entry[]; term: Term; translations: TermTranslation[] }>(
    `/api/v1/public/terms/${esc(taxonomy)}/${esc(lang)}/${esc(slug)}/entries?limit=${limit}&offset=${offset}`,
  );
  return result ? { term: result.term, entries: result.data, translations: result.translations } : null;
}

export async function publishedEntry(
  type: "post" | "page",
  lang: string,
  slug: string,
): Promise<{ entry: Entry; translations: TranslationRef[]; terms: EntryTerm[] } | null> {
  const result = await getOptional<{ data: Entry; translations: TranslationRef[]; terms: EntryTerm[] | null }>(
    `/api/v1/public/entries/${esc(type)}/${esc(lang)}/${esc(slug)}`,
  );
  return result ? { entry: result.data, translations: result.translations, terms: result.terms ?? [] } : null;
}

export type HomeRef = { type: "post" | "page"; slug: string };
export type LanguageSettings = { site_name?: string; tagline?: string; home?: HomeRef };
export type TermSeoTemplates = {
  title?: string;
  description?: string;
  category?: { title?: string; description?: string };
  tag?: { title?: string; description?: string };
};
export type SiteSettings = {
  google_site_verification?: string;
  bing_site_verification?: string;
  seo_templates?: TermSeoTemplates;
  languages: Record<string, LanguageSettings>;
};

// A static build renders every page from one snapshot, so it asks once.
let buildSettings: Promise<SiteSettings> | undefined;
export function siteSettings(): Promise<SiteSettings> {
  const load = async () => (await get<{ data: SiteSettings }>("/api/v1/public/settings")).data;
  if (!isStaticOutput) return load();
  buildSettings ??= load();
  return buildSettings;
}

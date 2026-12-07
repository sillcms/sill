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
export type TranslationRef = { lang: string; slug: string };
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

export { entryPath } from "./paths";

const base = process.env.CMS_API_URL ?? import.meta.env?.CMS_API_URL ?? "http://localhost:8795";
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
export const menu = async (location: string, lang: string) =>
  (await getOptional<{ data: Menu }>(`/api/v1/public/menus/${esc(location)}/${esc(lang)}`))?.data ?? null;
export const redirects = async () => (await get<{ data: Redirect[] }>("/api/v1/public/redirects")).data;

export async function publishedEntry(
  type: "post" | "page",
  lang: string,
  slug: string,
): Promise<{ entry: Entry; translations: TranslationRef[] } | null> {
  const result = await getOptional<{ data: Entry; translations: TranslationRef[] }>(
    `/api/v1/public/entries/${esc(type)}/${esc(lang)}/${esc(slug)}`,
  );
  return result ? { entry: result.data, translations: result.translations } : null;
}

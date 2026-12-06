// Read-only client for the CMS public API. Runs only at build time, so the
// token never reaches the browser.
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
};
export type Redirect = {
  id: string;
  source_path: string;
  target: string;
  status: 301 | 302 | 307 | 410 | 451;
  created_at: string;
  updated_at: string;
};
export type PTSpan = { _type: "span"; text: string; marks?: string[] };
export type PTBlock = {
  _type: string;
  _key?: string;
  style?: string;
  listItem?: "bullet" | "number";
  children?: PTSpan[];
  markDefs?: { _key: string; _type: string; href?: string }[];
};

const base = process.env.CMS_API_URL ?? import.meta.env.CMS_API_URL ?? "http://localhost:8795";
const token = process.env.CMS_PUBLIC_TOKEN ?? import.meta.env.CMS_PUBLIC_TOKEN ?? "";

async function get<T>(path: string): Promise<T> {
  const res = await fetch(new URL(path, base), { headers: { Authorization: `Bearer ${token}` } });
  if (!res.ok) throw new Error(`CMS ${path}: ${res.status}`);
  return (await res.json()) as T;
}

export const languages = async () => (await get<{ data: Language[] }>("/api/v1/public/languages")).data;
export const entries = async () => (await get<{ data: Entry[] }>("/api/v1/public/entries")).data;
export const redirects = async () => (await get<{ data: Redirect[] }>("/api/v1/public/redirects")).data;

// URL scheme (matches the sites' WPML setup): default language has no prefix.
//   page "home" -> /            page "about" -> /about/
//   post "hello" -> /blog/hello/   other languages -> /de/...
export function entryPath(e: Pick<Entry, "type" | "slug" | "lang">, langs: Language[]): string {
  const lang = langs.find((l) => l.code === e.lang);
  const prefix = lang && !lang.is_default && lang.url_prefix ? `${lang.url_prefix}/` : "";
  if (e.type === "page" && e.slug === "home") return `/${prefix}`;
  return e.type === "post" ? `/${prefix}blog/${e.slug}/` : `/${prefix}${e.slug}/`;
}

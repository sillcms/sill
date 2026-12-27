import { spawn } from "node:child_process";
import { existsSync, mkdtempSync, readFileSync, rmSync } from "node:fs";
import { createServer, type Server } from "node:http";
import { join } from "node:path";
import { afterAll, beforeAll, expect, test } from "bun:test";
import { modelWithTopic } from "./content-model";
import { startRenderer } from "./renderer-server";

const webRoot = new URL("..", import.meta.url).pathname;
const apiPrefix = "/api/public/v1";
const themes = ["starter", "business", "twentytwentyfive"];

const languages = [
  { code: "en", url_prefix: "", is_default: true, direction: "ltr" },
  { code: "de", url_prefix: "de", is_default: false, direction: "ltr" },
];
const summary = (id: string, taxonomy: string, slug: string, name: string) => ({ id, taxonomy, slug, name });
const climate = summary("climate-en", "topic", "climate", "Climate");
const klima = summary("climate-de", "topic", "klima", "Klima");
const partOne = summary("part-one", "series", "part-one", "Part one");
const news = summary("news", "category", "news", "News");

const entry = (type: string, lang: string, slug: string, day: number, terms: (typeof climate)[]) => ({
  id: `${type}-${lang}-${slug}`,
  type,
  lang,
  slug,
  translation_group: `${type}-${lang}-${slug}`,
  title: `Title of ${slug}`,
  body: [],
  seo: {},
  published_at: `2026-01-${String(day).padStart(2, "0")}T00:00:00Z`,
  updated_at: "2026-02-01T00:00:00Z",
  translations: [],
  terms,
});
const entries = [
  entry("event", "en", "launch", 20, [climate]),
  entry("post", "en", "tagged", 19, [climate, partOne, news]),
  ...Array.from({ length: 9 }, (_, index) => entry("post", "en", `older-${index}`, 18 - index, [climate])),
  entry("post", "en", "plain", 2, [news]),
  entry("page", "en", "home", 1, []),
  entry("post", "de", "hallo", 1, [klima]),
];
const listed = (termID: string) => entries.filter((item) => item.terms.some((term) => term.id === termID));
const term = (item: typeof climate, lang: string, group: string, extra: Record<string, unknown> = {}) => ({
  ...item,
  lang,
  description: "",
  translation_group: group,
  count: listed(item.id).length,
  ...extra,
});
const terms = [
  term(climate, "en", "climate"),
  term(klima, "de", "climate"),
  term(summary("empty", "topic", "empty", "Empty"), "en", "empty"),
  term(partOne, "en", "part-one"),
  term(news, "en", "news"),
];

function answer(path: string, query: URLSearchParams): unknown {
  if (path === "/content-model") return { data: modelWithTopic() };
  if (path === "/languages") return { data: languages };
  if (path === "/settings") return { data: { languages: { en: { site_name: "Fixture" } }, seo_templates: { tag: { noindex: true } } } };
  if (path === "/redirects") return { data: [] };
  if (path === "/terms") return { data: terms.filter((item) => item.lang === query.get("lang")), next_cursor: null };
  if (path === "/entries") {
    const type = query.get("type");
    const data = entries.filter((item) => item.lang === query.get("lang") && (!type || item.type === type));
    return { data, next_cursor: null, counts: { [query.get("lang") ?? ""]: data.length } };
  }
  const [resource, first, lang, slug, list] = path.split("/").slice(1);
  if (resource === "comments") return { data: [], more: false };
  if (resource === "entries") {
    const data = entries.find((item) => item.type === first && item.lang === lang && item.slug === slug);
    return data && { data };
  }
  if (resource === "terms" && list === "entries") {
    const found = terms.find((item) => item.taxonomy === first && item.lang === lang && item.slug === slug);
    if (!found) return undefined;
    const translations = terms.filter((item) => item.translation_group === found.translation_group && item.id !== found.id);
    const page = Number(query.get("page"));
    const limit = Number(query.get("limit"));
    return { term: found, translations, data: listed(found.id).slice((page - 1) * limit, page * limit), next_cursor: null };
  }
  return undefined;
}

let api: Server;
let env: NodeJS.ProcessEnv;
let work = "";
const requests: string[] = [];

beforeAll(async () => {
  work = mkdtempSync(join(webRoot, ".taxonomies-"));
  api = createServer((req, res) => {
    const url = new URL(req.url ?? "/", "http://cms.test");
    const path = url.pathname.slice(apiPrefix.length);
    requests.push(path);
    const body = answer(path, url.searchParams);
    res.writeHead(body ? 200 : 404, { "content-type": "application/json" }).end(JSON.stringify(body ?? { error: "not found" }));
  });
  await new Promise<void>((resolve) => api.listen(0, "127.0.0.1", resolve));
  const address = api.address();
  if (!address || typeof address === "string") throw new Error("mock CMS did not bind");
  const apiURL = `http://127.0.0.1:${address.port}`;
  env = { ...process.env, ASTRO_TELEMETRY_DISABLED: "1", CMS_API_URL: apiURL, CMS_MEDIA_URL: apiURL, SITE_URL: "https://topics.test/" };
});

afterAll(async () => {
  await new Promise<void>((resolve) => api.close(() => resolve()));
  rmSync(work, { recursive: true, force: true });
});

async function build(output: "server" | "static"): Promise<string> {
  const outDir = join(work, output);
  const child = spawn("bun", ["run", "build"], {
    cwd: webRoot,
    env: { ...env, OUTPUT: output, ASTRO_OUT_DIR: outDir, ASTRO_CACHE_DIR: join(work, "cache") },
    stdio: ["ignore", "pipe", "pipe"],
  });
  let log = "";
  child.stdout.on("data", (data) => (log += data));
  child.stderr.on("data", (data) => (log += data));
  if ((await new Promise<number | null>((resolve) => child.on("close", resolve))) !== 0) throw new Error(`${output} build failed\n${log}`);
  return outDir;
}

const main = (html: string) => /<main\b[\s\S]*<\/main>/.exec(html)?.[0] ?? "";
const titles = (html: string) => [...main(html).matchAll(/Title of ([a-z0-9-]+)/g)].map((match) => match[1]);
const newestTen = entries.slice(0, 10).map((item) => item.slug);
const alternates = [
  ["en", "https://topics.test/topics/climate/"],
  ["de", "https://topics.test/de/topics/klima/"],
  ["x-default", "https://topics.test/topics/climate/"],
].map(([lang, href]) => `<link rel="alternate" hreflang="${lang}" href="${href}">`);

test("server mode renders a declared taxonomy's archives and an entry's terms in every theme", async () => {
  const outDir = await build("server");
  for (const theme of themes) {
    const { port, child } = await startRenderer(join(outDir, "server", "entry.mjs"), { cwd: webRoot, env: { ...env, SITE_THEME: theme } });
    try {
      const page = async (path: string) => {
        const response = await fetch(`http://127.0.0.1:${port}${path}`, { redirect: "manual" });
        return { status: response.status, headers: response.headers, html: await response.text() };
      };
      const archive = await page("/topics/climate/");
      expect(archive.status, theme).toBe(200);
      expect(titles(archive.html), theme).toEqual(newestTen);
      const text = main(archive.html).replace(/<[^>]*>/g, " ");
      expect(text.indexOf("Topic"), theme).toBeGreaterThanOrEqual(0);
      expect(text.indexOf("Topic"), theme).toBeLessThan(text.indexOf("Climate"));
      for (const link of alternates) expect(archive.html, theme).toContain(link);
      expect(archive.html, theme).not.toContain('name="robots"');
      expect(archive.headers.get("X-Cache-Tags"), theme).toContain("term:climate-en, term:climate-de");

      const second = await page("/topics/climate/page/2/");
      expect(titles(second.html), theme).toEqual(["older-8"]);
      const first = await page("/topics/climate/page/1/");
      expect([first.status, first.headers.get("location")], theme).toEqual([301, "/topics/climate/"]);
      for (const missing of ["/topics/nope/", "/topics/climate/page/3/", "/series/part-one/"]) expect((await page(missing)).status, `${theme} ${missing}`).toBe(404);
      expect((await page("/de/topics/klima/")).status, theme).toBe(200);

      requests.length = 0;
      const post = await page("/blog/tagged/");
      const read = requests.filter((path) => !/^\/(menus|globals)\//.test(path)).sort();
      expect(read, theme).toEqual(["/comments/post-en-tagged", "/content-model", "/entries/post/en/tagged", "/languages", "/settings"]);
      expect(main(post.html), theme).toContain(
        '<dl class="entry-terms"><dt>Topics</dt><dd><a href="/topics/climate/" rel="tag">Climate</a></dd><dt>Series</dt><dd>Part one</dd></dl>',
      );
      expect(post.headers.get("X-Cache-Tags"), theme).toContain("term:climate-en, term:part-one");
      expect(main((await page("/events/launch/")).html), theme).toContain('<a href="/topics/climate/" rel="tag">Climate</a>');
      expect((await page("/blog/plain/")).html, theme).not.toContain("entry-terms");
    } finally {
      child.kill();
    }
  }
}, 240_000);

test("a static build writes a declared taxonomy's archives, sitemap entries and page/1/ redirect", async () => {
  const outDir = await build("static");
  const read = (path: string) => readFileSync(join(outDir, path), "utf8");
  expect(titles(read("topics/climate/index.html"))).toEqual(newestTen);
  expect(titles(read("topics/climate/page/2/index.html"))).toEqual(["older-8"]);
  expect(titles(read("de/topics/klima/index.html"))).toEqual(["hallo"]);
  expect(existsSync(join(outDir, "series"))).toBe(false);
  expect(read("blog/tagged/index.html")).toContain('<a href="/topics/climate/" rel="tag">Climate</a>');
  expect(read("_redirects").split("\n")).toContain("/topics/climate/page/1/ /topics/climate/ 301");
  const sitemap = read("sitemap-en.xml");
  expect(sitemap).toContain("<loc>https://topics.test/topics/climate/</loc>");
  for (const absent of ["/topics/empty/", "part-one", "undefined"]) expect(sitemap).not.toContain(absent);
}, 240_000);

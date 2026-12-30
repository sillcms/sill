import { existsSync, mkdtempSync, readFileSync, rmSync } from "node:fs";
import { createServer, type Server, type ServerResponse } from "node:http";
import { join } from "node:path";
import { afterAll, beforeAll, expect, test } from "bun:test";
import { builtinContentModel, type ContentModel } from "../src/lib/cms";
import { startRenderer, type StartedRenderer } from "./renderer-server";

const webRoot = new URL("..", import.meta.url).pathname;
const apiPrefix = "/api/public/v1";
const siteURL = "https://home-fallback.test/";

const block = (text: string) => ({ _type: "block", style: "normal", markDefs: [], children: [{ _type: "span", text }] });
let sequence = 0;
function makeEntry(type: string, lang: string, slug: string, title: string, publishedIndex = 1) {
  sequence += 1;
  const suffix = String(sequence).padStart(12, "0");
  return {
    id: `00000000-0000-4000-8000-${suffix}`,
    type,
    lang,
    slug,
    title,
    body: [block(`${title} body`)],
    translation_group: `00000000-0000-4000-9000-${suffix}`,
    seo: {},
    published_at: `2026-01-${String(Math.min(publishedIndex, 28)).padStart(2, "0")}T00:00:00Z`,
    updated_at: `2026-01-${String(Math.min(publishedIndex, 28)).padStart(2, "0")}T00:00:00Z`,
    translations: [],
    terms: [],
  };
}
type FixtureEntry = ReturnType<typeof makeEntry>;

const englishPosts = Array.from({ length: 11 }, (_, index) => makeEntry("post", "en", `english-post-${index + 1}`, `English post ${index + 1}`, 28 - index));
const germanPosts = Array.from({ length: 2 }, (_, index) => makeEntry("post", "de", `german-post-${index + 1}`, `German post ${index + 1}`, 20 - index));
const frenchPosts = Array.from({ length: 2 }, (_, index) => makeEntry("post", "fr", `french-post-${index + 1}`, `French post ${index + 1}`, 18 - index));
const germanStart = makeEntry("page", "de", "start", "German start page", 1);
const englishHome = makeEntry("page", "en", "home", "English homepage", 2);
const seedEntries = [...englishPosts, ...germanPosts, ...frenchPosts, germanStart];

const state: {
  entries: FixtureEntry[];
  homes: Record<string, { type: string; slug: string }>;
  fallback: { post: "hide" | "default"; page: "hide" | "default" };
  model: ContentModel;
} = { entries: [], homes: {}, fallback: { post: "hide", page: "hide" }, model: builtinContentModel };

function resetFixture() {
  state.entries = [...seedEntries];
  state.homes = {};
  state.fallback = { post: "hide", page: "hide" };
  state.model = builtinContentModel;
}
resetFixture();

const languages = [
  { code: "en", url_prefix: "", is_default: true, direction: "ltr" },
  { code: "de", url_prefix: "de", is_default: false, direction: "ltr" },
  { code: "fr", url_prefix: "fr", is_default: false, direction: "ltr" },
];

function json(res: ServerResponse, data: unknown, status = 200) {
  res.writeHead(status, { "content-type": "application/json" }).end(JSON.stringify(data));
}

function sorted(entries: FixtureEntry[]): FixtureEntry[] {
  return entries.sort((a, b) => b.published_at.localeCompare(a.published_at) || b.id.localeCompare(a.id));
}

function entryAnswer(type: string, lang: string, slug: string): FixtureEntry | undefined {
  const exact = state.entries.find((entry) => entry.type === type && entry.lang === lang && entry.slug === slug);
  if (exact) return exact;
  if (type !== "post" && type !== "page") return undefined;
  if (state.fallback[type] !== "default") return undefined;
  const fallback = languages.find((language) => language.is_default)?.code;
  if (!fallback || fallback === lang) return undefined;
  return state.entries.find((entry) => entry.type === type && entry.lang === fallback && entry.slug === slug);
}

function answer(path: string, query: URLSearchParams): unknown {
  if (path === "/languages") return { data: languages };
  if (path === "/content-model") return { data: state.model };
  if (path === "/settings") {
    return {
      data: {
        language_fallback: state.fallback,
        languages: Object.fromEntries(
          languages.map(({ code }) => [
            code,
            {
              site_name: code === "en" ? "Home fallback fixture" : `Fixture ${code}`,
              ...(state.homes[code] ? { home: state.homes[code] } : {}),
            },
          ]),
        ),
      },
    };
  }
  if (path === "/redirects") return { data: [] };
  if (path === "/terms") return { data: [], next_cursor: null };
  if (path === "/entries") {
    const type = query.get("type") ?? "";
    const lang = query.get("lang") ?? "";
    const limit = Number(query.get("limit") ?? 50);
    const page = Number(query.get("page") ?? 1);
    const cursor = query.get("cursor");
    const offset = cursor ? Number(cursor) : (page - 1) * limit;
    const all = sorted(state.entries.filter((entry) => (!type || entry.type === type) && (!lang || entry.lang === lang)));
    const counts = Object.fromEntries(languages.map(({ code }) => [code, state.entries.filter((entry) => (!type || entry.type === type) && entry.lang === code).length]));
    return { data: all.slice(offset, offset + limit), next_cursor: offset + limit < all.length ? String(offset + limit) : null, counts };
  }
  const entryMatch = path.match(/^\/entries\/([^/]+)\/([^/]+)\/([^/]+)$/);
  if (entryMatch) {
    const [, type, lang, slug] = entryMatch;
    const entry = type && lang && slug ? entryAnswer(type, lang, slug) : undefined;
    return entry ? { data: entry } : undefined;
  }
  const menuMatch = path.match(/^\/menus\/([^/]+)\/([^/]+)$/);
  if (menuMatch) {
    const [, location, lang] = menuMatch;
    return { data: { location, lang, name: location, items: [] } };
  }
  const globalMatch = path.match(/^\/globals\/([^/]+)$/);
  if (globalMatch) return { data: {} };
  if (path.startsWith("/comments/")) return { data: [], more: false };
  return undefined;
}

function mockCMS(): Server {
  return createServer((req, res) => {
    const url = new URL(req.url ?? "/", "http://cms.test");
    if (!url.pathname.startsWith(apiPrefix)) return json(res, { error: "not found" }, 404);
    const body = answer(url.pathname.slice(apiPrefix.length), url.searchParams);
    return json(res, body ?? { error: "not found" }, body === undefined ? 404 : 200);
  });
}

async function buildOutput(output: "server" | "static", outDir: string): Promise<void> {
  const child = Bun.spawn(["bun", "run", "build"], {
    cwd: webRoot,
    env: {
      ...process.env,
      OUTPUT: output,
      ASTRO_OUT_DIR: outDir,
      ASTRO_CACHE_DIR: join(work, `${output}-cache`),
      ASTRO_TELEMETRY_DISABLED: "1",
      CMS_API_URL: apiURL,
      CMS_MEDIA_URL: apiURL,
      SITE_URL: siteURL,
      SITE_THEME: "starter",
    },
    stdout: "pipe",
    stderr: "pipe",
  });
  const [stdout, stderr, code] = await Promise.all([new Response(child.stdout).text(), new Response(child.stderr).text(), child.exited]);
  if (code !== 0) throw new Error(`${output} build failed\n${stdout}\n${stderr}`);
}

function canonical(html: string, href: string): boolean {
  return new RegExp(`<link(?=[^>]*rel="canonical")(?=[^>]*href="${href.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")}")[^>]*>`).test(html);
}

function tags(response: Response): string[] {
  return (response.headers.get("X-Cache-Tags") ?? "").split(",").map((tag) => tag.trim());
}

let api: Server;
let apiURL = "";
let work = "";
let renderer: StartedRenderer | undefined;
let origin = "";

beforeAll(async () => {
  work = mkdtempSync(join(webRoot, ".home-fallback-"));
  api = mockCMS();
  await new Promise<void>((resolve) => api.listen(0, "127.0.0.1", resolve));
  const address = api.address();
  if (!address || typeof address === "string") throw new Error("mock CMS did not bind");
  apiURL = `http://127.0.0.1:${address.port}`;
  const serverOut = join(work, "server-out");
  await buildOutput("server", serverOut);
  renderer = await startRenderer(join(serverOut, "server", "entry.mjs"), {
    cwd: webRoot,
    env: { ...process.env, CMS_API_URL: apiURL, CMS_MEDIA_URL: apiURL, SITE_URL: siteURL, SITE_THEME: "starter" },
  });
  origin = `http://127.0.0.1:${renderer.port}`;
}, 180_000);

afterAll(async () => {
  renderer?.child.kill();
  await new Promise<void>((resolve) => api.close(() => resolve()));
  rmSync(work, { recursive: true, force: true });
});

test("the live language roots answer the first post list page", async () => {
  resetFixture();
  const root = await fetch(`${origin}/`);
  expect(root.status).toBe(200);
  const html = await root.text();
  expect(html).toContain("English post 1");
  expect(html).toContain('href="/blog/page/2/"');
  expect(canonical(html, "https://home-fallback.test/blog/")).toBe(true);
  for (const tag of ["list:post:en", "lang:en", "site"]) expect(tags(root)).toContain(tag);

  const german = await fetch(`${origin}/de/`);
  expect(german.status).toBe(200);
  const germanHtml = await german.text();
  expect(germanHtml).toContain("German post 1");
  expect(canonical(germanHtml, "https://home-fallback.test/de/blog/")).toBe(true);
  for (const tag of ["list:post:de", "lang:de", "site"]) expect(tags(german)).toContain(tag);

  expect((await fetch(`${origin}/no-such-address/`)).status).toBe(404);
  expect((await fetch(`${origin}/home/`)).status).toBe(404);
  expect((await fetch(`${origin}/index.md`)).status).toBe(404);
});

test("the live root keeps the list's empty state when there are no posts", async () => {
  resetFixture();
  const kept = state.entries;
  state.entries = state.entries.filter((entry) => !(entry.type === "post" && entry.lang === "en"));
  const response = await fetch(`${origin}/`);
  const html = await response.text();
  state.entries = kept;
  expect(response.status).toBe(200);
  expect(html).toContain("No posts have been published yet.");
});

test("a published, chosen or borrowed homepage wins the live root", async () => {
  resetFixture();
  state.entries = [...state.entries, englishHome];
  let response = await fetch(`${origin}/`);
  expect(response.status).toBe(200);
  let html = await response.text();
  expect(html).toContain("English homepage");
  expect(html).not.toContain("English post 1");

  resetFixture();
  state.homes.de = { type: "page", slug: "start" };
  response = await fetch(`${origin}/de/`);
  expect(response.status).toBe(200);
  html = await response.text();
  expect(html).toContain("German start page");
  expect(html).not.toContain("German post 1");

  resetFixture();
  state.entries = [...state.entries, englishHome];
  state.fallback.page = "default";
  response = await fetch(`${origin}/de/`);
  expect(response.status).toBe(200);
  html = await response.text();
  expect(html).toContain("English homepage");
  expect(html).not.toContain("German post 1");
});

test("a post type without a public address keeps the root at 404", async () => {
  resetFixture();
  const kept = state.model;
  state.model = {
    ...builtinContentModel,
    types: builtinContentModel.types.map((type) => (type.key === "post" ? { ...type, url_pattern: "" } : type)),
  };
  const response = await fetch(`${origin}/`);
  await response.text();
  state.model = kept;
  expect(response.status).toBe(404);
});

test("a static build writes the same fallback roots and keeps a homepage first", async () => {
  resetFixture();
  state.homes.de = { type: "page", slug: "start" };
  const outDir = join(work, "static-out");
  await buildOutput("static", outDir);

  const root = readFileSync(join(outDir, "index.html"), "utf8");
  expect(root).toContain("English post 1");
  expect(root).toContain('href="/blog/page/2/"');
  expect(canonical(root, "https://home-fallback.test/blog/")).toBe(true);

  const french = readFileSync(join(outDir, "fr/index.html"), "utf8");
  expect(french).toContain("French post 1");
  expect(canonical(french, "https://home-fallback.test/fr/blog/")).toBe(true);

  const german = readFileSync(join(outDir, "de/index.html"), "utf8");
  expect(german).toContain("German start page");
  expect(german).not.toContain("German post 1");
  expect(existsSync(join(outDir, "no-such-address/index.html"))).toBe(false);
  expect(existsSync(join(outDir, "index.md"))).toBe(false);
  const sitemap = readFileSync(join(outDir, "sitemap-en.xml"), "utf8");
  expect(sitemap).not.toContain("<loc>https://home-fallback.test/</loc>");
}, 180_000);

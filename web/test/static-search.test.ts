import { mkdtempSync, readdirSync, readFileSync, rmSync } from "node:fs";
import { createServer, type Server } from "node:http";
import { join } from "node:path";
import { gunzipSync } from "node:zlib";
import { afterAll, beforeAll, expect, test } from "bun:test";
import { builtinContentModel, type ContentModel } from "../src/lib/cms";
import { writeSearchIndex } from "../src/lib/search-index";
import { themes } from "../src/themes/index";

// A static export of every theme, searched in a real browser from a server
// that has nothing but the exported files.

const webRoot = new URL("..", import.meta.url).pathname;
const apiPrefix = "/api/public/v1";
// The policy docs/guides/hosting.md gives for a static host. Browsers post each violation to /csp-report.
const policy = "default-src 'none'; script-src 'self' 'wasm-unsafe-eval'; style-src 'self'; img-src 'self' data:; font-src 'self'; connect-src 'self'; form-action 'self'; base-uri 'none'; report-uri /csp-report";

const languages = [
  { code: "en", url_prefix: "", is_default: true, direction: "ltr" },
  { code: "he", url_prefix: "he", is_default: false, direction: "rtl" },
  { code: "ar", url_prefix: "ar", is_default: false, direction: "rtl" },
  { code: "de", url_prefix: "de", is_default: false, direction: "ltr" },
  { code: "fr", url_prefix: "fr", is_default: false, direction: "ltr" },
];
const [post] = builtinContentModel.types;
if (!post) throw new Error("the built-in model has no post type");
const model: ContentModel = {
  ...builtinContentModel,
  types: [...builtinContentModel.types, { ...post, key: "memo", label: "Memos", singular: "memo", plural: "memos", url_pattern: "/memos/{slug}", search: false }],
};

const block = (text: string) => ({ _type: "block", _key: text, style: "normal", markDefs: [], children: [{ _type: "span", text }] });
const entry = (type: string, lang: string, slug: string, title: string, body: unknown[], extra: Record<string, unknown> = {}) => ({
  id: `${type}-${lang}-${slug}`,
  type,
  lang,
  slug,
  title,
  body,
  translation_group: `${type}-${lang}-${slug}`,
  seo: {},
  published_at: "2026-03-05T22:30:00Z",
  updated_at: "2026-03-05T22:30:00Z",
  translations: [],
  terms: [],
  ...extra,
});
const hiddenSection = { _type: "sectionCta", _key: "off", heading: "Zyhidden", button: { text: "No", href: "/no/" }, settings: { hidden: true } };
const entries = [
  entry("page", "en", "home", "Harbour front", [block("Boats and gulls")]),
  entry("post", "en", "lantern", "The old <lantern>", [block("Keepers lit the lanterns & watched 1 < 2 ships"), hiddenSection], { fields: { undeclared: "Zyfield" }, terms: [{ id: "news", taxonomy: "category", slug: "news", name: "News" }] }),
  // Astro writes "<" as it is in an attribute, so this title puts a "<main>" in the page's head.
  entry("post", "en", "main-event", "The <main> event", [block("Doors open at seven")]),
  entry("post", "en", "noindex", "Zynoindex", [block("Zynoindex lantern")], { seo: { robots: "noindex, follow" } }),
  entry("memo", "en", "memo", "Zymemo", [block("Zymemo lantern")]),
  entry("page", "he", "home", "דף הבית", [block("ברוכים הבאים")]),
  entry("post", "he", "gan", "הגן הקסום", [block("הילדים שיחקו ליד המגדלור")]),
  entry("post", "ar", "kitab", "الكتاب الجديد", [block("قرأ الأولاد في المكتبة")]),
  // The only German page is noindex, so the German search page has nothing to search.
  entry("page", "de", "home", "Startseite", [block("Zygerman lantern")], { seo: { robots: "noindex" } }),
  // Both French entries are searchable, but the search page and the post list have their addresses.
  entry("page", "fr", "search", "Zyrecherche", [block("Zyfrench lantern")]),
  entry("page", "fr", "blog", "Zyjournal", [block("Zyfrench lantern")]),
];

function answer(path: string, query: URLSearchParams): unknown {
  const lang = query.get("lang");
  if (path === "/content-model") return { data: model };
  if (path === "/languages") return { data: languages };
  // German shows the English posts it has no translation of.
  if (path === "/settings") return { data: { languages: { en: { site_name: "Zysitename" } }, language_fallback: { post: "default" } } };
  if (path === "/redirects") return { data: [] };
  if (path === "/terms") return { data: lang === "en" ? [{ id: "news", taxonomy: "category", slug: "news", name: "News", lang, description: "Zydescription", translation_group: "news", count: 1 }] : [], next_cursor: null };
  if (path === "/comments/post-en-lantern") {
    return {
      data: [
        { id: "00000000-0000-4000-8000-000000000020", name: "A reader", body: 'Zycomment lantern <script>alert("zyx")</script><img src="https://evil.example/x">', created_at: "2026-03-06T10:00:00Z" },
        { id: "00000000-0000-4000-8000-000000000021", parent_id: "00000000-0000-4000-8000-000000000020", name: "Another reader", body: "Zyanswer", created_at: "2026-03-06T11:00:00Z" },
      ],
      more: false,
    };
  }
  if (path.startsWith("/comments/")) return { data: [], more: false };
  if (path === "/entries") {
    const type = query.get("type");
    return { data: entries.filter((item) => item.lang === lang && (!type || item.type === type)), next_cursor: null, counts: {} };
  }
  if (path === "/terms/category/en/news/entries") return { term: { id: "news", taxonomy: "category", slug: "news", name: "News", lang: "en", description: "Zydescription", translation_group: "news", count: 1 }, translations: [], data: entries.filter((item) => item.slug === "lantern"), next_cursor: null };
  if (path === "/menus/header/en") return { data: { location: "header", lang: "en", name: "header", items: [{ id: "m", label: "Zymenu", href: "/", new_tab: false, children: [] }] } };
  return undefined;
}

const listen = async (server: Server): Promise<string> => {
  await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", resolve));
  const address = server.address();
  if (!address || typeof address === "string") throw new Error("the server did not bind");
  return `http://127.0.0.1:${address.port}`;
};
const close = (server: Server) =>
  new Promise<void>((resolve) => {
    server.close(() => resolve());
    server.closeAllConnections();
  });

let work = "";
let site: Server;
let origin = "";
let theme = "";
let blocked = "";
let holdNextFragment = false;
const requests: string[] = [];
const violations: string[] = [];
const outDir = (key: string) => join(work, `site-${key}`);

async function build(key: string, apiURL: string, extra: Record<string, string> = {}) {
  const child = Bun.spawn(["bun", "run", "build"], {
    cwd: webRoot,
    env: { ...process.env, OUTPUT: "static", ASTRO_OUT_DIR: outDir(key), ASTRO_CACHE_DIR: join(work, "cache"), ASTRO_TELEMETRY_DISABLED: "1", CMS_API_URL: apiURL, CMS_MEDIA_URL: apiURL, SITE_URL: "https://search.test/", SITE_THEME: key, ...extra },
    stdout: "pipe",
    stderr: "pipe",
  });
  const [stdout, stderr] = await Promise.all([new Response(child.stdout).text(), new Response(child.stderr).text()]);
  return { code: await child.exited, log: `${stdout}\n${stderr}` };
}

let failedBuild: { code: number; log: string };

beforeAll(async () => {
  work = mkdtempSync(join(webRoot, ".static-search-"));
  const api = createServer((req, res) => {
    const url = new URL(req.url ?? "/", "http://cms.test");
    const body = answer(url.pathname.slice(apiPrefix.length), url.searchParams);
    res.writeHead(body ? 200 : 404, { "content-type": "application/json" }).end(JSON.stringify(body ?? { error: "not found" }));
  });
  const apiURL = await listen(api);
  for (const key of Object.keys(themes)) {
    const { code, log } = await build(key, apiURL);
    if (code !== 0) throw new Error(`build failed for ${key}\n${log}`);
  }
  failedBuild = await build("starter-without-indexer", apiURL, { SITE_THEME: "starter", PAGEFIND_EXTENDED_BINARY_PATH: join(work, "no-such-program") });
  // From here on only the exported files are left.
  await close(api);

  const types: Record<string, string> = { html: "text/html; charset=utf-8", js: "text/javascript", css: "text/css", json: "application/json", svg: "image/svg+xml" };
  site = createServer((req, res) => {
    const { pathname } = new URL(req.url ?? "/", "http://site.test");
    if (pathname === "/csp-report") {
      let report = "";
      req.on("data", (chunk) => (report += chunk)).on("end", () => {
        violations.push(report);
        res.writeHead(204).end();
      });
      return;
    }
    requests.push(pathname);
    if (pathname === "/axe.js") return void res.writeHead(200, { "content-type": "text/javascript" }).end(readFileSync(new URL("../node_modules/axe-core/axe.min.js", import.meta.url)));
    const send = (status: number, file: string) => {
      const body = readFileSync(join(outDir(theme), file));
      res.writeHead(status, { "content-type": types[file.split(".").at(-1) ?? ""] ?? "application/octet-stream", "content-security-policy": policy, "cache-control": "no-store" }).end(body);
    };
    if (holdNextFragment && pathname.startsWith("/pagefind/fragment/")) {
      holdNextFragment = false;
      return void setTimeout(() => send(200, pathname), 500);
    }
    try {
      if (blocked && pathname.startsWith(blocked)) throw new Error("blocked");
      send(200, pathname.endsWith("/") ? `${pathname}index.html` : pathname);
    } catch {
      send(404, "404.html");
    }
  });
  origin = await listen(site);
}, 240_000);

afterAll(async () => {
  Bun.WebView.closeAll();
  await close(site);
  rmSync(work, { recursive: true, force: true });
});

const unpack = (dir: string) => readdirSync(dir).map((name) => ({ name, text: gunzipSync(readFileSync(join(dir, name))).toString("utf8") }));

test("the index holds each language's public entry pages and nothing else", () => {
  for (const key of Object.keys(themes)) {
    const bundle = join(outDir(key), "pagefind");
    const pageText = new Map<string, string>();
    const pages = unpack(join(bundle, "fragment")).map(({ name, text }) => {
      const page: { url: string; content: string; meta: Record<string, string> } = JSON.parse(text.slice("pagefind_dcd".length));
      pageText.set(page.url, page.content);
      return `${name.split("_")[0]} ${page.url} ${page.meta["title"]} ${page.meta["published"]}`;
    });
    const at = "2026-03-05T22:30:00Z";
    expect(pages.sort(), key).toEqual([
      `ar /ar/blog/kitab/ الكتاب الجديد ${at}`,
      `en / Harbour front ${at}`,
      `en /blog/lantern/ The old <lantern> ${at}`,
      `en /blog/main-event/ The <main> event ${at}`,
      `he /he/ דף הבית ${at}`,
      `he /he/blog/gan/ הגן הקסום ${at}`,
    ]);
    const everything = [...unpack(join(bundle, "fragment")), ...unpack(join(bundle, "index"))].map(({ text }) => text).join("\n");
    // Every word that must not be found starts with "zy", which no indexed page has.
    expect(everything.match(/zy\w+/gi), key).toBeNull();
    expect(everything, key).toContain("gulls");
    // Results show the title and date themselves, so an excerpt starts with the entry's own text.
    expect(pageText.get("/blog/lantern/"), key).toMatch(/^Keepers lit/);
    expect(readdirSync(bundle).filter((name) => /\.(js|css)$/.test(name)), key).toEqual(["pagefind.js"]);
  }
});


test("the static entry pages render comments outside the search index", () => {
  for (const key of Object.keys(themes)) {
    const html = readFileSync(join(outDir(key), "blog/lantern/index.html"), "utf8");
    expect(html, key).toContain("Zycomment lantern");
    expect(html, key).toContain("Zyanswer");
    expect(html, key).toContain('alert(&quot;zyx&quot;)');
    expect(html, key).not.toContain('<script>alert("zyx")</script>');
    expect(html, key).toMatch(/<section[^>]*class="entry-comments"[^>]*data-pagefind-ignore/);
    // The borrowed German page shows the English entry's comments too.
    expect(readFileSync(join(outDir(key), "de/blog/lantern/index.html"), "utf8"), key).toContain("Zycomment lantern");
  }
});

test("comment HTML stays text under the strict policy, which reports nothing", async () => {
  theme = "starter";
  blocked = "";
  violations.length = 0;
  await using view = new Bun.WebView({ width: 1280, height: 900, backend: process.platform === "darwin" ? "webkit" : { type: "chrome", url: false } });
  await visit(view, "/blog/lantern/");
  const comment = await view.evaluate<string>(`document.querySelector(".entry-comment p")?.textContent ?? ""`);
  expect(comment).toContain('<script>alert("zyx")</script><img src="https://evil.example/x">');
  expect(await view.evaluate<boolean>(`document.querySelector(".entry-comment script") === null`)).toBe(true);
  await Bun.sleep(100);
  expect(violations).toEqual([]);
}, 120_000);

test("a build whose index cannot be written fails", () => {
  expect(failedBuild.code).not.toBe(0);
  expect(failedBuild.log).toContain("runner/bin.cjs");
});

test("the search page is no result in a search engine", () => {
  for (const key of Object.keys(themes)) {
    for (const path of ["/search/", "/he/search/"]) {
      const html = readFileSync(join(outDir(key), path, "index.html"), "utf8");
      expect(html, key).toContain('<meta name="robots" content="noindex">');
      expect(html, key).toContain(`<link rel="canonical" href="https://search.test${path}">`);
    }
  }
});

test("without scripts the search page explains itself instead of showing a form", () => {
  for (const key of Object.keys(themes)) {
    const read = (path: string) => readFileSync(join(outDir(key), path), "utf8");
    const html = read("search/index.html");
    expect(/<noscript>([\s\S]*?)<\/noscript>/.exec(html)?.[1], key).toContain("needs JavaScript");
    const styles = [...html.matchAll(/href="(\/_astro\/[^"]+\.css)"/g)].map(([, path]) => read(path ?? "")).join("\n");
    expect(styles, key).toMatch(/@media \(scripting: ?none\) ?\{\[data-static-search\] :is\(form\[role="?search"?\], ?\[data-search-state\]\) ?\{display: ?none/);
  }
});

test("an export with nothing to search says so to the search page", async () => {
  const empty = mkdtempSync(join(work, "empty-"));
  expect(await writeSearchIndex(empty, ["search/"])).toBe(0);
  expect(JSON.parse(readFileSync(join(empty, "pagefind/pagefind-entry.json"), "utf8"))).toEqual({ languages: {} });
});

async function until(view: Bun.WebView, script: string, want: string): Promise<boolean> {
  for (let attempt = 0; attempt < 200; attempt++) {
    if ((await view.evaluate<unknown>(script)) === want) return true;
    await Bun.sleep(25);
  }
  return false;
}

async function visit(view: Bun.WebView, path: string): Promise<void> {
  await view.navigate(`${origin}${path}`);
  await view.evaluate(`new Promise((done) => document.readyState === "complete" ? done(true) : addEventListener("load", () => done(true), { once: true }))`);
}

const shownStates = `[...document.querySelectorAll("[data-search-state]")].filter((item) => item.checkVisibility()).map((item) => item.dataset.searchState).join()`;
type Result = { href: string; text: string };
const results = (view: Bun.WebView) =>
  view.evaluate<Result[]>(`[...document.querySelectorAll("[data-search-list] li")].map((item) => ({ href: item.querySelector("a").getAttribute("href"), text: item.textContent.replace(/\\s+/g, " ").trim() }))`);

async function axeProblems(view: Bun.WebView): Promise<string[]> {
  await view.evaluate(`new Promise((done, fail) => { const script = document.createElement("script"); script.src = "/axe.js"; script.onload = () => done(true); script.onerror = () => fail(new Error("axe did not load")); document.head.append(script); })`);
  return view.evaluate<string[]>(`axe.run(document, { resultTypes: ["violations"], runOnly: ["wcag2a", "wcag2aa", "wcag21a", "wcag21aa", "wcag22aa", "best-practice"] }).then(({ violations }) => violations.flatMap(({ id, nodes }) => nodes.map((node) => id + ": " + node.html.slice(0, 120))))`);
}

for (const key of Object.keys(themes)) {
  test(`${key}: a visitor searches in the page's language with the exported files alone`, async () => {
    theme = key;
    blocked = "";
    violations.length = 0;
    await using view = new Bun.WebView({ width: 1280, height: 900, backend: process.platform === "darwin" ? "webkit" : { type: "chrome", url: false } });
    await visit(view, "/");
    expect(await view.evaluate<boolean>(`[...document.querySelectorAll('header a[href="/search/"]')].some((link) => link.checkVisibility())`)).toBe(true);
    await visit(view, "/search/");
    expect(await until(view, shownStates, "prompt")).toBe(true);
    expect(await axeProblems(view)).toEqual([]);

    // The keyboard alone, and the document stays: the mark is still on it afterwards.
    requests.length = 0;
    await view.evaluate(`(window.mark = "same document", document.querySelector('input[name="q"]').focus())`);
    await view.type("lantern");
    await view.press("Enter");
    expect(await until(view, shownStates, "found")).toBe(true);
    const found = await results(view);
    expect(found.map(({ href }) => href)).toEqual(["/blog/lantern/"]);
    expect(found[0]?.text).toContain("The old <lantern>");
    expect(found[0]?.text).toContain("lit the lanterns & watched 1 < 2 ships");
    expect(found[0]?.text).toMatch(/Mar(ch)? 5, 2026/);
    expect(await view.evaluate<string>(`window.mark + " " + location.search`)).toBe("same document ?q=lantern");
    expect(requests.filter((path) => !path.startsWith("/pagefind/"))).toEqual([]);
    expect(await axeProblems(view)).toEqual([]);

    // A word from the site name, a menu, another language, a noindex page, or an entry of a type outside search.
    for (const word of ["Zysitename", "Zymenu", "המגדלור", "Zynoindex", "Zymemo"]) {
      await visit(view, `/search/?${new URLSearchParams({ q: word })}`);
      expect(await until(view, shownStates, "none"), word).toBe(true);
      expect(await results(view), word).toEqual([]);
    }

    // "Harbour" is in a title only. The Arabic entry has "المكتبة", which Pagefind stores without its article.
    for (const [path, word, href] of [["/search/", "harbour", "/"], ["/he/search/", "הילדים", "/he/blog/gan/"], ["/ar/search/", "المكتبة", "/ar/blog/kitab/"], ["/ar/search/", "مكتبة", "/ar/blog/kitab/"]] as const) {
      await visit(view, `${path}?${new URLSearchParams({ q: word })}`);
      expect(await until(view, shownStates, "found"), path).toBe(true);
      expect((await results(view)).map((result) => result.href), path).toEqual([href]);
      // In a right-to-left line "1 result." would read ".result 1".
      expect(await view.evaluate<string>(`getComputedStyle(document.querySelector("[data-search-summary]")).direction`), path).toBe("ltr");
    }

    expect(violations).toEqual([]);
  }, 120_000);

  test(`${key}: a language without a page in the index finds nothing`, async () => {
    theme = key;
    blocked = "";
    await using view = new Bun.WebView({ width: 1280, height: 900, backend: process.platform === "darwin" ? "webkit" : { type: "chrome", url: false } });
    // Pagefind alone would answer from English.
    for (const path of ["/fr/search/", "/de/search/"]) {
      requests.length = 0;
      await visit(view, `${path}?q=lantern`);
      const none = await until(view, shownStates, "none");
      expect(await results(view), path).toEqual([]);
      expect(none, path).toBe(true);
      expect(requests.filter((request) => request.startsWith("/pagefind/")), path).toEqual(["/pagefind/pagefind-entry.json"]);
    }
  }, 120_000);

  test(`${key}: a failed download is reported as one, and a retry succeeds`, async () => {
    theme = key;
    await using view = new Bun.WebView({ width: 390, height: 844, backend: process.platform === "darwin" ? "webkit" : { type: "chrome", url: false } });
    for (const part of ["/pagefind/pagefind.js", "/pagefind/pagefind-entry.json", "/pagefind/wasm.", "/pagefind/index/", "/pagefind/fragment/"]) {
      blocked = part;
      await visit(view, "/search/?q=lantern");
      expect(await until(view, shownStates, "failed"), part).toBe(true);
      expect(await results(view), part).toEqual([]);
      if (part === "/pagefind/index/") expect(await axeProblems(view)).toEqual([]);
      blocked = "";
      await view.click("[data-search-retry]");
      expect(await until(view, shownStates, "found"), part).toBe(true);
      expect((await results(view)).map(({ href }) => href), part).toEqual(["/blog/lantern/"]);
      expect(await view.evaluate<string>("document.activeElement.name"), part).toBe("q");
    }
  }, 120_000);
}

test("the newest search wins, and Back returns to the one before", async () => {
  theme = "starter";
  blocked = "";
  await using view = new Bun.WebView({ width: 1280, height: 900, backend: process.platform === "darwin" ? "webkit" : { type: "chrome", url: false } });
  await visit(view, "/search/");
  // The first of two searches gets its answer last, and must not write over the second.
  holdNextFragment = true;
  const submit = async (word: string) => {
    await view.evaluate(`document.querySelector('input[name="q"]').select()`);
    await view.type(word);
    await view.press("Enter");
  };
  await submit("lantern");
  for (let attempt = 0; holdNextFragment && attempt < 200; attempt++) await Bun.sleep(25);
  await submit("gulls");
  const first = `document.querySelector("[data-search-list] a")?.getAttribute("href")`;
  expect(await until(view, first, "/")).toBe(true);
  await Bun.sleep(700);
  expect(await view.evaluate<string>(`${first} + " " + location.search`)).toBe("/ ?q=gulls");
  await view.evaluate("history.back()");
  expect(await until(view, first, "/blog/lantern/")).toBe(true);
  expect(await view.evaluate<string>(`document.querySelector('input[name="q"]').value`)).toBe("lantern");
});

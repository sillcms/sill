import { spawn } from "node:child_process";
import { existsSync, mkdtempSync, readFileSync, rmSync } from "node:fs";
import { createServer, type Server } from "node:http";
import { join } from "node:path";
import { afterAll, beforeAll, expect, test } from "bun:test";
import { builtinContentModel } from "../src/lib/cms";
import { startRenderer } from "./renderer-server";

// The site as built and as served, with a theme and options chosen in the admin.

const webRoot = new URL("..", import.meta.url).pathname;
const apiPrefix = "/api/public/v1";
const logo = { url: "/media/2026/12/logo.png", width: 300, height: 100, version: "01234567" };
// Not the theme's own accent, so a stylesheet that ignores the choice shows.
const business = { key: "business", options: { accent: "#6b21a8", logo, opening_hours: "Mon to Fri\n9 to 17" } };
const post = {
  id: "00000000-0000-4000-8000-000000000201",
  type: "post",
  slug: "hello",
  lang: "en",
  translation_group: "00000000-0000-4000-8000-000000000211",
  title: "Fixture post",
  body: [
    {
      _type: "block",
      _key: "a",
      style: "normal",
      markDefs: [
        { _key: "own", _type: "link", href: "https://choice.test/blog?a=1&b=2#top" },
        { _key: "other", _type: "link", href: "https://example.com/blog" },
        { _key: "up", _type: "link", href: "../../about/" },
      ],
      children: [{ _type: "span", text: "Fixture body" }, { _type: "span", text: "own", marks: ["own"] }, { _type: "span", text: "other", marks: ["other"] }, { _type: "span", text: "up", marks: ["up"] }],
    },
  ],
  seo: {},
  published_at: "2026-01-02T00:00:00Z",
  updated_at: "2026-01-02T00:00:00Z",
  translations: [],
  terms: [],
};
const menu = {
  location: "main",
  lang: "en",
  name: "Main",
  items: [
    { label: "About", href: "/about", new_tab: false },
    { label: "Team", href: "https://choice.test/about#team", new_tab: false },
    { label: "Elsewhere", href: "https://example.com/about", new_tab: false },
  ],
};
const pixel = Buffer.from("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==", "base64");

let theme: unknown = business;
let settingsReads = 0;
let api: Server;
let apiURL = "";
let work = "";
let site: Awaited<ReturnType<typeof startRenderer>>;

function answer(path: string): unknown {
  if (path === "/content-model") return { data: builtinContentModel };
  if (path === "/languages") return { data: [{ code: "en", url_prefix: "", is_default: true, direction: "ltr" }] };
  if (path === "/settings") {
    settingsReads++;
    return { data: { languages: { en: { site_name: "Fixture site" } }, analytics: { provider: "plausible", site_id: "fixture.test" }, ...(theme ? { theme } : {}) } };
  }
  if (path === "/redirects") return { data: [] };
  if (path === "/entries") return { data: [post], next_cursor: null, counts: { en: 1 } };
  if (path === "/entries/post/en/hello") return { data: post };
  if (path === "/menus/main/en") return { data: menu };
  if (path === "/terms") return { data: [], next_cursor: null };
  return undefined;
}

async function build(output: "server" | "static"): Promise<void> {
  const child = spawn("bun", ["run", "build"], {
    cwd: webRoot,
    env: { ...process.env, OUTPUT: output, ASTRO_OUT_DIR: join(work, output), ASTRO_CACHE_DIR: join(work, `${output}-cache`), ASTRO_TELEMETRY_DISABLED: "1", CMS_API_URL: apiURL, CMS_MEDIA_URL: apiURL, SITE_URL: "https://choice.test/", SITE_THEME: "starter" },
    stdio: ["ignore", "pipe", "pipe"],
  });
  let log = "";
  child.stdout.on("data", (chunk) => (log += chunk));
  child.stderr.on("data", (chunk) => (log += chunk));
  if ((await new Promise<number | null>((resolve) => child.on("close", resolve))) !== 0) throw new Error(`${output} build failed\n${log}`);
}

beforeAll(async () => {
  work = mkdtempSync(join(webRoot, ".theme-choice-"));
  api = createServer((req, res) => {
    const path = new URL(req.url ?? "/", "http://cms.test").pathname;
    if (path === logo.url) {
      res.writeHead(200, { "content-type": "image/png" }).end(pixel);
      return;
    }
    if (path === `${apiPrefix}/preview`) {
      let body = "";
      req.on("data", (chunk) => (body += chunk));
      req.on("end", () => {
        const { token }: { token?: string } = JSON.parse(body);
        const found = token === "lp_theme" ? { theme: { key: "starter", options: { accent: "#9b1c1c" } } } : token === "pv_entry" ? { data: post } : undefined;
        const status = found ? 200 : token === "lp_signedout" ? 401 : 404;
        res.writeHead(status, { "content-type": "application/json" }).end(JSON.stringify(found ?? { error: "no" }));
      });
      return;
    }
    const found = answer(path.replace(apiPrefix, ""));
    res.writeHead(found ? 200 : 404, { "content-type": "application/json" }).end(JSON.stringify(found ?? { error: "not found" }));
  });
  await new Promise<void>((resolve) => api.listen(0, "127.0.0.1", resolve));
  const address = api.address();
  if (!address || typeof address === "string") throw new Error("mock CMS did not bind");
  apiURL = `http://127.0.0.1:${address.port}`;
  await build("static");
  await build("server");
  site = await startRenderer(join(work, "server", "server", "entry.mjs"), {
    cwd: webRoot,
    env: { ...process.env, CMS_API_URL: apiURL, CMS_MEDIA_URL: apiURL, SITE_URL: "https://choice.test/", SITE_THEME: "starter" },
  });
}, 240_000);

afterAll(async () => {
  site?.child.kill();
  await new Promise<void>((resolve) => api.close(() => resolve()));
  rmSync(work, { recursive: true, force: true });
});

const get = (path: string) => fetch(`http://127.0.0.1:${site.port}${path}`, { redirect: "manual" });
const themeOf = (html: string) => /<html[^>]* data-theme="([^"]+)"/.exec(html)?.[1];
const stylesheet = (html: string) => /<link rel="stylesheet" href="(\/theme\/[^"]+)"/.exec(html)?.[1];

function expectBusiness(html: string): void {
  expect(themeOf(html)).toBe("business");
  expect(stylesheet(html)).toBe("/theme/business.6b21a8.css");
  const header = /<a class="business-brand"[^>]*>(.*?)<\/a>/s.exec(html)?.[1] ?? "";
  expect(header).toMatch(/<img[^>]* alt="Fixture site"/);
  expect(header).toContain("logo");
  expect(header).toContain('loading="eager"');
  expect(header).not.toContain("business-brand-mark");
  expect(/<section class="business-footer-hours">.*?<\/section>/s.exec(html)?.[0]).toContain("Mon to Fri\n9 to 17");
  expect(html).not.toMatch(/<style|\sstyle=/);
}

test("a served page has the chosen theme and options, with one settings read", async () => {
  theme = business;
  settingsReads = 0;
  expectBusiness(await (await get("/blog/hello/")).text());
  expect(settingsReads).toBe(1);

  settingsReads = 0;
  const css = await get("/theme/business.6b21a8.css");
  expect(css.headers.get("content-type")).toBe("text/css; charset=utf-8");
  expect(await css.text()).toMatch(/--color-accent-light: #6b21a8;/);
  expect(settingsReads).toBe(0);
  expect((await get("/theme/business.red.css")).status).toBe(404);
  expect((await get("/theme/gone.6b21a8.css")).status).toBe(404);
});

test("SITE_THEME decides while no theme is chosen", async () => {
  theme = undefined;
  const html = await (await get("/blog/hello/")).text();
  expect(themeOf(html)).toBe("starter");
  expect(stylesheet(html)).toBe("/theme/starter.css");
  expect(html).toContain("Fixture site");
});

test("a theme preview draws the site's own pages in the other theme and changes nothing", async () => {
  theme = business;
  const base = "/preview/lp_theme/site/";
  for (const path of ["blog/hello/", "blog/", "search/", "no-such-page/"]) {
    const res = await get(`${base}${path}`);
    const html = await res.text();
    expect(res.status, path).toBe(path === "no-such-page/" ? 404 : 200);
    expect(themeOf(html), path).toBe("starter");
    expect(stylesheet(html), path).toBe("/theme/starter.9b1c1c.css");
    expect(res.headers.get("cache-control"), path).toBe("private, no-store");
    expect(res.headers.get("x-robots-tag"), path).toBe("noindex, nofollow");
    expect(res.headers.get("referrer-policy"), path).toBe("no-referrer");
    // Previews leave analytics out.
    expect(html, path).not.toContain('data-domain="fixture.test"');
    // Only files keep the address visitors get.
    expect(html, path).not.toMatch(/<a [^>]*href="(?:https:\/\/choice\.test|\/(?!preview\/lp_theme\/site\/))[^".]*"/);
    for (const link of [`${base}about/`, `${base}about/#team`, "https://example.com/about"]) expect(html, path).toContain(`href="${link}"`);
  }
  const page = await (await get(`${base}blog/hello/`)).text();
  expect(page).toContain("Fixture body");
  expect(page).toContain(`<a href="${base}blog/?a=1&amp;b=2#top">own</a>`);
  expect(page).toContain('<a href="https://example.com/blog">other</a>');
  expect(page).toContain(`<a href="${base}about/">up</a>`);
  expect((await get(`${base}blog/page/1/`)).headers.get("location")).toBe(`${base}blog/`);
  const live = await (await get("/blog/hello/")).text();
  expectBusiness(live);
  expect(live).toContain('data-domain="fixture.test"');
});

test("a theme preview opens only with the link of a theme preview", async () => {
  for (const [path, status] of [
    ["/preview/pv_entry/site/", 404],
    ["/preview/lp_other/site/", 404],
    ["/preview/lp_signedout/site/", 401],
    ["/preview/lp_theme/site/preview/pv_entry/", 404],
    ["/preview/lp_theme/site/%2570review/pv_entry/%25zz/%252e%252e/", 404],
    // The editor's live preview asks to sign in for every token it does not know.
    ["/preview/lp_theme/", 401],
  ] as const) {
    const res = await get(path);
    expect(res.status, path).toBe(status);
    expect(res.headers.get("cache-control"), path).toContain("no-store");
    expect(await res.text(), path).not.toContain("Fixture body");
  }
});

test("no page below a preview's address has analytics", async () => {
  for (const path of ["pv_entry/", "pv_entry/other/", "pv_entry/section/missing/", "lp_theme/section/missing/", "lp_theme/sample/_draft/missing/", "lp_theme/sample/sectionHero/missing/"]) {
    expect(await (await get(`/preview/${path}`)).text(), path).not.toContain('data-domain="fixture.test"');
  }
  // A page of the site may have the address /preview/.
  for (const path of ["/missing/", "/preview/"]) expect(await (await get(path)).text(), path).toContain('data-domain="fixture.test"');
});

test("a static export has the chosen theme, its stylesheet and no preview", () => {
  const out = join(work, "static");
  const file = (path: string) => readFileSync(join(out, path), "utf8");
  expectBusiness(file("blog/hello/index.html"));
  expectBusiness(file("404.html"));
  expect(file("theme/business.6b21a8.css")).toMatch(/--color-accent-light: #6b21a8;/);
  expect(existsSync(join(out, "theme/starter.css"))).toBe(true);
  expect(existsSync(join(out, "preview"))).toBe(false);
});

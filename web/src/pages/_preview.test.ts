import { afterAll, beforeAll, expect, spyOn, test } from "bun:test";
import { getViteConfig } from "astro/config";
import { experimental_AstroContainer } from "astro/container";
import type { AstroComponentFactory } from "astro/runtime/server/index.js";
import { createServer, type ViteDevServer } from "vite";
import { astroDevServerReady } from "../../test/astro-dev-server";
import { builtinContentModel, type Entry, type SiteSettings } from "../lib/cms";
import type { SectionStyle } from "../lib/sections";
import type { Theme } from "../themes";

// The real page renders through Astro's container, loaded by a Vite dev server
// because bun cannot compile .astro files itself (as in middleware.test.ts).
let vite: ViteDevServer | undefined;
let page: AstroComponentFactory;
let section: AstroComponentFactory;
let sample: AstroComponentFactory;
let themes: Record<string, Theme>;
let withRequestSettings: <T>(fn: () => T) => T;
let container: experimental_AstroContainer;
beforeAll(async () => {
  const config = await getViteConfig({ appType: "custom", logLevel: "silent", server: { middlewareMode: true, hmr: false } })({ command: "serve", mode: "test" });
  vite = await createServer(config);
  await astroDevServerReady(vite);
  const loaded = vite;
  const component = async (path: string) => {
    const route = await loaded.ssrLoadModule(path);
    if (!isComponent(route.default)) throw new Error(`${path} has no default component`);
    return route.default;
  };
  page = await component("/src/pages/_preview.astro");
  section = await component("/src/pages/_preview-section.astro");
  sample = await component("/src/pages/_preview-sample.astro");
  // The instances the pages import.
  themes = (await vite.ssrLoadModule("/src/themes/index.ts")).themes;
  withRequestSettings = (await vite.ssrLoadModule("/src/lib/cms.ts")).withRequestSettings;
  container = await experimental_AstroContainer.create({ astroConfig: { site: "https://example.test" } });
});
afterAll(() => vite?.close());

function isComponent(value: unknown): value is AstroComponentFactory {
  return typeof value === "function";
}

const pinned = (n: number, type: "page" | "post"): Entry => ({
  id: `e${n}`, type, slug: `pinned-${n}`, lang: "en", translation_group: `g${n}`, title: `Pinned title ${n}`, seo: {},
  body: [{ _type: "block", _key: "text", style: "normal", markDefs: [], children: [{ _type: "span", text: `Pinned body ${n}` }] }],
  updated_at: "2026-12-01T00:00:00Z", published_at: "2026-12-01T00:00:00Z",
});

function mockAPI(preview: { data: Entry; entries?: Entry[] } | undefined, settings: SiteSettings) {
  return spyOn(globalThis, "fetch").mockImplementation(
    Object.assign(
      async (input: string | URL | Request) => {
        const path = new URL(input instanceof Request ? input.url : input).pathname;
        if (path.endsWith("/languages")) return Response.json({ data: [{ code: "en", url_prefix: "", is_default: true, direction: "ltr" }] });
        if (path.endsWith("/content-model")) return Response.json({ data: builtinContentModel });
        if (path.endsWith("/preview")) return preview ? Response.json(preview) : Response.json({ error: "no" }, { status: 404 });
        return Response.json({ data: settings });
      },
      { preconnect: globalThis.fetch.preconnect },
    ),
  );
}

test("a release link shows a visitor without a session every entry, and no cache may keep it", async () => {
  const entries = [pinned(1, "page"), pinned(2, "post"), pinned(3, "page")];
  const fetch = mockAPI({ data: pinned(1, "page"), entries }, { languages: {} });
  try {
    const request = new Request("https://example.test/preview/pv_release/");
    const response = await container.renderToResponse(page, { params: { token: "pv_release" }, request, partial: false });
    const html = await response.text();
    expect(response.status).toBe(200);
    for (const n of [1, 2, 3]) {
      expect(html).toContain(`Pinned title ${n}</h1>`);
      expect(html).toContain(`Pinned body ${n}`);
    }
    expect(response.headers.get("cache-control")).toBe("private, no-store");
  } finally {
    fetch.mockRestore();
  }
});

test("previews leave analytics out", async () => {
  const analytics = { provider: "plausible", site_id: "stats.test" };
  const hero = { _type: "sectionHero", _key: "hero", heading: "Hello" };
  const entry = { ...pinned(1, "page"), body: [hero] };
  const cases: [string, AstroComponentFactory, Record<string, string>, Parameters<typeof mockAPI>[0]][] = [
    ["entry", page, { token: "pv_entry" }, { data: entry }],
    ["release", page, { token: "pv_release" }, { data: entry, entries: [entry, pinned(2, "post")] }],
    ["unsaved entry", page, { token: "lp_entry" }, { data: entry }],
    ["unknown link", page, { token: "pv_gone" }, undefined],
    ["section sample", sample, { token: "lp_entry", type: "_draft", style: "hero" }, { data: entry }],
  ];
  for (const [name, route, params, preview] of cases) {
    const fetch = mockAPI(preview, { languages: {}, analytics });
    try {
      const html = await container.renderToString(route, { params, request: new Request("https://example.test/"), partial: false });
      expect(html, name).toContain("</title>");
      expect(html, name).not.toContain(analytics.site_id);
    } finally {
      fetch.mockRestore();
    }
  }
});

test("one section of a live preview has the styles of the theme chosen in the admin", async () => {
  const wide: SectionStyle = { key: "wide", label: "Wide", description: "" };
  const { business } = themes;
  if (!business) throw new Error("no business theme");
  themes.business = { ...business, sectionStyles: { sectionHero: [wide] } };
  const entry = { ...pinned(1, "page"), body: [{ _type: "sectionHero", _key: "hero", heading: "Hello", settings: { style: "wide" } }] };
  const fetch = mockAPI({ data: entry }, { languages: {}, theme: { key: "business", options: {} } });
  try {
    const params = { token: "lp_entry", key: "hero" };
    const html = await withRequestSettings(() => container.renderToString(section, { params, request: new Request("https://example.test/") }));
    expect(html).toContain("Hello");
    expect(html).toContain("cms-section-style-wide");
  } finally {
    fetch.mockRestore();
    themes.business = business;
  }
});

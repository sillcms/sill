import { afterAll, beforeAll, expect, spyOn, test } from "bun:test";
import { getViteConfig } from "astro/config";
import { experimental_AstroContainer } from "astro/container";
import type { AstroComponentFactory } from "astro/runtime/server/index.js";
import { createServer, type ViteDevServer } from "vite";
import { astroDevServerReady } from "../../test/astro-dev-server";
import { builtinContentModel, type Entry } from "../lib/cms";

// The real page renders through Astro's container, loaded by a Vite dev server
// because bun cannot compile .astro files itself (as in middleware.test.ts).
let vite: ViteDevServer | undefined;
let page: AstroComponentFactory;
let container: experimental_AstroContainer;
beforeAll(async () => {
  const config = await getViteConfig({ appType: "custom", logLevel: "silent", server: { middlewareMode: true, hmr: false } })({ command: "serve", mode: "test" });
  vite = await createServer(config);
  await astroDevServerReady(vite);
  const route = await vite.ssrLoadModule("/src/pages/_preview.astro");
  if (!isComponent(route.default)) throw new Error("the preview page has no default component");
  page = route.default;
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

test("a release link shows a visitor without a session every entry, and no cache may keep it", async () => {
  const entries = [pinned(1, "page"), pinned(2, "post"), pinned(3, "page")];
  const fetch = spyOn(globalThis, "fetch").mockImplementation(
    Object.assign(
      async (input: string | URL | Request) => {
        const path = new URL(input instanceof Request ? input.url : input).pathname;
        if (path.endsWith("/languages")) return Response.json({ data: [{ code: "en", url_prefix: "", is_default: true, direction: "ltr" }] });
        if (path.endsWith("/content-model")) return Response.json({ data: builtinContentModel });
        if (path.endsWith("/preview")) return Response.json({ data: entries[0], entries });
        return Response.json({ data: { languages: {} } });
      },
      { preconnect: globalThis.fetch.preconnect },
    ),
  );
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

import { afterAll, beforeAll, expect, test } from "bun:test";
import { getViteConfig } from "astro/config";
import { experimental_AstroContainer } from "astro/container";
import type { AstroComponentFactory } from "astro/runtime/server/index.js";
import { createServer, type ViteDevServer } from "vite";
import { astroDevServerReady } from "../../test/astro-dev-server";

let vite: ViteDevServer | undefined;
let component: AstroComponentFactory;
let container: experimental_AstroContainer;

beforeAll(async () => {
  const config = await getViteConfig({ appType: "custom", logLevel: "silent", server: { middlewareMode: true, hmr: false } })({ command: "serve", mode: "test" });
  vite = await createServer(config);
  await astroDevServerReady(vite);
  const loaded = await vite.ssrLoadModule("/src/components/MenuList.astro");
  if (typeof loaded.default !== "function") throw new Error("MenuList.astro has no default component");
  component = loaded.default;
  container = await experimental_AstroContainer.create({ astroConfig: { site: "https://example.test" } });
});
afterAll(() => vite?.close());

test("a static export writes a menu media link root-relative", async () => {
  const before = process.env.STATIC_MEDIA_COPIED;
  process.env.STATIC_MEDIA_COPIED = "1";
  try {
    const html = await container.renderToString(component, {
      props: { links: [{ label: "Download", href: "http://localhost:4321/media/2026/12/file.pdf?download=1", newTab: false, children: [] }] },
    });
    expect(html).toContain('href="/media/2026/12/file.pdf?download=1"');
    expect(html).not.toContain("localhost:4321");
  } finally {
    if (before === undefined) delete process.env.STATIC_MEDIA_COPIED;
    else process.env.STATIC_MEDIA_COPIED = before;
  }
});

import { afterAll, beforeAll, expect, test } from "bun:test";
import { getViteConfig } from "astro/config";
import { experimental_AstroContainer } from "astro/container";
import type { AstroComponentFactory } from "astro/runtime/server/index.js";
import { createServer, type ViteDevServer } from "vite";
import type { PTBlock } from "../lib/cms";

// Section.astro renders through Astro's container, loaded by a Vite dev server
// because bun cannot compile .astro files itself (as in middleware.test.ts).
let vite: ViteDevServer | undefined;
let section: AstroComponentFactory;
let container: experimental_AstroContainer;
beforeAll(async () => {
  const config = await getViteConfig({ appType: "custom", logLevel: "silent", server: { middlewareMode: true, hmr: false } })({ command: "serve", mode: "test" });
  vite = await createServer(config);
  const ready: unknown = Reflect.get(vite, Symbol.for("astro.devServerAppReady"));
  if (ready instanceof Promise) await ready;
  const loaded = await vite.ssrLoadModule("/src/components/Section.astro");
  if (!isComponent(loaded.default)) throw new Error("Section.astro has no default component");
  section = loaded.default;
  container = await experimental_AstroContainer.create({ astroConfig: { site: "https://example.test" } });
});
afterAll(() => vite?.close());

function isComponent(value: unknown): value is AstroComponentFactory {
  return typeof value === "function";
}

const render = (block: PTBlock) => container.renderToString(section, { props: { block, position: "1" } });

test("the default rendering shows a section's label above its heading", async () => {
  const html = await render({ _type: "sectionCta", label: " How it works ", heading: "Start today", button: { text: "Go", href: "/go/" } });
  expect(html).toContain('<p class="cms-section-label">How it works</p>');
  expect(html.indexOf("cms-section-label")).toBeLessThan(html.indexOf("<h2"));
  const hero = await render({ _type: "sectionHero", label: "Why Sill", heading: "A CMS" });
  expect(hero.indexOf("cms-section-label")).toBeLessThan(hero.indexOf("<h2"));
  expect(await render({ _type: "sectionCta", heading: "Start", button: { text: "Go", href: "/go/" } })).not.toContain("cms-section-label");
});

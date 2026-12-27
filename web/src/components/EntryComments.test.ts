import { afterAll, beforeAll, expect, test } from "bun:test";
import { getViteConfig } from "astro/config";
import { experimental_AstroContainer } from "astro/container";
import type { AstroComponentFactory } from "astro/runtime/server/index.js";
import { createServer, type ViteDevServer } from "vite";
import type { PublicComment } from "../lib/cms";
import { astroDevServerReady } from "../../test/astro-dev-server";

let vite: ViteDevServer | undefined;
let component: AstroComponentFactory;
let container: experimental_AstroContainer;

beforeAll(async () => {
  const config = await getViteConfig({ appType: "custom", logLevel: "silent", server: { middlewareMode: true, hmr: false } })({ command: "serve", mode: "test" });
  vite = await createServer(config);
  await astroDevServerReady(vite);
  const loaded = await vite.ssrLoadModule("/src/components/EntryComments.astro");
  if (typeof loaded.default !== "function") throw new Error("EntryComments.astro has no default component");
  component = loaded.default;
  container = await experimental_AstroContainer.create({ astroConfig: { site: "https://example.test" } });
});
afterAll(() => vite?.close());

const comment = (id: string, name: string, body: string, created_at: string, parent_id?: string): PublicComment => ({ id, name, body, created_at, ...(parent_id ? { parent_id } : {}) });
const one = comment("00000000-0000-4000-8000-000000000001", "Ada <b>Lovelace</b>", "first line\nsecond <i>line</i>", "2026-01-01T10:00:00Z");
const two = comment("00000000-0000-4000-8000-000000000002", "Grace", "later thought", "2026-01-02T10:00:00Z");
const reply = comment("00000000-0000-4000-8000-000000000003", " reply name ", "answer", "2026-01-01T11:00:00Z", one.id);

const render = (comments: PublicComment[], more = false) => container.renderToString(component, { props: { comments, more, lang: "en" } });

test("approved comments render oldest first with replies nested one level", async () => {
  const html = await render([one, reply, two]);
  expect(html).toContain("3 comments");
  expect(html).toContain('<ol class="entry-comments-list" role="list">');
  expect(html).toContain('<ol class="entry-comment-replies" role="list">');
  expect(html.indexOf("first line")).toBeLessThan(html.indexOf("answer"));
  expect(html.indexOf("answer")).toBeLessThan(html.indexOf("later thought"));
  expect(html).toContain('datetime="2026-01-01T10:00:00Z"');
});

test("names and text are escaped text with line breaks and automatic direction", async () => {
  const html = await render([one]);
  expect(html).toContain("Ada &lt;b&gt;Lovelace&lt;/b&gt;");
  expect(html).not.toContain("<b>Lovelace</b>");
  expect(html).toContain("first line\nsecond &lt;i&gt;line&lt;/i&gt;");
  expect(html).toMatch(/<strong[^>]* dir="auto"/);
  expect(html).toMatch(/<p[^>]* dir="auto"/);
});

test("a reply whose parent is absent stays hidden", async () => {
  const orphan = comment("00000000-0000-4000-8000-000000000004", "orphan", "without context", "2026-01-03T10:00:00Z", "00000000-0000-4000-8000-000000000099");
  const html = await render([orphan, two]);
  expect(html).not.toContain("without context");
  expect(html).not.toContain("orphan");
  expect(html).toContain("1 comment");
});

test("an empty list renders no comments section", async () => {
  expect(await render([])).not.toContain("entry-comments");
});

test("the date has no clock time, since a page can't know the visitor's time zone", async () => {
  expect(await render([one])).toContain(">Jan 1, 2026</time>");
});

test("the date does not depend on the time zone of the server that renders it", async () => {
  const zone = process.env.TZ;
  process.env.TZ = "America/Los_Angeles";
  try {
    expect(new Date("2026-01-01T00:30:00Z").getDate()).toBe(31);
    expect(await render([{ ...one, created_at: "2026-01-01T00:30:00Z" }])).toContain(">Jan 1, 2026</time>");
  } finally {
    if (zone === undefined) delete process.env.TZ;
    else process.env.TZ = zone;
  }
});

test("the English texts say that they are English, and a cut list does not claim to be the whole", async () => {
  const html = await render([one, two], true);
  expect(html).toContain('<h2 id="entry-comments-heading" lang="en">More than 2 comments</h2>');
  expect(html).toContain('<p class="entry-comments-more" lang="en">This page shows the first 2 comments.</p>');
});

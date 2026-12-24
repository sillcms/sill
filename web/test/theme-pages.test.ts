import { spawn } from "node:child_process";
import { mkdtempSync, rmSync } from "node:fs";
import { createServer, type Server } from "node:http";
import { join } from "node:path";
import { afterAll, beforeAll, expect, test } from "bun:test";
import { modelWithEvent, textField } from "./content-model";
import { freePort, waitForServer } from "./renderer-server";

const webRoot = new URL("..", import.meta.url).pathname;
const apiPrefix = "/api/public/v1";
const homepage = {
  id: "00000000-0000-4000-8000-000000000101",
  type: "event",
  slug: "welcome",
  lang: "en",
  translation_group: "00000000-0000-4000-8000-000000000111",
  title: "Fixture welcome",
  body: [
    {
      _type: "sectionColumns",
      _key: "cols",
      columns: [
        { blocks: [{ _type: "block", children: [{ _type: "span", text: "One" }] }] },
        { blocks: [{ _type: "image", src: "/media/boat.png", alt: "A boat", width: 640, height: 480 }] },
        { blocks: [{ _type: "block", children: [{ _type: "span", text: "Three" }] }] },
      ],
    },
  ],
  fields: { venue: "Vitus" },
  seo: {},
  published_at: "2026-01-01T00:00:00Z",
  updated_at: "2026-01-01T00:00:00Z",
  translations: [],
  terms: [],
};

const answers: Record<string, unknown> = {
  "/content-model": { data: modelWithEvent([textField("venue", "Venue")]) },
  "/languages": { data: [{ code: "en", url_prefix: "", is_default: true, direction: "ltr" }] },
  "/settings": { data: { languages: { en: { site_name: "Fixture", home: { type: "event", slug: "welcome" } } } } },
  "/redirects": { data: [] },
  "/entries/event/en/welcome": { data: homepage },
};

let api: Server;
let apiURL = "";
let out = "";

async function run(command: string[], env: Record<string, string>): Promise<void> {
  const child = spawn(command[0] ?? "", command.slice(1), { cwd: webRoot, env: { ...process.env, ...env }, stdio: ["ignore", "pipe", "pipe"] });
  let log = "";
  child.stdout.on("data", (data) => (log += data));
  child.stderr.on("data", (data) => (log += data));
  if ((await new Promise<number | null>((resolve) => child.on("close", resolve))) !== 0) throw new Error(`${command.join(" ")} failed\n${log}`);
}

beforeAll(async () => {
  out = mkdtempSync(join(webRoot, ".theme-pages-"));
  api = createServer((req, res) => {
    const answer = answers[new URL(req.url ?? "/", "http://cms.test").pathname.replace(apiPrefix, "")];
    res.writeHead(answer ? 200 : 404, { "content-type": "application/json" }).end(JSON.stringify(answer ?? { error: "not found" }));
  });
  await new Promise<void>((resolve) => api.listen(0, "127.0.0.1", resolve));
  const address = api.address();
  if (!address || typeof address === "string") throw new Error("mock CMS did not bind");
  apiURL = `http://127.0.0.1:${address.port}`;
  await run(["bun", "run", "build"], {
    OUTPUT: "server",
    ASTRO_OUT_DIR: join(out, "server"),
    ASTRO_CACHE_DIR: join(out, "cache"),
    ASTRO_TELEMETRY_DISABLED: "1",
    CMS_API_URL: apiURL,
    CMS_MEDIA_URL: apiURL,
    SITE_URL: "https://themes.test/",
  });
}, 240_000);

afterAll(async () => {
  await new Promise<void>((resolve) => api.close(() => resolve()));
  rmSync(out, { recursive: true, force: true });
});

async function page(theme: string, path: string): Promise<string> {
  const port = await freePort();
  const renderer = spawn("node", [join(out, "server", "server", "entry.mjs")], {
    cwd: webRoot,
    env: { ...process.env, SITE_THEME: theme, HOST: "127.0.0.1", PORT: String(port), CMS_API_URL: apiURL, SITE_URL: "https://themes.test/" },
    stdio: ["ignore", "pipe", "pipe"],
  });
  try {
    await waitForServer(`http://127.0.0.1:${port}/`, renderer);
    return await (await fetch(`http://127.0.0.1:${port}${path}`)).text();
  } finally {
    renderer.kill();
  }
}

test("the business homepage renders public custom fields", async () => {
  const html = await page("business", "/");
  expect(html).toContain("Venue");
  expect(html).toContain("Vitus");
}, 60_000);

test("every theme shows an image in the second of three columns", async () => {
  for (const theme of ["starter", "business", "twentytwentyfive"]) {
    const columns = (await page(theme, "/")).split('<div class="cms-column">').slice(1);
    expect(columns, theme).toHaveLength(3);
    expect(columns[1], theme).toMatch(/<img[^>]* src="[^"]*\/media\/boat\.png[^>]*>/);
    expect(columns[1], theme).toContain('alt="A boat"');
  }
}, 60_000);

test("every theme offers its search form as a WebMCP tool with a labelled input and a real button", async () => {
  for (const theme of ["starter", "business", "twentytwentyfive"]) {
    const form = (await page(theme, "/search/")).match(/<form[^>]*role="search".*?<\/form>/s)?.[0] ?? "";
    expect(form, theme).toMatch(/^<form[^>]* method="get"[^>]* toolname="search_site"[^>]* tooldescription="[^"]+"[^>]* toolautosubmit/);
    const input = form.match(/<input[^>]*>/)?.[0] ?? "";
    expect(input, theme).toMatch(/ name="q".* toolparamdescription="[^"]+"/);
    const id = input.match(/ id="([^"]+)"/)?.[1];
    expect(form, theme).toMatch(id ? new RegExp(`<label[^>]* for="${id}"[^>]*>[^<]+</label>`) : /<label[^>]*><span>[^<]+<\/span><input/);
    expect(form, theme).toMatch(/<button[^>]*type="submit"[^>]*>[^<]+<\/button>/);
  }
}, 60_000);

test("Twenty Twenty-Five's phone menu is plain HTML first and a named modal dialog when enhanced", async () => {
  const html = await page("twentytwentyfive", "/search/");
  const fallback = html.match(/<details[^>]*class="tt5-nav-overlay".*?<\/details>/s)?.[0] ?? "";
  expect(fallback).toMatch(/^<details[^>]* data-dialog-fallback="tt5-menu"/);
  expect(fallback).toContain("<summary");
  expect(fallback).toContain('<nav class="tt5-nav-panel" aria-label="Primary navigation">');

  const dialog = html.match(/<dialog[^>]*id="tt5-menu".*?<\/dialog>/s)?.[0] ?? "";
  expect(dialog).toMatch(/^<dialog[^>]* aria-label="Menu"/);
  expect(dialog).toContain('<nav class="tt5-wide tt5-nav-panel"');
  expect(dialog).toMatch(/<button[^>]* commandfor="tt5-menu" command="close"[^>]* autofocus/);
  expect(html.replace(dialog, "")).toMatch(/<button[^>]* commandfor="tt5-menu" command="show-modal"[^>]* aria-controls="tt5-menu"[^>]* aria-expanded="false"[^>]* hidden/);
}, 60_000);

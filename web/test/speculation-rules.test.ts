import { spawn } from "node:child_process";
import { mkdtempSync, readFileSync, rmSync } from "node:fs";
import { createServer, type Server } from "node:http";
import { join } from "node:path";
import { afterAll, beforeAll, expect, test } from "bun:test";
import { builtinContentModel } from "../src/lib/cms";
import { startRenderer } from "./renderer-server";

const webRoot = new URL("..", import.meta.url).pathname;
const apiPrefix = "/api/public/v1";
const home = {
  id: "00000000-0000-4000-8000-000000000001",
  type: "page",
  slug: "home",
  lang: "en",
  translation_group: "00000000-0000-4000-8000-000000000011",
  title: "Fixture home",
  body: [{ _type: "block", children: [{ _type: "span", text: "Home words" }] }],
  seo: {},
  published_at: "2026-01-01T00:00:00Z",
  updated_at: "2026-01-01T00:00:00Z",
  translations: [],
  terms: [],
};

function mockCMS(): Server {
  return createServer((req, res) => {
    const url = new URL(req.url ?? "/", "http://cms.test");
    const path = url.pathname.slice(apiPrefix.length);
    let body: unknown;
    if (path === "/content-model") body = { data: builtinContentModel };
    if (path === "/languages") body = { data: [{ code: "en", url_prefix: "", is_default: true, direction: "ltr" }] };
    if (path === "/settings") body = { data: { languages: { en: { site_name: "Fixture", home: { type: "page", slug: "home" } } } } };
    if (path === "/entries") body = { data: [home], next_cursor: null, counts: { en: 1 } };
    if (path === "/entries/page/en/home") body = { data: home };
    if (path === "/terms") body = { data: [], next_cursor: null };
    if (path === "/redirects") body = { data: [] };
    if (path.startsWith("/comments/")) body = { data: [], more: false };
    res.writeHead(body ? 200 : 404, { "content-type": "application/json" }).end(JSON.stringify(body ?? { error: "not found" }));
  });
}

let api: Server;
let env: NodeJS.ProcessEnv;
let work = "";

beforeAll(async () => {
  work = mkdtempSync(join(webRoot, ".speculation-rules-"));
  api = mockCMS();
  await new Promise<void>((resolve) => api.listen(0, "127.0.0.1", resolve));
  const address = api.address();
  if (!address || typeof address === "string") throw new Error("mock CMS did not bind");
  const apiURL = `http://127.0.0.1:${address.port}`;
  env = { ...process.env, ASTRO_TELEMETRY_DISABLED: "1", CMS_API_URL: apiURL, CMS_MEDIA_URL: apiURL, SITE_URL: "https://speculation.test/" };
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

test("a static export prefetches moderately while the live renderer keeps its eager prefetch", async () => {
  const staticRules = JSON.parse(readFileSync(join(await build("static"), "speculationrules.json"), "utf8"));
  expect(staticRules.prefetch).toEqual([{ tag: "cms-prefetch", where: { href_matches: "/*" }, eagerness: "moderate" }]);
  expect(staticRules.prerender).toEqual([{ tag: "cms-prerender", where: { href_matches: "/*" }, eagerness: "moderate" }]);

  const { port, child } = await startRenderer(join(await build("server"), "server", "entry.mjs"), { cwd: webRoot, env });
  try {
    const response = await fetch(`http://127.0.0.1:${port}/speculationrules.json`);
    expect(response.status).toBe(200);
    const liveRules = await response.json();
    expect(liveRules.prefetch).toEqual([{ tag: "cms-prefetch", where: { href_matches: "/*" }, eagerness: "eager" }]);
    expect(liveRules.prerender).toEqual([{ tag: "cms-prerender", where: { href_matches: "/*" }, eagerness: "moderate" }]);
  } finally {
    child.kill();
  }
}, 240_000);

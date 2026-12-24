import { spawn } from "node:child_process";
import { mkdtempSync, rmSync } from "node:fs";
import { createServer, type Server } from "node:http";
import { join } from "node:path";
import { afterAll, beforeAll, expect, test } from "bun:test";
import { builtinContentModel } from "../src/lib/cms";
import { freePort, waitForServer } from "./renderer-server";

const webRoot = new URL("..", import.meta.url).pathname;
const apiPrefix = "/api/public/v1";
const coverIDs = ["2a7c1e90-4b3d-4f6a-9c21-7e5d8b0a1f32", "3b8d2f01-5c4e-4a7b-8d32-8f6e9c1b2a43"];

const term = { id: "00000000-0000-4000-8000-000000000101", taxonomy: "category", slug: "news", lang: "en", name: "News", description: "", count: 2 };
const shareID = "4c9e3a12-6d5f-4b8c-9e43-9a7f0d2c3b54";
const covered = coverIDs.map((coverID, index) => ({
  id: `00000000-0000-4000-8000-00000000000${index + 2}`,
  type: "post",
  slug: `post-${index + 1}`,
  lang: "en",
  translation_group: `00000000-0000-4000-8000-00000000001${index + 2}`,
  title: `Post ${index + 1}`,
  cover: { id: coverID, url: `/media/2026/12/${coverID}.png`, mime: "image/png", width: 1200, height: 600, alt: "", dominant_color: "#0a0a0a" },
  body: [],
  seo: {},
  published_at: `2026-01-0${index + 2}T00:00:00Z`,
  updated_at: `2026-01-0${index + 2}T00:00:00Z`,
  translations: [],
  terms: [{ taxonomy: "category", slug: "news", lang: "en", name: "News" }],
}));
// It has no cover, so the themes show its share image.
const shared = {
  ...covered[0],
  id: "00000000-0000-4000-8000-000000000004",
  slug: "shared",
  translation_group: "00000000-0000-4000-8000-000000000014",
  title: "Shared",
  cover: null,
  seo: { og_image: `/media/2026/12/${shareID}.png` },
  og_image_version: "a1b2c3d4",
};
const posts = [...covered, shared];
const home = { ...covered[0], id: "00000000-0000-4000-8000-000000000001", type: "page", slug: "home", title: "Fixture home", cover: null, terms: [] };
// An entry with the term whose type the model does not declare, so it has no page.
const pageless = { ...covered[0], id: "00000000-0000-4000-8000-000000000009", type: "retired-type", slug: "ada", title: "Ada without a page", cover: null };

function json(res: import("node:http").ServerResponse, data: unknown, status = 200) {
  res.writeHead(status, { "content-type": "application/json" }).end(JSON.stringify(data));
}

function mockCMS(): Server {
  return createServer((req, res) => {
    const url = new URL(req.url ?? "/", "http://cms.test");
    const path = url.pathname;
    if (path === `${apiPrefix}/content-model`) return json(res, { data: builtinContentModel });
    if (path === `${apiPrefix}/languages`) return json(res, { data: [{ code: "en", url_prefix: "", is_default: true, direction: "ltr" }] });
    if (path === `${apiPrefix}/settings`) return json(res, { data: { languages: { en: { site_name: "Fixture", home: { type: "page", slug: "home" } } } } });
    if (path === `${apiPrefix}/entries`) {
      const type = url.searchParams.get("type") ?? "";
      return json(res, { data: [home, ...posts].filter((candidate) => !type || candidate.type === type), next_cursor: null, counts: { en: posts.length } });
    }
    if (path === `${apiPrefix}/entries/post/en/shared`) return json(res, { data: shared });
    if (path === `${apiPrefix}/terms/category/en/news/entries`) return json(res, { data: [pageless, ...posts], next_cursor: null, term, translations: [] });
    if (path === `${apiPrefix}/terms`) return json(res, { data: [term], next_cursor: null });
    if (path === `${apiPrefix}/redirects`) return json(res, { data: [] });
    return json(res, { error: "not found" }, 404);
  });
}

let api: Server;
let apiURL = "";
let work = "";

beforeAll(async () => {
  work = mkdtempSync(join(webRoot, ".cache-tags-"));
  api = mockCMS();
  await new Promise<void>((resolve) => api.listen(0, "127.0.0.1", resolve));
  const address = api.address();
  if (!address || typeof address === "string") throw new Error("mock CMS did not bind");
  apiURL = `http://127.0.0.1:${address.port}`;
});

afterAll(async () => {
  await new Promise<void>((resolve) => api.close(() => resolve()));
  rmSync(work, { recursive: true, force: true });
});

test("pages carry a media tag for every image they show, and a share image's version", async () => {
  const serverOut = join(work, "server");
  const builder = spawn("bun", ["run", "build"], {
    cwd: webRoot,
    env: {
      ...process.env,
      OUTPUT: "server",
      ASTRO_OUT_DIR: serverOut,
      ASTRO_CACHE_DIR: join(work, "cache"),
      ASTRO_TELEMETRY_DISABLED: "1",
      CMS_API_URL: apiURL,
      CMS_MEDIA_URL: apiURL,
      SITE_URL: "https://tags.test/",
    },
    stdio: ["ignore", "pipe", "pipe"],
  });
  let log = "";
  builder.stdout.on("data", (data) => (log += data));
  builder.stderr.on("data", (data) => (log += data));
  if ((await new Promise<number | null>((resolve) => builder.on("close", resolve))) !== 0) throw new Error(`server build failed\n${log}`);

  for (const theme of ["starter", "business", "twentytwentyfive"]) {
    const port = await freePort();
    const renderer = spawn("node", [join(serverOut, "server", "entry.mjs")], {
      cwd: webRoot,
      env: { ...process.env, SITE_THEME: theme, HOST: "127.0.0.1", PORT: String(port), CMS_API_URL: apiURL, SITE_URL: "https://tags.test/" },
      stdio: ["ignore", "pipe", "pipe"],
    });
    const tags: Record<string, string[]> = {};
    const pages: Record<string, string> = {};
    try {
      await waitForServer(`http://127.0.0.1:${port}/`, renderer);
      for (const path of ["/blog/", "/category/news/", "/blog/shared/"]) {
        const response = await fetch(`http://127.0.0.1:${port}${path}`);
        expect(response.status).toBe(200);
        tags[path] = (response.headers.get("X-Cache-Tags") ?? "").split(",").map((tag) => tag.trim());
        pages[path] = await response.text();
      }
    } finally {
      renderer.kill();
    }
    for (const path of ["/blog/", "/category/news/"]) {
      for (const id of [...coverIDs, shareID]) expect(tags[path]).toContain(`media:${id}`);
    }
    expect(tags["/blog/shared/"]).toContain(`media:${shareID}`);

    const copies = (path: string) => (pages[path] ?? "").match(new RegExp(`/_image/?\\?[^" ]*${shareID}[^" ]*`, "g")) ?? [];
    // The starter's lists show no images, and Twenty Twenty-Five's posts show only a cover.
    const showing = { starter: ["/blog/shared/"], business: ["/blog/", "/category/news/", "/blog/shared/"], twentytwentyfive: ["/blog/", "/category/news/"] }[theme] ?? [];
    for (const path of showing) {
      expect(copies(path).length, `${theme} ${path}`).toBeGreaterThan(0);
      expect(copies(path).filter((url) => !url.includes("v=a1b2c3d4")), `${theme} ${path}`).toEqual([]);
    }
    expect(pages["/category/news/"]).toContain("Post 1");
    expect(pages["/category/news/"]).not.toContain("Ada without a page");
  }
}, 240_000);

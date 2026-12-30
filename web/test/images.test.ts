import { spawn } from "node:child_process";
import { existsSync, mkdtempSync, readdirSync, readFileSync, rmSync, statSync } from "node:fs";
import { createServer, type Server } from "node:http";
import { join } from "node:path";
import { deflateSync } from "node:zlib";
import { afterAll, beforeAll, expect, test } from "bun:test";
import { builtinContentModel } from "../src/lib/cms";
import { imageWidths } from "../src/lib/media";
import { startRenderer } from "./renderer-server";

const webRoot = new URL("..", import.meta.url).pathname;
const apiPrefix = "/api/public/v1";
const coverKey = "/media/2026/12/0b6f8a4e-6d1c-4c8e-9a51-3f2a1d7c9e10.png";
const bodyKey = "/media/2026/12/1c7a9b5f-7e2d-4d9f-8b62-4a3b2e8d0f21.png";
const iconKey = "/media/2026/12/2b8c0d6f-8e3f-4e0a-9c73-5b4d3f2e1a32.png";

function crc32(data: Uint8Array): number {
  let crc = 0xffffffff;
  for (const byte of data) {
    crc ^= byte;
    for (let bit = 0; bit < 8; bit++) crc = crc & 1 ? (crc >>> 1) ^ 0xedb88320 : crc >>> 1;
  }
  return (crc ^ 0xffffffff) >>> 0;
}

function chunk(type: string, data: Uint8Array): Buffer {
  const body = Buffer.concat([Buffer.from(type, "ascii"), data]);
  const out = Buffer.alloc(12 + data.length);
  out.writeUInt32BE(data.length, 0);
  body.copy(out, 4);
  out.writeUInt32BE(crc32(body), 8 + data.length);
  return out;
}

// A plain RGB PNG, so the test needs no image library of its own.
function png(width: number, height: number): Buffer {
  const header = Buffer.alloc(13);
  header.writeUInt32BE(width, 0);
  header.writeUInt32BE(height, 4);
  header.set([8, 2, 0, 0, 0], 8);
  const rows = Buffer.alloc((width * 3 + 1) * height);
  for (let y = 0; y < height; y++) {
    for (let x = 0; x < width; x++) rows.set([x % 256, y % 256, 128], y * (width * 3 + 1) + 1 + x * 3);
  }
  return Buffer.concat([
    Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]),
    chunk("IHDR", header),
    chunk("IDAT", deflateSync(rows)),
    chunk("IEND", new Uint8Array()),
  ]);
}

const files = new Map([
  [coverKey, png(2400, 1200)],
  [bodyKey, png(900, 600)],
  [iconKey, png(512, 512)],
]);

const entry = {
  id: "00000000-0000-4000-8000-000000000002",
  type: "post",
  slug: "hello",
  lang: "en",
  translation_group: "00000000-0000-4000-8000-000000000012",
  title: "Fixture post",
  cover: { id: "0b6f8a4e-6d1c-4c8e-9a51-3f2a1d7c9e10", url: coverKey, mime: "image/png", width: 2400, height: 1200, alt: "Cover photo", blurhash: "L~KUZk00Rj-;ofWBayj[fQfQfQfQ", dominant_color: "#0a0a0a", version: "a1b2c3d4" },
  body: [
    { _type: "block", _key: "p", style: "normal", children: [{ _type: "span", text: "Fixture post body" }], markDefs: [] },
    { _type: "image", _key: "i", src: bodyKey, width: 900, height: 600, alt: "Body photo", dominant_color: "#1e5aa0", version: "e5f60718" },
  ],
  seo: {},
  published_at: "2026-01-02T00:00:00Z",
  updated_at: "2026-01-02T00:00:00Z",
  translations: [],
  terms: [],
};
const home = { ...entry, id: "00000000-0000-4000-8000-000000000001", type: "page", slug: "home", title: "Fixture home", cover: null, body: [] };

function json(res: import("node:http").ServerResponse, data: unknown, status = 200) {
  res.writeHead(status, { "content-type": "application/json" }).end(JSON.stringify(data));
}

function mockCMS(): Server {
  return createServer((req, res) => {
    const url = new URL(req.url ?? "/", "http://cms.test");
    const path = url.pathname;
    const file = files.get(path);
    if (file) {
      res.writeHead(200, { "content-type": "image/png", "cache-control": "public, max-age=31536000, immutable" });
      return res.end(req.method === "HEAD" ? undefined : file);
    }
    if (path === `${apiPrefix}/content-model`) return json(res, { data: builtinContentModel });
    if (path === `${apiPrefix}/languages`) return json(res, { data: [{ code: "en", url_prefix: "", is_default: true, direction: "ltr" }] });
    if (path === `${apiPrefix}/settings`) {
      return json(res, {
        data: {
          languages: { en: { site_name: "Fixture", home: { type: "page", slug: "home" } } },
          site_icon: { url: iconKey, width: 512, height: 512, version: "89abcdef" },
        },
      });
    }
    if (path === `${apiPrefix}/entries`) {
      const type = url.searchParams.get("type") ?? "";
      // Like the real API, the list fills body images from the media library
      // only when asked to.
      const resolved = url.searchParams.get("resolve_media") === "true";
      const data = [home, entry]
        .filter((candidate) => !type || candidate.type === type)
        .map((candidate) => (resolved ? candidate : { ...candidate, body: candidate.body.map((block) => ({ ...block, dominant_color: undefined, version: undefined })) }));
      return json(res, { data, next_cursor: null, counts: { en: 1 } });
    }
    if (path.startsWith(`${apiPrefix}/entries/`)) {
      const [type, , slug] = path.slice(`${apiPrefix}/entries/`.length).split("/").map(decodeURIComponent);
      const found = [home, entry].find((candidate) => candidate.type === type && candidate.slug === slug);
      return found ? json(res, { data: found }) : json(res, { error: "not found" }, 404);
    }
    if (path.startsWith(`${apiPrefix}/comments/`)) return json(res, { data: [], more: false });
    if (path === `${apiPrefix}/terms`) return json(res, { data: [], next_cursor: null });
    if (path === `${apiPrefix}/redirects`) {
      return json(res, {
        data: [
          {
            id: "00000000-0000-4000-8000-000000000020",
            source_path: "/favicon.ico",
            target: "/icon-redirect/",
            status: 302,
            only_when_missing: true,
            created_at: "2026-01-01T00:00:00Z",
            updated_at: "2026-01-01T00:00:00Z",
          },
        ],
      });
    }
    return json(res, { error: "not found" }, 404);
  });
}

function walkFiles(dir: string, suffix: string): string[] {
  const out: string[] = [];
  for (const name of readdirSync(dir)) {
    const full = join(dir, name);
    if (statSync(full).isDirectory()) out.push(...walkFiles(full, suffix));
    else if (full.endsWith(suffix)) out.push(full);
  }
  return out;
}

async function build(output: "server" | "static", outDir: string, cacheDir: string): Promise<number> {
  const started = performance.now();
  const child = spawn("bun", ["run", "build"], {
    cwd: webRoot,
    env: {
      ...process.env,
      OUTPUT: output,
      ASTRO_OUT_DIR: outDir,
      ASTRO_CACHE_DIR: cacheDir,
      ASTRO_TELEMETRY_DISABLED: "1",
      CMS_API_URL: apiURL,
      CMS_MEDIA_URL: apiURL,
      SITE_URL: "https://images.test/",
    },
    stdio: ["ignore", "pipe", "pipe"],
  });
  let log = "";
  child.stdout.on("data", (data) => (log += data));
  child.stderr.on("data", (data) => (log += data));
  const status = await new Promise<number | null>((resolve) => child.on("close", resolve));
  if (status !== 0) throw new Error(`${output} build failed\n${log}`);
  return performance.now() - started;
}

function imageTag(html: string, alt: string): string {
  const tag = html.match(new RegExp(`<img[^>]*alt="${alt}"[^>]*>`))?.[0];
  if (!tag) throw new Error(`no <img alt="${alt}">`);
  return tag;
}

function attribute(tag: string, name: string): string {
  return (tag.match(new RegExp(`\\s${name}="([^"]*)"`))?.[1] ?? "").replace(/&(?:#38|amp);/g, "&");
}

function webpSize(data: Uint8Array): [number, number] {
  const view = new DataView(data.buffer, data.byteOffset);
  const kind = Buffer.from(data.subarray(12, 16)).toString("ascii");
  if (kind === "VP8X") return [1 + (view.getUint32(24, true) & 0xffffff), 1 + (view.getUint32(27, true) & 0xffffff)];
  if (kind === "VP8L") {
    const bits = view.getUint32(21, true);
    return [(bits & 0x3fff) + 1, ((bits >> 14) & 0x3fff) + 1];
  }
  return [view.getUint16(26, true) & 0x3fff, view.getUint16(28, true) & 0x3fff];
}

function pngSize(data: Uint8Array): [number, number] {
  const view = new DataView(data.buffer, data.byteOffset);
  return [view.getUint32(16), view.getUint32(20)];
}

function iconLinks(html: string): string[] {
  return [...html.matchAll(/<link\b(?:[^>"']|"[^"]*"|'[^']*')*>/g)].map((match) => match[0]).filter((tag) => /rel=/.test(tag) && /icon/.test(tag));
}

// The starter home without a cover shows the site's own /hero.svg as it is.
function expectPlainHero(html: string) {
  const hero = html.match(/<img[^>]*class="hero-image"[^>]*>/)?.[0] ?? "";
  expect(attribute(hero, "src")).toBe("/hero.svg");
  expect([attribute(hero, "width"), attribute(hero, "height")]).toEqual(["1200", "630"]);
  expect(hero).not.toContain("srcset");
  expect(html.replace(/<link rel="(?:icon|apple-touch-icon)"[^>]*>/g, "")).not.toContain("/_image");
}

function srcset(tag: string): { url: string; width: number }[] {
  const value = tag.match(/srcset="([^"]*)"/)?.[1] ?? "";
  return value.split(",").map((item) => {
    const [url = "", descriptor = ""] = item.trim().split(/\s+/);
    return { url: url.replace(/&(?:#38|amp);/g, "&"), width: Number(descriptor.replace("w", "")) };
  });
}

let api: Server;
let apiURL = "";
let work = "";

beforeAll(async () => {
  work = mkdtempSync(join(webRoot, ".images-"));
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

test("a static build converts every srcset width to a WebP file and never points at /_image", async () => {
  const cacheDir = join(work, "cache");
  const cold = await build("static", join(work, "static-1"), cacheDir);
  const staticOut = join(work, "static-2");
  const warm = await build("static", staticOut, cacheDir);
  console.log(`static build with 2 images: ${Math.round(cold)} ms cold, ${Math.round(warm)} ms with the image cache`);

  const pages = walkFiles(staticOut, ".html");
  expect(pages.filter((file) => readFileSync(file, "utf8").includes("/_image"))).toEqual([]);
  const post = readFileSync(join(staticOut, "blog", "hello", "index.html"), "utf8");
  const coverTag = imageTag(post, "Cover photo");
  const cover = srcset(coverTag);
  expect(cover.map((item) => item.width)).toEqual(imageWidths);
  expect(attribute(coverTag, "width")).toBe("1200");
  const bodyTag = imageTag(post, "Body photo");
  const body = srcset(bodyTag);
  expect(body.map((item) => item.width)).toEqual([640, 750, 828, 960]);
  expect([attribute(bodyTag, "width"), attribute(bodyTag, "height")]).toEqual(["900", "600"]);
  for (const { url } of [...cover, ...body]) {
    expect(url).toMatch(/^\/_astro\/.+\.webp$/);
    const file = join(staticOut, url);
    expect(existsSync(file)).toBe(true);
    expect(readFileSync(file).subarray(8, 12).toString("ascii")).toBe("WEBP");
  }
  expect(existsSync(join(cacheDir, "assets"))).toBe(true);
  // Each placeholder is a data URL <img> right before its image, with no inline style.
  const placeholder = /<span class="cms-image">\s*<img class="([^"]*)" src="data:image\/png;base64,[^"]+" width="(\d+)" alt="" aria-hidden="true">\s*(<img[^>]*>)/g;
  const placeholders = [...post.matchAll(placeholder)].map(([, className, width, tag = ""]) => [className, width, attribute(tag, "alt")]);
  expect(placeholders).toEqual([
    ["hero-image cms-image-placeholder", "1200", "Cover photo"],
    ["cms-image-placeholder", "900", "Body photo"],
  ]);
  expect(post).toMatch(/<span class="cms-picture">\s*<span class="cms-image">/);
  const icons = iconLinks(post);
  expect(icons).toHaveLength(2);
  const iconSizes = new Map<string, number>();
  for (const tag of icons) {
    const href = attribute(tag, "href");
    expect(href).toMatch(/^\/_astro\/.+\.png$/);
    const file = join(staticOut, href);
    expect(existsSync(file)).toBe(true);
    const [width, height] = pngSize(readFileSync(file));
    expect(width).toBe(height);
    iconSizes.set(tag.includes("apple-touch-icon") ? "apple" : "icon", width);
  }
  expect(iconSizes).toEqual(new Map([["icon", 32], ["apple", 180]]));
  expect(walkFiles(join(staticOut, "_astro"), ".png").filter((file) => file.includes("2b8c0d6f-8e3f-4e0a-9c73-5b4d3f2e1a32"))).toHaveLength(2);
  const iconFile = files.get(iconKey);
  if (!iconFile) throw new Error("fixture icon missing");
  expect(readFileSync(join(staticOut, "favicon.ico")).equals(iconFile)).toBe(true);
  expect(readFileSync(join(staticOut, "_headers"), "utf8")).toContain("/favicon.ico\n  Content-Type: image/png\n");
  expect(readFileSync(join(staticOut, "_redirects"), "utf8")).not.toContain("/favicon.ico /icon-redirect/");
  expectPlainHero(readFileSync(join(staticOut, "index.html"), "utf8"));
}, 240_000);

test("a server build asks the image endpoint only for listed widths at quality 85 in WebP, without a height", async () => {
  const serverOut = join(work, "server");
  await build("server", serverOut, join(work, "server-cache"));
  const started = await startRenderer(join(serverOut, "server", "entry.mjs"), {
    cwd: webRoot,
    env: { ...process.env, CMS_API_URL: apiURL, SITE_URL: "https://images.test/" },
  });
  const { port } = started;
  const renderer = started.child;
  let html = "";
  let homeHTML = "";
  try {
    const page = await fetch(`http://127.0.0.1:${port}/blog/hello/`);
    expect(page.status).toBe(200);
    html = await page.text();
    homeHTML = await (await fetch(`http://127.0.0.1:${port}/`)).text();
    const [first] = srcset(imageTag(html, "Cover photo"));
    const copy = new Uint8Array(await (await fetch(`http://127.0.0.1:${port}${first?.url}`)).arrayBuffer());
    expect(Buffer.from(copy.subarray(8, 12)).toString("ascii")).toBe("WEBP");
    // VP8 frame width without a height in the URL: 640 wide, the cover's 2:1 shape kept.
    expect(webpSize(copy)).toEqual([640, 320]);
  } finally {
    renderer.kill();
  }
  const coverTag = imageTag(html, "Cover photo");
  const fallback = new URL(attribute(coverTag, "src"), "https://images.test").searchParams;
  expect(fallback.get("w")).toBe("1280");
  expect(fallback.has("h")).toBe(false);
  for (const { url, width } of srcset(coverTag)) {
    const query = new URL(url, "https://images.test").searchParams;
    expect(new URL(url, "https://images.test").pathname).toBe("/_image/");
    // The renderer reads the path from its own media origin.
    expect(query.get("href")).toBe(coverKey);
    expect(query.get("w")).toBe(String(width));
    expect(query.get("q")).toBe("85");
    expect(query.get("f")).toBe("webp");
    // The cover's sha256 prefix, so a replaced file gets new URLs.
    expect(query.get("v")).toBe("a1b2c3d4");
    expect([...query.keys()].sort()).toEqual(["f", "href", "q", "v", "w"]);
    expect(imageWidths).toContain(width);
  }
  for (const { url } of srcset(imageTag(html, "Body photo"))) {
    expect(new URL(url, "https://images.test").searchParams.get("v")).toBe("e5f60718");
  }
  const serverIcons = iconLinks(html);
  expect(serverIcons).toHaveLength(2);
  for (const tag of serverIcons) {
    const query = new URL(attribute(tag, "href"), "https://images.test").searchParams;
    expect(query.get("href")).toBe(iconKey);
    expect(query.get("w")).toBe(tag.includes("apple-touch-icon") ? "180" : "32");
    expect(query.get("q")).toBe("85");
    expect(query.get("f")).toBe("png");
    expect(query.get("v")).toBe("89abcdef");
    expect(query.has("h")).toBe(false);
  }
  expectPlainHero(homeHTML);
}, 240_000);

import { expect, test } from "bun:test";
import { heroImageSrc, imageWidths, mediaAvailable, mediaSrc, responsiveImage } from "./media";

test("media paths resolve against the media origin", () => {
  expect(mediaSrc("/media/2026/12/a.png", "http://api:8080")).toBe("http://api:8080/media/2026/12/a.png");
  expect(mediaSrc("https://cdn.example/a.png", "http://api:8080")).toBe("https://cdn.example/a.png");
  expect(mediaSrc("/hero.svg", "http://api:8080")).toBe("/hero.svg");
});

test("values Astro cannot render as an image are dropped", () => {
  for (const bad of ["og.png", "media/2026/12/a.jpg", " /media/a.png", "//evil.example/a.png", "javascript:alert(1)", ""]) {
    expect(mediaSrc(bad, "http://api:8080")).toBe("");
  }
});

test("the site's public media URLs are read from the media origin", () => {
  expect(mediaSrc("https://example.test/media/a.png", "http://api:8080", "https://example.test")).toBe("http://api:8080/media/a.png");
  expect(mediaSrc("https://example.test/other/a.png", "http://api:8080", "https://example.test")).toBe("https://example.test/other/a.png");
  expect(mediaSrc("https://api-site.test/media/a.png", "http://api:8080", "https://renderer-site.test")).toBe("http://api:8080/media/a.png");
});

test("a missing or unreachable image is reported unavailable", async () => {
  const status = (code: number, type = "image/png") =>
    (async () => new Response(null, { status: code, headers: { "content-type": type } })) as unknown as typeof fetch;
  const fail = (async () => { throw new Error("down"); }) as unknown as typeof fetch;
  expect(await mediaAvailable("http://api:8080/media/a.png", status(200))).toBe(true);
  expect(await mediaAvailable("http://api:8080/media/gone.png", status(404))).toBe(false);
  expect(await mediaAvailable("http://api:8080/media/brochure.pdf", status(200, "application/pdf"))).toBe(false);
  expect(await mediaAvailable("http://api:8080/media/a.png", fail)).toBe(false);
  expect(await mediaAvailable("/hero.svg", fail)).toBe(true);
});

test("a hero image is only taken from the media origin or a site path", () => {
  const media = "http://media.local";
  const site = "http://site.local";
  expect(heroImageSrc("/media/a.png", media, site)).toBe("http://media.local/media/a.png");
  expect(heroImageSrc("http://site.local/media/a.png", media, site)).toBe("http://media.local/media/a.png");
  expect(heroImageSrc("http://media.local/media/a.png", media, site)).toBe("http://media.local/media/a.png");
  expect(heroImageSrc("/hero.svg", media, site)).toBe("/hero.svg");
  for (const bad of ["http://127.0.0.1:9/x", "https://cdn.example/a.png", "http://media.local/admin", "/media/../admin", "http://site.local/other.png", "/\\evil.example/x.png", "/\\/evil.example/x.png", "/\t/evil.example/x.png", "/media/\\evil.example/x.png"]) {
    expect(heroImageSrc(bad, media, site)).toBe("");
  }
});

test("the availability check gives up after a timeout and does not follow redirects", async () => {
  let init: RequestInit | undefined;
  const spy = (async (_: string, options?: RequestInit) => {
    init = options;
    return new Response(null, { status: 200, headers: { "content-type": "image/png" } });
  }) as unknown as typeof fetch;
  await mediaAvailable("http://media.local/media/a.png", spy);
  expect(init?.signal).toBeInstanceOf(AbortSignal);
  expect(init?.redirect).toBe("manual");
  const redirect = (async () => new Response(null, { status: 302, headers: { location: "http://127.0.0.1/" } })) as unknown as typeof fetch;
  expect(await mediaAvailable("http://media.local/media/a.png", redirect)).toBe(false);
});

test("with a public media URL, a redirect to that origin is followed once and no further", async () => {
  const pub = "https://bucket.example";
  const calls: string[] = [];
  const routes: Record<string, Response> = {
    "http://media.local/media/a.png": new Response(null, { status: 301, headers: { location: "https://bucket.example/prefix/a.png" } }),
    "https://bucket.example/prefix/a.png": new Response(null, { status: 200, headers: { "content-type": "image/png" } }),
    "http://media.local/media/b.png": new Response(null, { status: 301, headers: { location: "https://bucket.example/prefix/b.png" } }),
    "https://bucket.example/prefix/b.png": new Response(null, { status: 302, headers: { location: "https://bucket.example/prefix/c.png" } }),
    "http://media.local/media/evil.png": new Response(null, { status: 302, headers: { location: "http://127.0.0.1/" } }),
  };
  const fetcher = (async (url: string, options?: RequestInit) => {
    calls.push(url);
    expect(options?.redirect).toBe("manual");
    expect(options?.signal).toBeInstanceOf(AbortSignal);
    return routes[url] ?? new Response(null, { status: 200, headers: { "content-type": "image/png" } });
  }) as unknown as typeof fetch;
  expect(await mediaAvailable("http://media.local/media/a.png", fetcher, pub)).toBe(true);
  expect(calls).toEqual(["http://media.local/media/a.png", "https://bucket.example/prefix/a.png"]);
  calls.length = 0;
  expect(await mediaAvailable("http://media.local/media/b.png", fetcher, pub)).toBe(false);
  expect(calls).toEqual(["http://media.local/media/b.png", "https://bucket.example/prefix/b.png"]);
  calls.length = 0;
  expect(await mediaAvailable("http://media.local/media/evil.png", fetcher, pub)).toBe(false);
  expect(calls).toEqual(["http://media.local/media/evil.png"]);
  calls.length = 0;
  expect(await mediaAvailable("http://media.local/media/a2.png", (async (url: string) => {
    calls.push(url);
    return new Response(null, { status: 301, headers: { location: "https://bucket.example/a.png" } });
  }) as unknown as typeof fetch)).toBe(false);
  expect(calls).toEqual(["http://media.local/media/a2.png"]);
});

test("with a public media URL, a hero image on that origin is accepted", () => {
  const media = "http://media.local";
  const site = "http://site.local";
  const pub = "https://bucket.example";
  expect(heroImageSrc("https://bucket.example/prefix/a.png", media, site, pub)).toBe("https://bucket.example/prefix/a.png");
  expect(heroImageSrc("/media/a.png", media, site, pub)).toBe("http://media.local/media/a.png");
  for (const bad of ["https://bucket.example.evil/a.png", "http://bucket.example/a.png", "http://127.0.0.1:9/x", "https://cdn.example/a.png"]) {
    expect(heroImageSrc(bad, media, site, pub)).toBe("");
  }
  expect(heroImageSrc("https://bucket.example/prefix/a.png", media, site)).toBe("");
});

test("srcset holds the display width and the listed widths up to twice it, never past the original", () => {
  expect(responsiveImage({ width: 1200, height: 630 }, { width: 4000, height: 3000 })).toEqual({
    width: 1200,
    height: 900,
    src: { width: 1280, height: 960 },
    widths: [640, 750, 828, 960, 1080, 1200, 1280, 1600, 1920],
    sizes: "(min-width: 1200px) 1200px, 100vw",
  });
  expect(responsiveImage({ width: 1517, height: 1000 }, { width: 1517, height: 1000 }).widths).toEqual([640, 750, 828, 960, 1080, 1280, 1517]);
  expect(responsiveImage({ width: 640, height: 360 }).widths).toEqual([640, 750, 828, 960, 1080, 1280]);
  expect(responsiveImage({ width: 5000, height: 2500 }, { width: 5000, height: 2500 }).widths.at(-1)).toBe(1920);
});

test("an image is shown at its display width, with a fallback copy that covers it", () => {
  const image = responsiveImage({ width: 900, height: 600 }, { width: 900, height: 600 });
  expect([image.width, image.height]).toEqual([900, 600]);
  expect(image.src).toEqual({ width: 900, height: 600 });
  const wide = responsiveImage({ width: 900, height: 600 }, { width: 3000, height: 2000 });
  expect([wide.width, wide.src.width]).toEqual([900, 960]);
  for (const box of [{ width: 1200, height: 630 }, { width: 700, height: 500 }, { width: 3000, height: 2000 }]) {
    const plan = responsiveImage(box, { width: 4000, height: 2000 });
    expect(plan.src.width).toBeGreaterThanOrEqual(plan.width);
    expect(plan.widths).toContain(plan.width);
    expect(plan.widths.every((width) => width === plan.width || imageWidths.includes(width))).toBe(true);
  }
});

test("a small original is never enlarged", () => {
  expect(responsiveImage({ width: 1200, height: 630 }, { width: 300, height: 200 })).toEqual({
    width: 300,
    height: 200,
    src: { width: 300, height: 200 },
    widths: [300],
    sizes: "(min-width: 300px) 300px, 100vw",
  });
});

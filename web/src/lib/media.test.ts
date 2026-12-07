import { expect, test } from "bun:test";
import { heroImageSrc, mediaAvailable, mediaSrc } from "./media";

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

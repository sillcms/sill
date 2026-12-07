import { expect, test } from "bun:test";
import { mediaAvailable, mediaSrc } from "./media";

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

import { expect, test } from "bun:test";
import type { AstroRuntimeLogger } from "astro";
import { mediaOrigin } from "./media";
import service, { allowedTransform, mediaHref } from "./image-service";

const file = "/media/2026/12/0b6f8a4e-6d1c-4c8e-9a51-3f2a1d7c9e10.png";
const allowed = `href=${encodeURIComponent(file)}&w=640&f=webp&q=85`;
const imageConfig: Parameters<typeof service.parseURL>[1] = {
  endpoint: { route: "/_image" },
  service: { entrypoint: "", config: {} },
  domains: [],
  remotePatterns: [],
  dangerouslyProcessSVG: false,
  responsiveStyles: false,
};
const logger: AstroRuntimeLogger = { info: () => {}, warn: () => {}, error: () => {} };

test("the image endpoint takes only the transforms the site uses", async () => {
  expect(allowedTransform(new URLSearchParams(allowed))).toBe(true);
  const transform = await service.parseURL(new URL(`https://site.test/_image/?${allowed}`), imageConfig, logger);
  expect(transform?.width).toBe(640);
  for (const query of [
    "",
    `href=${encodeURIComponent(file)}&f=webp&q=85`,
    `href=${encodeURIComponent(file)}&w=700&f=webp&q=85`,
    `href=${encodeURIComponent(file)}&w=0640&f=webp&q=85`,
    `href=${encodeURIComponent(file)}&w=640&f=avif&q=85`,
    `href=${encodeURIComponent(file)}&w=640&f=webp&q=100`,
    `${allowed}&h=320`,
    `${allowed}&fit=cover`,
    `${allowed}&position=top`,
    `${allowed}&background=red`,
    `${allowed}&w=750`,
    `href=%2Fhero.svg&w=640&f=webp&q=85`,
    `href=%2Fmedia%2Fpending%2Fa.png&w=640&f=webp&q=85`,
    `href=${encodeURIComponent(`https://evil.example${file}`)}&w=640&f=webp&q=85`,
  ]) {
    expect(allowedTransform(new URLSearchParams(query))).toBe(false);
    expect(service.parseURL(new URL(`https://site.test/_image/?${query}`), imageConfig, logger)).toBeUndefined();
  }
});


test("the image endpoint takes the site icon's two PNG widths", () => {
  for (const width of ["32", "180"]) {
    expect(allowedTransform(new URLSearchParams(`href=${encodeURIComponent(file)}&w=${width}&f=png&q=85`))).toBe(true);
  }
  for (const query of [
    `href=${encodeURIComponent(file)}&w=32&f=webp&q=85`,
    `href=${encodeURIComponent(file)}&w=640&f=png&q=85`,
    `href=${encodeURIComponent(file)}&w=181&f=png&q=85`,
  ]) {
    expect(allowedTransform(new URLSearchParams(query))).toBe(false);
  }
});

test("the image endpoint takes an optional v of exactly 8 lowercase hex characters", async () => {
  expect(allowedTransform(new URLSearchParams(`${allowed}&v=0123abcd`))).toBe(true);
  const transform = await service.parseURL(new URL(`https://site.test/_image/?${allowed}&v=0123abcd`), imageConfig, logger);
  expect(transform?.width).toBe(640);
  for (const v of ["xyz", "0123abcde", "0123abc", "0123ABCD", ""]) {
    expect(allowedTransform(new URLSearchParams(`${allowed}&v=${v}`))).toBe(false);
  }
  expect(allowedTransform(new URLSearchParams(`${allowed}&v=0123abcd&v=89abcdef`))).toBe(false);
});

test("a copy's URL carries v only when the file's version is known", () => {
  const src = `${mediaOrigin}${file}`;
  const withVersion = service.getURL({ src, width: 640, format: "webp", quality: 85, version: "0123abcd" }, imageConfig, logger);
  expect(new URL(String(withVersion), "https://site.test").searchParams.get("v")).toBe("0123abcd");
  for (const version of [undefined, "xyz"]) {
    const url = service.getURL({ src, width: 640, format: "webp", quality: 85, version }, imageConfig, logger);
    expect(new URL(String(url), "https://site.test").searchParams.has("v")).toBe(false);
  }
});

test("the version stays out of the <img> attributes and into the static file name", async () => {
  const options = { src: `${mediaOrigin}${file}`, width: 640, height: 320, format: "webp", quality: 85, version: "0123abcd" };
  const attributes = await service.getHTMLAttributes?.(options, imageConfig, logger);
  expect(attributes).toBeDefined();
  expect(Object.keys(attributes ?? {})).not.toContain("version");
  expect(attributes?.width).toBe(640);
  expect(service.propertiesToHash).toContain("version");
});

test("a media href is a plain /media/ path or a URL under the public media base, never a pending upload", () => {
  const name = "2026/12/0b6f8a4e-6d1c-4c8e-9a51-3f2a1d7c9e10/0b6f8a4e-6d1c-4c8e-9a51-3f2a1d7c9e11.png";
  const base = "https://media.example.com/cdn/site/";
  for (const [href, want] of [
    [`/media/${name}`, true],
    [`${base}${name}`, true],
    ["/media/pending/2026/12/a.png", false],
    ["/media/%70ending/2026/12/a.png", false],
    [`/media/2026/12/a.png%3Fx`, false],
    ["/media//pending/a.png", false],
    ["/media/2026/../pending/a.png", false],
    ["/media/2026\\12/a.png", false],
    [`${base}pending/${name}`, false],
    [`${base}Pending/${name}`, false],
    [`${base}%70ending/${name}`, false],
    [`${base}pending%2F${name}`, false],
    // A base built without MEDIA_S3_PREFIX still refuses pending keys under the prefix.
    [`https://media.example.com/cdn/site/pending/${name}`, false],
    [`https://media.example.com/cdn/${name}`, false],
    [`https://media.example.com/${name}`, false],
    [`https://evil.example/cdn/site/${name}`, false],
    [`${base}${name}?x=1`, false],
  ] as const) {
    expect([href, mediaHref(href, base)]).toEqual([href, want]);
  }
  expect(mediaHref(`https://media.example.com/cdn/site/pending/${name}`, "https://media.example.com/cdn/")).toBe(false);
  expect(mediaHref(`${base}${name}`, "")).toBe(false);
  const query = (href: string) => new URLSearchParams({ href, w: "640", f: "webp", q: "85" });
  expect(allowedTransform(query(`${base}${name}`), base)).toBe(true);
  expect(allowedTransform(query(`${base}pending/${name}`), base)).toBe(false);
  expect(allowedTransform(query(`${base}${name}`), "")).toBe(false);
});

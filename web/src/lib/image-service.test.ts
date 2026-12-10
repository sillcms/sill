import { expect, test } from "bun:test";
import type { AstroRuntimeLogger } from "astro";
import service, { allowedTransform } from "./image-service";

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

import { expect, test } from "bun:test";
import type { SiteSettings } from "./cms";
import { homeFor, siteNameFor, verificationMeta } from "./site";

const settings: SiteSettings = {
  google_site_verification: "g".repeat(43),
  languages: {
    en: { site_name: "Field Notes", home: { type: "page", slug: "start" } },
    de: { tagline: "Nur ein Slogan" },
  },
};

test("site name comes from the language's settings, then the fallback", () => {
  expect(siteNameFor(settings, "en", "Env Name")).toBe("Field Notes");
  expect(siteNameFor(settings, "de", "Env Name")).toBe("Env Name");
  expect(siteNameFor(undefined, "en", "Env Name")).toBe("Env Name");
});

test("home is the configured entry, otherwise the page with slug home", () => {
  expect(homeFor(settings, "en")).toEqual({ type: "page", slug: "start" });
  expect(homeFor(settings, "de")).toEqual({ type: "page", slug: "home" });
});

test("verification meta lists only the configured engines", () => {
  expect(verificationMeta(settings)).toEqual([{ name: "google-site-verification", content: "g".repeat(43) }]);
  expect(verificationMeta({ languages: {}, bing_site_verification: "A".repeat(32) })).toEqual([
    { name: "msvalidate.01", content: "A".repeat(32) },
  ]);
  expect(verificationMeta(undefined)).toEqual([]);
});

import { expect, test } from "bun:test";
import { AI_CRAWLERS, contentSignal, readAIPolicy, robotsText, staticHeaders, tdmReservation } from "./aipolicy";

const sitemap = new URL("https://example.com/sitemap-index.xml");

test("readAIPolicy allows search and AI input but reserves training by default", () => {
  expect(readAIPolicy({})).toEqual({ search: true, input: true, train: false });
});

for (const search of ["yes", "no"] as const) {
  for (const input of ["yes", "no"] as const) {
    for (const train of ["yes", "no"] as const) {
      test(`policy search=${search}, input=${input}, train=${train}`, () => {
        const policy = readAIPolicy({ SITE_AI_SEARCH: search, SITE_AI_INPUT: input, SITE_AI_TRAIN: train });
        const signal = `search=${search}, ai-input=${input}, ai-train=${train}`;
        expect(contentSignal(policy)).toBe(signal);

        const robots = robotsText(policy, sitemap);
        expect(robots).toContain(`User-agent: *\nAllow: /\nContent-Signal: ${signal}\n`);
        expect(robots).toContain(`Sitemap: ${sitemap.href}`);
        for (const crawler of AI_CRAWLERS) {
          const allowed =
            crawler.purpose === "search" ? policy.search : crawler.purpose === "ai-input" ? policy.input : policy.train;
          expect(crawler.source.startsWith("https://")).toBe(true);
          expect(robots.includes(`User-agent: ${crawler.userAgent}\nDisallow: /`)).toBe(!allowed);
        }

        expect(tdmReservation(policy)).toEqual([{ location: "/", "tdm-reservation": train === "no" ? 1 : 0 }]);
        const headers = staticHeaders(policy);
        expect(headers).toContain(`Content-Signal: ${signal}`);
        expect(headers).not.toContain("X-Robots-Tag");
      });
    }
  }
}

for (const name of ["SITE_AI_SEARCH", "SITE_AI_INPUT", "SITE_AI_TRAIN"]) {
  test(`readAIPolicy rejects an invalid ${name} value`, () => {
    let message = "";
    try {
      readAIPolicy({ [name]: "true" });
    } catch (err) {
      message = (err as Error).message;
    }
    expect(message).toContain(`${name} must be "yes" or "no"`);
  });
}

test("readAIPolicy treats an empty value as unset", () => {
  expect(readAIPolicy({ SITE_AI_SEARCH: "", SITE_AI_INPUT: "", SITE_AI_TRAIN: "" })).toEqual({
    search: true,
    input: true,
    train: false,
  });
});

test("SITE_NOINDEX blocks the whole site without bot-specific directives", () => {
  expect(robotsText(readAIPolicy({}), sitemap, true)).toBe("User-agent: *\nDisallow: /\n");
  expect(staticHeaders(readAIPolicy({}), true)).toContain("X-Robots-Tag: noindex, nofollow");
});

test("static headers announce and type the external speculation rules", () => {
  const headers = staticHeaders(readAIPolicy({}));
  expect(headers).toContain(`  Speculation-Rules: "/speculationrules.json"`);
  expect(headers).toContain("/speculationrules.json\n  Content-Type: application/speculationrules+json\n");
});

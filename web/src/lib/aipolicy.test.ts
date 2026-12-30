import { expect, test } from "bun:test";
import { AI_CRAWLERS, contentSignal, entryAIPolicy, hasAIUsage, readAIPolicy, resolveAIPolicy, robotsText, safeHeaderPath, staticHeaders, tdmReservation } from "./aipolicy";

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

// Output of the environment-only policy before stored settings existed (main at
// c48663b2), byte for byte: with nothing stored the site must publish exactly this.
const beforeRobots =
  "User-agent: *\nAllow: /\nContent-Signal: search=yes, ai-input=yes, ai-train=no\n\nUser-agent: GPTBot\nDisallow: /\n\nUser-agent: ClaudeBot\nDisallow: /\n\nUser-agent: Google-Extended\nDisallow: /\n\nUser-agent: CCBot\nDisallow: /\n\nUser-agent: Applebot-Extended\nDisallow: /\n\nUser-agent: Bytespider\nDisallow: /\n\nUser-agent: Meta-ExternalAgent\nDisallow: /\n\nSitemap: https://example.com/sitemap-index.xml\n";
const beforeHeaders =
  '/*\n  Content-Signal: search=yes, ai-input=yes, ai-train=no\n  Speculation-Rules: "/speculationrules.json"\n\n/speculationrules.json\n  Content-Type: application/speculationrules+json\n\n/media/*.pdf\n  Content-Disposition: attachment\n';
const beforeHeadersNoindex =
  '/*\n  Content-Signal: search=yes, ai-input=yes, ai-train=no\n  Speculation-Rules: "/speculationrules.json"\n  X-Robots-Tag: noindex, nofollow\n\n/speculationrules.json\n  Content-Type: application/speculationrules+json\n\n/media/*.pdf\n  Content-Disposition: attachment\n';
const beforeTdmrep = '[\n  {\n    "location": "/",\n    "tdm-reservation": 1\n  }\n]';

for (const [name, stored] of [
  ["no agent settings", undefined],
  ["empty agent settings", {}],
  ["empty policy and crawler rules", { ai_policy: {}, ai_crawlers: {} }],
] as const) {
  test(`with ${name} and SITE_AI_TRAIN=no the published files match the output before stored settings`, () => {
    const policy = resolveAIPolicy(stored, { SITE_AI_TRAIN: "no" });
    expect(robotsText(policy, sitemap)).toBe(beforeRobots);
    expect(contentSignal(policy)).toBe("search=yes, ai-input=yes, ai-train=no");
    expect(JSON.stringify(tdmReservation(policy), null, 2)).toBe(beforeTdmrep);
    expect(staticHeaders(policy)).toBe(beforeHeaders);
    expect(staticHeaders(policy, true)).toBe(beforeHeadersNoindex);
  });
}

test("resolveAIPolicy prefers each stored value, then the environment, then the default", () => {
  const env = { SITE_AI_SEARCH: "no", SITE_AI_TRAIN: "no" };
  expect(resolveAIPolicy({ ai_policy: { ai_train: true } }, env)).toEqual({ search: false, input: true, train: true });
  expect(resolveAIPolicy({ ai_policy: { search: true, ai_input: false } }, env)).toEqual({ search: true, input: false, train: false });
  expect(resolveAIPolicy({ ai_policy: { ai_train: false } }, { SITE_AI_TRAIN: "yes" }).train).toBe(false);
  expect(resolveAIPolicy(undefined, {})).toEqual({ search: true, input: true, train: false });
});

test("stored training permission unblocks training crawlers and lifts the TDM reservation", () => {
  const policy = resolveAIPolicy({ ai_policy: { ai_train: true } }, { SITE_AI_TRAIN: "no" });
  const robots = robotsText(policy, sitemap);
  expect(robots).not.toContain("User-agent: GPTBot");
  expect(robots).toContain("Content-Signal: search=yes, ai-input=yes, ai-train=yes");
  expect(tdmReservation(policy)).toEqual([{ location: "/", "tdm-reservation": 0 }]);
});

test("a crawler rule overrides its purpose in robots.txt", () => {
  const policy = resolveAIPolicy({ ai_policy: { ai_train: true }, ai_crawlers: { GPTBot: "block" } }, {});
  const robots = robotsText(policy, sitemap);
  expect(robots).toContain("\nUser-agent: GPTBot\nDisallow: /\n");
  for (const crawler of AI_CRAWLERS) {
    if (crawler.userAgent !== "GPTBot") expect(robots).not.toContain(`User-agent: ${crawler.userAgent}\n`);
  }

  const allowed = robotsText(resolveAIPolicy({ ai_crawlers: { CCBot: "allow", "OAI-SearchBot": "block" } }, {}), sitemap);
  expect(allowed).not.toContain("User-agent: CCBot\n");
  expect(allowed).toContain("User-agent: GPTBot\nDisallow: /");
  expect(allowed).toContain("User-agent: OAI-SearchBot\nDisallow: /");
});

test("SITE_NOINDEX still blocks the whole site whatever is stored", () => {
  const policy = resolveAIPolicy({ ai_policy: { ai_train: true }, ai_crawlers: { GPTBot: "allow" } }, {});
  expect(robotsText(policy, sitemap, true)).toBe("User-agent: *\nDisallow: /\n");
  expect(staticHeaders(policy, true)).toContain("X-Robots-Tag: noindex, nofollow");
});

test("an entry's AI usage overrides the site value in either direction; absent inherits", () => {
  const site = { search: true, input: false, train: true, crawlers: { GPTBot: "block" as const } };
  expect(entryAIPolicy(site, undefined)).toEqual(site);
  expect(entryAIPolicy(site, {})).toEqual(site);
  expect(entryAIPolicy(site, { ai_train: false })).toEqual({ ...site, train: false });
  expect(entryAIPolicy(site, { ai_input: true, search: false })).toEqual({ ...site, input: true, search: false });
  expect(hasAIUsage(undefined)).toBe(false);
  expect(hasAIUsage({})).toBe(false);
  expect(hasAIUsage({ search: false })).toBe(true);
});

test("static headers add one exact block per page and skip any path that could match other pages", () => {
  const site = readAIPolicy({});
  const page = { ...site, train: false };
  const crafted = ["/*", "/en/*", "/en/:slug/", "/en/a b/", "/en/a/\n/*", "/en/../x/", "/en/./x/", "/en/x", "en/x/", "//x/", "/en/x.html", "/en/x/\r\n  Content-Signal: x"];
  const headers = staticHeaders(site, false, [{ path: "/en/kept/", policy: page }, ...crafted.map((path) => ({ path, policy: page }))]);
  expect(headers).toBe(`${staticHeaders(site)}\n/en/kept/\n  Content-Signal: search=yes, ai-input=yes, ai-train=no\n`);
  for (const path of crafted) expect(safeHeaderPath(path)).toBe(false);
  for (const path of ["/", "/index.md", "/en/a-b/", "/en/a-b.md", "/blog/x_1/"]) expect(safeHeaderPath(path)).toBe(true);
  // The front door decodes a block's path, so a raw `%` would name another file.
  expect(staticHeaders(site, false, [{ path: "/en/%2F/", policy: page }])).toBe(staticHeaders(site));
});

test("a separate static host is told to download PDFs, as the front door does", () => {
  expect(staticHeaders(readAIPolicy({}))).toContain("\n\n/media/*.pdf\n  Content-Disposition: attachment\n");
});

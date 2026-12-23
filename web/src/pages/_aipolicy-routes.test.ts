import { afterEach, beforeEach, describe, expect, spyOn, test } from "bun:test";
import { readAIPolicy, robotsText, tdmReservation } from "../lib/aipolicy";
import { surfaceOn } from "../lib/agentswitches";
import { resetLastStoredAIPolicy, siteSettings } from "../lib/cms";
import { robotsResponse } from "./robots.txt";
import { tdmrepResponse } from "./_tdmrep";

const site = new URL("https://example.test/");
const env = { SITE_AI_SEARCH: "yes", SITE_AI_INPUT: "no", SITE_AI_TRAIN: "no" };

let restore: () => void;
beforeEach(() => {
  // The outage cases must not inherit lastStoredPolicy, which is shared process-wide.
  // https://github.com/sillcms/sill/issues/696
  resetLastStoredAIPolicy();
  const fetch = spyOn(globalThis, "fetch");
  const warn = console.warn;
  const saved = Object.fromEntries(Object.keys(env).map((key) => [key, process.env[key]]));
  Object.assign(process.env, env);
  console.warn = () => {};
  restore = () => {
    fetch.mockRestore();
    console.warn = warn;
    for (const [key, value] of Object.entries(saved)) {
      if (value === undefined) delete process.env[key];
      else process.env[key] = value;
    }
  };
});
afterEach(() => {
  restore();
  resetLastStoredAIPolicy();
});

function settingsFetch(response: () => Response) {
  spyOn(globalThis, "fetch").mockImplementation(Object.assign(async () => response(), { preconnect: globalThis.fetch.preconnect }));
}

describe("AI policy routes when the settings fetch throws", () => {
  beforeEach(() =>
    settingsFetch(() => {
      throw new Error("connection refused");
    }),
  );

  test("robots.txt is the environment output byte for byte and is not cached", async () => {
    const response = await robotsResponse(site);
    expect(response.status).toBe(200);
    expect(await response.text()).toBe(robotsText(readAIPolicy(), new URL("sitemap-index.xml", site)));
    expect(response.headers.get("X-Cache-Tags")).toBeNull();
    expect(response.headers.get("Cache-Control")).toBe("no-store");
  });

  test("tdmrep.json is the environment output byte for byte and is not cached", async () => {
    const response = await tdmrepResponse();
    expect(response.status).toBe(200);
    expect(await response.text()).toBe(JSON.stringify(tdmReservation(readAIPolicy()), null, 2));
    expect(response.headers.get("X-Cache-Tags")).toBeNull();
  });
});

describe("AI policy routes with stored settings", () => {
  beforeEach(() =>
    settingsFetch(() => new Response(JSON.stringify({ data: { languages: {}, agent_settings: { ai_policy: { ai_train: true } } } }), { status: 200 })),
  );

  test("robots.txt and tdmrep.json carry the site cache tag", async () => {
    for (const response of [await robotsResponse(site), await tdmrepResponse()]) {
      expect(response.headers.get("X-Cache-Tags")).toBe("site");
      expect(response.headers.get("Cache-Control")).toBeNull();
    }
    expect(await (await robotsResponse(site)).text()).toContain("ai-train=yes");
  });
});

describe("robots.txt with a stored override", () => {
  test("the exported body is a non-empty stored file verbatim", async () => {
    const stored = "User-agent: *\nDisallow: /private/\n";
    settingsFetch(() => new Response(JSON.stringify({ data: { languages: {}, robots_txt: stored } }), { status: 200 }));

    const response = await robotsResponse(site);
    expect(response.status).toBe(200);
    expect(await response.text()).toBe(stored);
    expect(response.headers.get("X-Cache-Tags")).toBe("site");
  });

  test("a stored file wins over crawler rules", async () => {
    const stored = "User-agent: *\nAllow: /\n";
    settingsFetch(
      () =>
        new Response(JSON.stringify({ data: { languages: {}, robots_txt: stored, agent_settings: { ai_crawlers: { GPTBot: "block" } } } }), { status: 200 }),
    );

    const response = await robotsResponse(site);
    expect(await response.text()).toBe(stored);
  });

  test("SITE_NOINDEX wins over a stored file", async () => {
    const stored = "User-agent: *\nAllow: /\n";
    settingsFetch(() => new Response(JSON.stringify({ data: { languages: {}, robots_txt: stored } }), { status: 200 }));
    const previous = process.env.SITE_NOINDEX;
    process.env.SITE_NOINDEX = "1";
    try {
      const response = await robotsResponse(site);
      expect(await response.text()).toBe("User-agent: *\nDisallow: /\n");
    } finally {
      if (previous === undefined) delete process.env.SITE_NOINDEX;
      else process.env.SITE_NOINDEX = previous;
    }
  });
});

describe("robots.txt during a settings outage", () => {
  test("serves the last stored file, uncached, and drops it once it is cleared", async () => {
    const stored = "User-agent: *\nDisallow: /private/\n";
    const reply = (robots_txt?: string) => settingsFetch(() => new Response(JSON.stringify({ data: { languages: {}, robots_txt } }), { status: 200 }));
    const outage = () => settingsFetch(() => new Response("down", { status: 503 }));
    reply(stored);
    await robotsResponse(site);
    outage();
    const kept = await robotsResponse(site);
    expect(await kept.text()).toBe(stored);
    expect(kept.headers.get("Cache-Control")).toBe("no-store");
    reply();
    await robotsResponse(site);
    outage();
    expect(await (await robotsResponse(site)).text()).toContain("Content-Signal:");
  });
});

describe("agent settings the API cannot read", () => {
  const reply = (data: object) => settingsFetch(() => new Response(JSON.stringify({ data: { languages: {}, ...data } }), { status: 200 }));

  const reservedAll = "search=no, ai-input=no, ai-train=no";

  test("the site reserves every use, whatever it read before, and keeps the last switches", async () => {
    reply({ agent_settings: { ai_policy: { search: true, ai_input: true, ai_train: true }, ai_crawlers: { GPTBot: "allow" }, surfaces: { llms_txt: false } } });
    await robotsResponse(site);
    reply({ agent_settings_unreadable: true });
    const body = await (await robotsResponse(site)).text();
    expect(body).toContain(reservedAll);
    expect(body).toContain("User-agent: GPTBot\nDisallow: /");
    expect(surfaceOn(await siteSettings(), "llms_txt")).toBe(false);
  });

  test("a renderer that never read any reserves every use whatever the environment says", async () => {
    Object.assign(process.env, { SITE_AI_INPUT: "yes", SITE_AI_TRAIN: "yes" });
    reply({ agent_settings_unreadable: true });
    expect(await (await robotsResponse(site)).text()).toContain(reservedAll);
    expect(await (await tdmrepResponse()).json()).toEqual([{ location: "/", "tdm-reservation": 1 }]);
  });

  test("a readable answer that arrives after a newer unreadable one is still remembered", async () => {
    const pending: Array<(response: Response) => void> = [];
    spyOn(globalThis, "fetch").mockImplementation(
      Object.assign(() => new Promise<Response>((resolve) => pending.push(resolve)), { preconnect: globalThis.fetch.preconnect }),
    );
    const answer = (index: number, data: object) => pending[index]?.(Response.json({ data: { languages: {}, ...data } }));
    const older = siteSettings();
    const newer = siteSettings();
    answer(1, { agent_settings_unreadable: true });
    await newer;
    answer(0, { agent_settings: { ai_policy: { search: false }, surfaces: { llms_txt: false } } });
    await older;

    reply({ agent_settings_unreadable: true });
    expect(surfaceOn(await siteSettings(), "llms_txt")).toBe(false);
    expect(await (await robotsResponse(site)).text()).toContain("search=no");
  });
});

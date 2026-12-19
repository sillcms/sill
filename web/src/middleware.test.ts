import { afterEach, beforeEach, expect, mock, spyOn, test } from "bun:test";
import type { EntryAIUsage } from "./lib/aipolicy";

mock.module("astro:middleware", () => ({ defineMiddleware: <T>(fn: T) => fn }));
const { withSiteHeaders } = await import("./middleware");

const env = { SITE_AI_SEARCH: "yes", SITE_AI_INPUT: "yes", SITE_AI_TRAIN: "yes" };
const siteSignal = "search=yes, ai-input=yes, ai-train=yes";

let restore: () => void;
beforeEach(() => {
  const saved = Object.fromEntries(Object.keys(env).map((key) => [key, process.env[key]]));
  Object.assign(process.env, env);
  const fetch = spyOn(globalThis, "fetch").mockImplementation(
    Object.assign(async () => Response.json({ data: { languages: {}, agent_settings: { ai_policy: {} } } }), {
      preconnect: globalThis.fetch.preconnect,
    }),
  );
  restore = () => {
    fetch.mockRestore();
    for (const [key, value] of Object.entries(saved)) {
      if (value === undefined) delete process.env[key];
      else process.env[key] = value;
    }
  };
});
afterEach(() => restore());

// render stands in for the route: it sets locals.entryAIUsage as an entry page does.
async function signal(contentType: string, usage?: EntryAIUsage): Promise<string | null> {
  const locals: App.Locals = {};
  const next = async () => {
    if (usage) locals.entryAIUsage = usage;
    return new Response("body", { headers: { "content-type": contentType } });
  };
  return (await withSiteHeaders(locals, next)).headers.get("Content-Signal");
}

test("a page without seo.ai_usage sends the site value", async () => {
  expect(await signal("text/html; charset=utf-8")).toBe(siteSignal);
  expect(await signal("text/html; charset=utf-8", {})).toBe(siteSignal);
});

test("an entry's ai_train=false reaches its HTML page and its Markdown copy", async () => {
  expect(await signal("text/html; charset=utf-8", { ai_train: false })).toBe("search=yes, ai-input=yes, ai-train=no");
  expect(await signal("text/markdown; charset=utf-8", { ai_train: false })).toBe("search=yes, ai-input=yes, ai-train=no");
});

test("other responses get no Content-Signal", async () => {
  expect(await signal("application/json", { ai_train: false })).toBeNull();
});

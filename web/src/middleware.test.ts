import { afterEach, beforeEach, expect, mock, spyOn, test } from "bun:test";
import { readFileSync } from "node:fs";
import type { EntryAIUsage } from "./lib/aipolicy";
import type { Entry } from "./lib/cms";
import { markdownCopyResponse } from "./pages/[...path].md";

mock.module("astro:middleware", () => ({ defineMiddleware: <T>(fn: T) => fn }));
const { withSiteHeaders } = await import("./middleware");

const env = { SITE_AI_SEARCH: "yes", SITE_AI_INPUT: "yes", SITE_AI_TRAIN: "yes" };
const siteSignal = "search=yes, ai-input=yes, ai-train=yes";

let restore: () => void;
let served: Entry;
beforeEach(() => {
  const saved = Object.fromEntries(Object.keys(env).map((key) => [key, process.env[key]]));
  Object.assign(process.env, env);
  const fetch = spyOn(globalThis, "fetch").mockImplementation(
    Object.assign(
      async (input: string | URL | Request) => {
        const path = new URL(input instanceof Request ? input.url : input).pathname;
        if (path.endsWith("/languages")) return Response.json({ data: [{ code: "en", url_prefix: "", is_default: true, direction: "ltr" }] });
        if (path.includes("/entries/post/en/")) return Response.json({ data: served });
        return Response.json({ data: { languages: {}, agent_settings: { ai_policy: {} } } });
      },
      { preconnect: globalThis.fetch.preconnect },
    ),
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

function post(usage: EntryAIUsage): Entry {
  return {
    id: "p", type: "post", slug: "no-training", lang: "en", translation_group: "g", title: "No training", body: [],
    seo: { ai_usage: usage }, updated_at: "2026-12-01T00:00:00Z", published_at: "2026-12-01T00:00:00Z",
  };
}

// The real .md route runs inside the middleware; only its context is built here.
async function markdownSignal(usage: EntryAIUsage): Promise<string | null> {
  served = post(usage);
  const locals: App.Locals = {};
  const context = { locals, props: {}, request: new Request("https://example.test/blog/no-training.md"), site: new URL("https://example.test/") };
  const response = await withSiteHeaders(locals, () => markdownCopyResponse(context));
  expect(response.headers.get("content-type")).toContain("text/markdown");
  return response.headers.get("Content-Signal");
}

test("the .md route hands an overriding entry's ai_usage to the middleware", async () => {
  expect(await markdownSignal({ ai_train: false })).toBe("search=yes, ai-input=yes, ai-train=no");
  expect(await markdownSignal({})).toBe(siteSignal);
});

// The page route is an .astro file, which bun cannot render, so its assignment is read from source.
test("the page route hands the entry's ai_usage to the middleware", () => {
  const page = readFileSync(new URL("./pages/[...path].astro", import.meta.url), "utf8");
  expect(page).toContain("Astro.locals.entryAIUsage = entry.seo.ai_usage;");
});

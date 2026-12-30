import { afterEach, beforeEach, expect, spyOn, test } from "bun:test";
import { readAIPolicy, staticHeaders } from "../lib/aipolicy";
import { builtinContentModel, type Entry, type Language } from "../lib/cms";
import { headersResponse } from "./_headers";

const env = { SITE_AI_SEARCH: "yes", SITE_AI_INPUT: "yes", SITE_AI_TRAIN: "yes" };
const langs: Language[] = [{ code: "en", url_prefix: "en", is_default: true, direction: "ltr" }];

function entry(slug: string, seo: Entry["seo"]): Entry {
  return { id: slug, type: "post", slug, lang: "en", translation_group: slug, title: slug, body: [], seo, updated_at: "2026-12-01T00:00:00Z", published_at: "2026-12-01T00:00:00Z" };
}

let restore: () => void;
let served: Entry[] = [];
let servedLangs: Language[] = langs;
let servedSettings: object = { languages: {} };
beforeEach(() => {
  servedLangs = langs;
  servedSettings = { languages: {} };
  const saved = Object.fromEntries(Object.keys(env).map((key) => [key, process.env[key]]));
  Object.assign(process.env, env);
  const fetch = spyOn(globalThis, "fetch").mockImplementation(
    Object.assign(
      async (input: string | URL | Request) => {
        const url = new URL(input instanceof Request ? input.url : input);
        if (url.pathname.endsWith("/content-model")) return Response.json({ data: builtinContentModel });
        if (url.pathname.endsWith("/languages")) return Response.json({ data: servedLangs });
        if (url.pathname.endsWith("/settings")) return Response.json({ data: servedSettings });
        if (url.pathname.endsWith("/entries")) return Response.json({ data: served, next_cursor: null, counts: { en: served.length } });
        return new Response("not found", { status: 404 });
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

async function headersFile(): Promise<string> {
  return (await headersResponse()).text();
}

test("entries without seo.ai_usage leave _headers byte for byte as before", async () => {
  served = [entry("plain", {}), entry("empty", { ai_usage: {} })];
  expect(await headersFile()).toBe(staticHeaders(readAIPolicy(env)));
  expect(await headersFile()).toBe(
    '/*\n  Content-Signal: search=yes, ai-input=yes, ai-train=yes\n  Speculation-Rules: "/speculationrules.json"\n\n/speculationrules.json\n  Content-Type: application/speculationrules+json\n\n/media/*.pdf\n  Content-Disposition: attachment\n',
  );
});

test("an entry with ai_train=false gets exact blocks for its page and its Markdown copy", async () => {
  served = [entry("plain", {}), entry("no-training", { ai_usage: { ai_train: false } })];
  const file = await headersFile();
  const blocks = file.split("\n\n");
  expect(blocks[0]).toContain("Content-Signal: search=yes, ai-input=yes, ai-train=yes");
  expect(blocks.slice(3)).toEqual([
    "/blog/no-training/\n  Content-Signal: search=yes, ai-input=yes, ai-train=no",
    "/blog/no-training.md\n  Content-Signal: search=yes, ai-input=yes, ai-train=no\n",
  ]);
  expect(file).not.toContain("plain");
});

test("a page with an address in another script gets its blocks, percent-encoded as the site spells it", async () => {
  served = [entry("ללא-אימון", { ai_usage: { ai_train: false } }), entry("café", { ai_usage: { ai_train: false } })];
  const signal = "Content-Signal: search=yes, ai-input=yes, ai-train=no";
  const hebrew = "/blog/%D7%9C%D7%9C%D7%90-%D7%90%D7%99%D7%9E%D7%95%D7%9F";
  expect((await headersFile()).split("\n\n").slice(3)).toEqual([
    `${hebrew}/\n  ${signal}`,
    `${hebrew}.md\n  ${signal}`,
    `/blog/caf%C3%A9/\n  ${signal}`,
    `/blog/caf%C3%A9.md\n  ${signal}\n`,
  ]);
});

test("a page a language shows by fallback gets the entry's block, as server mode applies it", async () => {
  servedLangs = [...langs, { code: "de", url_prefix: "de", is_default: false, direction: "ltr" }];
  servedSettings = { languages: {}, language_fallback: { post: "default" } };
  served = [entry("no-training", { ai_usage: { ai_train: false } })];
  const file = await headersFile();
  const signal = "Content-Signal: search=yes, ai-input=yes, ai-train=no";
  expect(file).toContain(`/blog/no-training/\n  ${signal}`);
  expect(file).toContain(`/de/blog/no-training/\n  ${signal}`);
  // Static mode builds no Markdown copy for the fallback page, so it gets no block.
  expect(file).not.toContain("/de/blog/no-training.md");
});

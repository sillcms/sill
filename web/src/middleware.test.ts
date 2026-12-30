import { afterAll, afterEach, beforeAll, beforeEach, expect, mock, spyOn, test } from "bun:test";
import { getViteConfig } from "astro/config";
import { experimental_AstroContainer } from "astro/container";
import type { AstroComponentFactory } from "astro/runtime/server/index.js";
import { createServer, type ViteDevServer } from "vite";
import type { EntryAIUsage } from "./lib/aipolicy";
import { builtinContentModel, type Entry, type PublicCommentsSettings } from "./lib/cms";
import { markdownCopyResponse } from "./pages/[...path].md";
import { astroDevServerReady } from "../test/astro-dev-server";

mock.module("astro:middleware", () => ({ defineMiddleware: <T>(fn: T) => fn }));
mock.module("astro:assets", () => ({
  getImage: async (options: { width?: number; version?: string }) => ({
    src: `/_image/?w=${options.width ?? 0}&f=png${options.version ? `&v=${options.version}` : ""}`,
    srcSet: { values: [], attribute: "" },
    attributes: {},
  }),
}));
const { withSiteHeaders } = await import("./middleware");


test("a finished HTML page carries only the site icon's links and its media tag", async () => {
  iconSettings = {
    site_icon: {
      url: "/media/2026/12/0b6f8a4e-6d1c-4c8e-9a51-3f2a1d7c9e10.png",
      width: 512,
      height: 512,
      version: "0123abcd",
    },
  };
  const page = `<!doctype html><html><head><link href="/theme.ico" rel="shortcut icon"><link sizes="180x180" href="/apple.png" rel="apple-touch-icon"><link rel=icon href="/plain.ico"><link rel="stylesheet" href="/site.css"></head><body>Page<link rel="icon" href="/body.ico"></body></html>`;
  const response = await withSiteHeaders({}, async () => new Response(page, { headers: { "content-type": "text/html; charset=utf-8", "content-length": "1", etag: '"page"', "x-cache-tags": "site" } }));
  const html = await response.text();
  for (const unwanted of ["/theme.ico", "/apple.png", "/plain.ico"]) expect(html).not.toContain(unwanted);
  expect(html).toContain(`<link rel="icon" type="image/png" sizes="32x32" href="/_image/?w=32&amp;f=png&amp;v=0123abcd">`);
  expect(html).toContain(`<link rel="apple-touch-icon" type="image/png" sizes="180x180" href="/_image/?w=180&amp;f=png&amp;v=0123abcd">`);
  expect(html).toContain(`<link rel="stylesheet" href="/site.css">`);
  expect(html).toContain(`<link rel="icon" href="/body.ico">`);
  expect(response.headers.get("X-Cache-Tags")?.split(",").map((tag) => tag.trim())).toContain("media:0b6f8a4e-6d1c-4c8e-9a51-3f2a1d7c9e10");
  expect(response.headers.get("content-length")).toBeNull();
  expect(response.headers.get("etag")).toBeNull();
});

test("every response names the renderer build, so the front door can drop pages of an older one", async () => {
  for (const contentType of ["text/html; charset=utf-8", "text/markdown; charset=utf-8", "application/rss+xml"]) {
    const response = await withSiteHeaders({}, async () => new Response("body", { headers: { "content-type": contentType } }));
    expect(response.headers.get("X-Sill-Build")).toMatch(/^[0-9a-f]{16}$/);
  }
});

const env = { SITE_AI_SEARCH: "yes", SITE_AI_INPUT: "yes", SITE_AI_TRAIN: "yes" };
const siteSignal = "search=yes, ai-input=yes, ai-train=yes";

let restore: () => void;
let served: Entry;
let commentsAnswer: () => Response;
let publicComments: PublicCommentsSettings | undefined;
let iconSettings: object | undefined;
beforeEach(() => {
  commentsAnswer = () => Response.json({ data: [], more: false });
  publicComments = undefined;
  iconSettings = undefined;
  const saved = Object.fromEntries(Object.keys(env).map((key) => [key, process.env[key]]));
  Object.assign(process.env, env);
  const fetch = spyOn(globalThis, "fetch").mockImplementation(
    Object.assign(
      async (input: string | URL | Request) => {
        const path = new URL(input instanceof Request ? input.url : input).pathname;
        if (path.endsWith("/content-model")) return Response.json({ data: builtinContentModel });
        if (path.endsWith("/languages")) return Response.json({ data: [{ code: "en", url_prefix: "", is_default: true, direction: "ltr" }] });
        if (path.includes("/entries/post/en/")) return Response.json({ data: served });
        if (path.includes("/comments/")) return commentsAnswer();
        return Response.json({
          data: {
            languages: {},
            agent_settings: { ai_policy: {} },
            ...(publicComments ? { comments: publicComments } : {}),
            ...(iconSettings ?? {}),
          },
        });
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
    id: "00000000-0000-4000-8000-000000000001", type: "post", slug: "no-training", lang: "en", translation_group: "g", title: "No training", body: [],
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

// The real .astro route renders through Astro's container, loaded by a Vite dev server
// because bun cannot compile .astro files itself.
let vite: ViteDevServer | undefined;
let pageRoute: AstroComponentFactory;
let container: experimental_AstroContainer;
beforeAll(async () => {
  const config = await getViteConfig({ appType: "custom", logLevel: "silent", server: { middlewareMode: true, hmr: false } })({ command: "serve", mode: "test" });
  vite = await createServer(config);
  await astroDevServerReady(vite);
  const route = await vite.ssrLoadModule("/src/pages/[...path].astro");
  if (!isComponent(route.default)) throw new Error("the page route has no default component");
  pageRoute = route.default;
  container = await experimental_AstroContainer.create({ astroConfig: { site: "https://example.test" } });
});
afterAll(() => vite?.close());

function isComponent(value: unknown): value is AstroComponentFactory {
  return typeof value === "function";
}

async function renderPage(usage: EntryAIUsage): Promise<Response> {
  served = post(usage);
  const locals: App.Locals = {};
  const request = new Request("https://example.test/blog/no-training/");
  const response = await withSiteHeaders(locals, () => container.renderToResponse(pageRoute, { request, params: { path: "blog/no-training" }, locals }));
  expect(response.status).toBe(200);
  expect(response.headers.get("content-type")).toContain("text/html");
  return response;
}

async function pageSignal(usage: EntryAIUsage): Promise<string | null> {
  return (await renderPage(usage)).headers.get("Content-Signal");
}


test("an entry page carries its comment tag and renders approved comments", async () => {
  commentsAnswer = () =>
    Response.json({
      data: [{ id: "00000000-0000-4000-8000-000000000010", name: "A reader", body: "Visible words", created_at: "2026-01-01T10:00:00Z" }],
      more: false,
    });
  const response = await renderPage({});
  const tags = response.headers.get("X-Cache-Tags")?.split(",").map((tag) => tag.trim()) ?? [];
  expect(tags).toContain("comments:00000000-0000-4000-8000-000000000001");
  // Closing the entry purges entry:<id>; switching comments on or off purges site.
  expect(tags).toContain("entry:00000000-0000-4000-8000-000000000001");
  expect(tags).toContain("site");
  expect(await response.text()).toContain("Visible words");
  // Moderation changes the page without a new updated_at, so the date can't vouch for a copy.
  expect(response.headers.get("Last-Modified")).toBeNull();
});

test("an entry page that links the comment form stays cacheable and carries no form token", async () => {
  publicComments = { enabled: true, types: ["post"] };
  const response = await renderPage({});
  const html = await response.text();
  expect(html).toContain('<a rel="nofollow" href="/_comments/00000000-0000-4000-8000-000000000001/new">Leave a comment</a>');
  expect(html).not.toContain('name="token"');
  expect(response.headers.get("Cache-Control")).toBeNull();
  expect(response.headers.get("X-Cache-Tags")).toContain("comments:00000000-0000-4000-8000-000000000001");
});

test("an entry page without comments sends when the entry last changed", async () => {
  expect((await renderPage({})).headers.get("Last-Modified")).not.toBeNull();
});

test("a failed comments read renders the page but is not cacheable as an empty list", async () => {
  commentsAnswer = () => Response.json({ error: "busy" }, { status: 500 });
  const response = await renderPage({});
  expect(response.headers.get("Cache-Control")).toBe("no-store");
  expect(await response.text()).not.toContain("entry-comments");
});

test("the markdown copy has neither the comments nor their tag", async () => {
  commentsAnswer = () =>
    Response.json({
      data: [{ id: "00000000-0000-4000-8000-000000000010", name: "A reader", body: "Only on HTML", created_at: "2026-01-01T10:00:00Z" }],
      more: false,
    });
  served = post({});
  const context = { locals: {}, props: {}, request: new Request("https://example.test/blog/no-training.md"), site: new URL("https://example.test/") };
  const response = await markdownCopyResponse(context);
  expect(response.headers.get("X-Cache-Tags")?.split(",").map((tag) => tag.trim()) ?? []).not.toContain("comments:00000000-0000-4000-8000-000000000001");
  expect(await response.text()).not.toContain("Only on HTML");
});

test("the page route hands the entry's ai_usage to the middleware", async () => {
  expect(await pageSignal({ ai_train: false })).toBe("search=yes, ai-input=yes, ai-train=no");
  expect(await pageSignal({})).toBe(siteSignal);
});

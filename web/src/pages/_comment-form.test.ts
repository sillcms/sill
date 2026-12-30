import { afterAll, afterEach, beforeAll, beforeEach, expect, spyOn, test } from "bun:test";
import { getViteConfig } from "astro/config";
import { experimental_AstroContainer } from "astro/container";
import type { AstroComponentFactory } from "astro/runtime/server/index.js";
import { createServer, type ViteDevServer } from "vite";
import { astroDevServerReady } from "../../test/astro-dev-server";

const entryID = "00000000-0000-4000-8000-000000000001";
const parentID = "00000000-0000-4000-8000-000000000010";
const siteKey = "test site key";
const target = {
  entry_id: entryID,
  lang: "en",
  title: "A post",
  path: "/blog/post/",
  token: "token-one",
  parent: { id: parentID, name: "First reader", body: "The approved comment", created_at: "2026-01-01T10:00:00Z" },
};

let vite: ViteDevServer | undefined;
let container: experimental_AstroContainer;
let formRoute: AstroComponentFactory;
let sentRoute: AstroComponentFactory;
let restore: () => void;
let formAnswer: () => Response;
let submitAnswer: () => Response;
let submitted: string[];
let formReads: string[];

function json(data: unknown, status = 200): Response {
  return Response.json(data, { status });
}

function isComponent(value: unknown): value is AstroComponentFactory {
  return typeof value === "function";
}

beforeAll(async () => {
  const config = await getViteConfig({ appType: "custom", logLevel: "silent", server: { middlewareMode: true, hmr: false } })({ command: "serve", mode: "test" });
  vite = await createServer(config);
  await astroDevServerReady(vite);
  const form = await vite.ssrLoadModule("/src/pages/_comment-form.astro");
  const sent = await vite.ssrLoadModule("/src/pages/_comment-sent.astro");
  if (!isComponent(form.default) || !isComponent(sent.default)) throw new Error("comment routes have no default component");
  formRoute = form.default;
  sentRoute = sent.default;
  container = await experimental_AstroContainer.create({ astroConfig: { site: "https://site.example" } });
});
afterAll(() => vite?.close());

beforeEach(() => {
  submitted = [];
  formReads = [];
  formAnswer = () => json({ data: target });
  submitAnswer = () => json({ data: { sent: true } });
  const fetcher = spyOn(globalThis, "fetch").mockImplementation(
    Object.assign(
      async (input: string | URL | Request, init?: RequestInit) => {
        const url = new URL(input instanceof Request ? input.url : input);
        const path = url.pathname;
        if (path === `/api/internal/comments/form/${entryID}`) {
          formReads.push(url.searchParams.get("reply_to") ?? "");
          const key = input instanceof Request ? input.headers.get("x-sill-site-key") : new Headers(init?.headers).get("x-sill-site-key");
          return key === siteKey ? formAnswer() : json({ error: "not found" }, 404);
        }
        if (path === `/api/internal/comments/submit/${entryID}`) {
          submitted.push(typeof init?.body === "string" ? init.body : "");
          return submitAnswer();
        }
        if (path.endsWith("/languages")) return json({ data: [{ code: "en", url_prefix: "", is_default: true, direction: "ltr" }] });
        if (path.endsWith("/settings")) return json({ data: { languages: {}, comments: { enabled: true, types: ["post"] }, agent_settings: { ai_policy: {} } } });
        if (path.includes("/menus/")) return json({ error: "not found" }, 404);
        if (path.includes("/globals/")) return json({ data: {} });
        throw new Error(`unexpected fetch ${url.pathname}`);
      },
      { preconnect: globalThis.fetch.preconnect },
    ),
  );
  restore = () => fetcher.mockRestore();
});
afterEach(() => restore());

function render(component: AstroComponentFactory, request: Request): Promise<Response> {
  return container.renderToResponse(component, { request, params: { entry: entryID } });
}

function getForm(path = `/_comments/${entryID}/new?reply_to=${parentID}`): Promise<Response> {
  return render(formRoute, new Request(`https://site.example${path}`, { headers: { "x-sill-site-key": siteKey } }));
}

function postForm(body: string): Promise<Response> {
  return render(
    formRoute,
    new Request(`https://site.example/_comments/${entryID}/new?reply_to=${parentID}`, {
      method: "POST",
      headers: { "content-type": "application/x-www-form-urlencoded", "x-sill-site-key": siteKey },
      body,
    }),
  );
}

test("the form renders in the site shell with a token, the replied comment and no-store headers", async () => {
  const response = await getForm();
  expect(response.status).toBe(200);
  expect(response.headers.get("cache-control")).toBe("no-store");
  expect(response.headers.get("x-robots-tag")).toContain("noindex");
  const html = await response.text();
  expect(html).toContain('name="token" value="token-one"');
  expect(html).toContain('action="/_comments/00000000-0000-4000-8000-000000000001/new?reply_to=00000000-0000-4000-8000-000000000010"');
  expect(html).toContain("The approved comment");
  expect(html).toContain('name="website"');
  expect(html).toMatch(/<div class="comment-form-trap" aria-hidden="true">/);
  expect(html).toContain('lang="en"');
  expect(formReads).toEqual([parentID]);
});

test("a good POST forwards the browser body unchanged and sends the visitor to the same thank-you page", async () => {
  const body = "token=token-one&name=A+visitor&email=person%40example.com&body=One+%25+line&website=";
  const response = await postForm(body);
  expect(response.status).toBe(303);
  expect(response.headers.get("location")).toBe(`/_comments/${entryID}/sent`);
  expect(submitted).toEqual([body]);
});

test("a validation refusal renders the typed fields with a field error, aria wiring and status 422", async () => {
  submitAnswer = () => json({ detail: "name must be 1 to 80 characters", errors: [{ field: "name", message: "name must be 1 to 80 characters" }] }, 422);
  formAnswer = () => json({ data: { ...target, token: "token-two" } });
  const body = "token=token-one&name=&email=person%40example.com&body=Typed+text&website=";
  const response = await postForm(body);
  expect(response.status).toBe(422);
  const html = await response.text();
  expect(html).toContain('value="person@example.com"');
  expect(html).toContain("Typed text");
  expect(html).toContain('id="comment-name-error"');
  expect(html).toContain('aria-describedby="comment-name-error"');
  expect(html).toContain('aria-invalid="true"');
  expect(html).toContain('name="token" value="token-one"');
  expect(html).toContain("Name must be 1 to 80 characters");
  expect(html).toContain("There is a problem");
});

test("an old form comes back with the successor the API signed for it", async () => {
  submitAnswer = () => json({ detail: "the comment form token is old or changed", code: "comment_form_token", token: "token-renewed" }, 409);
  const html = await (await postForm("token=old&name=A+visitor&email=person%40example.com&body=Still+here&website=")).text();
  expect(html).toContain('name="token" value="token-renewed"');
});

test("a busy entry gives the form back with its text and token", async () => {
  submitAnswer = () => json({ detail: "The site is busy.", code: "conflict" }, 409);
  const response = await postForm("token=token-kept&name=A+visitor&email=person%40example.com&body=Still+here&website=");
  expect(response.status).toBe(422);
  const html = await response.text();
  expect(html).toContain("The site is busy.");
  expect(html).toContain("Still here");
  expect(html).toContain('name="token" value="token-kept"');
});

test("the browser lets every text through that the API accepts, emoji included", async () => {
  const html = await (await getForm()).text();
  expect(html).toMatch(/<input id="comment-name"[^>]* maxlength="160"/);
  expect(html).toMatch(/<textarea id="comment-body"[^>]* maxlength="10000"/);
});

test("an old or changed token stores nothing more and re-renders the text with a fresh token", async () => {
  submitAnswer = () => json({ detail: "the comment form token is old or changed", code: "comment_form_token" }, 409);
  formAnswer = () => json({ data: { ...target, token: "token-fresh" } });
  const response = await postForm("token=old&name=A+visitor&email=person%40example.com&body=Still+here&website=");
  expect(response.status).toBe(422);
  expect(submitted).toHaveLength(1);
  const html = await response.text();
  expect(html).toContain("Still here");
  expect(html).toContain('value="token-fresh"');
  expect(html).toContain("The form was open too long or changed");
});

test("a closed or disabled form is 404 on read and send, without a renderer fallback form", async () => {
  formAnswer = () => json({ error: "not found" }, 404);
  const read = await getForm();
  expect(read.status).toBe(404);
  expect(await read.text()).not.toContain("<form");

  submitAnswer = () => json({ error: "not found" }, 404);
  const sent = await postForm("token=token-one&name=A+visitor&email=person%40example.com&body=Text&website=");
  expect(sent.status).toBe(404);
  expect(await sent.text()).not.toContain("<form");
});

test("a comment sent just before the entry closed still gets its thank-you page", async () => {
  formAnswer = () => json({ error: "not found" }, 404);
  const response = await render(sentRoute, new Request(`https://site.example/_comments/${entryID}/sent`, { headers: { "x-sill-site-key": siteKey } }));
  expect(response.status).toBe(200);
  expect(await response.text()).toContain("<h1>Thank you</h1>");
});

test("the thank-you page uses the site shell and never says whether the comment was spam", async () => {
  const response = await render(sentRoute, new Request(`https://site.example/_comments/${entryID}/sent`, { headers: { "x-sill-site-key": siteKey } }));
  expect(response.status).toBe(200);
  expect(response.headers.get("cache-control")).toBe("no-store");
  const html = await response.text();
  expect(html).toContain("<h1>Thank you</h1>");
  expect(html).toContain("A moderator reads every comment");
  expect(html).not.toContain("spam");
});

test("the form and thank-you pages link back to the entry at SITE_URL", async () => {
  const savedInteractive = process.env.PUBLIC_INTERACTIVE_ORIGIN;
  const savedSite = process.env.SITE_URL;
  process.env.PUBLIC_INTERACTIVE_ORIGIN = "https://forms.example";
  process.env.SITE_URL = "https://site.example";
  try {
    const form = await (await getForm()).text();
    expect(form).toContain('<a href="https://site.example/blog/post/">A post</a>');
    const sent = await render(sentRoute, new Request(`https://forms.example/_comments/${entryID}/sent`, { headers: { "x-sill-site-key": siteKey } }));
    const thanks = await sent.text();
    expect(thanks).toContain('<a href="https://site.example/blog/post/">Back to A post</a>');
    expect(thanks).not.toContain("https://forms.example/blog/post/");
  } finally {
    if (savedInteractive === undefined) delete process.env.PUBLIC_INTERACTIVE_ORIGIN;
    else process.env.PUBLIC_INTERACTIVE_ORIGIN = savedInteractive;
    if (savedSite === undefined) delete process.env.SITE_URL;
    else process.env.SITE_URL = savedSite;
  }
});

import { afterEach, expect, spyOn, test } from "bun:test";
import { builtinContentModel } from "../lib/cms";
import { markdownCopyResponse } from "./[...path].md";

let restoreFetch: (() => void) | undefined;

afterEach(() => {
  restoreFetch?.();
  restoreFetch = undefined;
});

// "e" with a combining accent: another spelling of "é".
const askFor = (path: string) => {
  const spy = spyOn(globalThis, "fetch").mockImplementation(
    Object.assign(
      async (input: string | URL | Request) => {
        const asked = new URL(input instanceof Request ? input.url : input).pathname;
        if (asked.endsWith("/content-model")) return Response.json({ data: builtinContentModel });
        if (asked.endsWith("/languages")) return Response.json({ data: [{ code: "en", url_prefix: "", is_default: true, direction: "ltr" }] });
        return Response.json({ data: { languages: {}, agent_settings: {} } });
      },
      { preconnect: globalThis.fetch.preconnect },
    ),
  );
  restoreFetch = () => spy.mockRestore();
  return markdownCopyResponse({ locals: {}, props: {}, request: new Request(`https://example.test${path}`), site: new URL("https://example.test/") });
};

test("a Markdown copy at another spelling redirects to its canonical mirror", async () => {
  const response = await askFor("/blog/cafe\u0301.md");
  expect(response.status).toBe(301);
  expect(response.headers.get("Location")).toBe("/blog/caf%C3%A9.md");
});

test("a term has no Markdown copy, so another spelling of it does not redirect", async () => {
  expect((await askFor("/tag/cafe\u0301.md")).status).toBe(404);
});

// A tagged 301 is stored by the page cache, and anyone can spell an address a
// new way, whether or not the page exists.
test("a spelling redirect carries no cache tags, so the page cache does not store it", async () => {
  expect((await askFor("/blog/No-Such-Page.md")).headers.get("X-Cache-Tags")).toBeNull();
});

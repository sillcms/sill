import { afterEach, expect, spyOn, test } from "bun:test";
import { builtinContentModel } from "../lib/cms";
import { markdownCopyResponse } from "./[...path].md";

let restoreFetch: (() => void) | undefined;

afterEach(() => {
  restoreFetch?.();
  restoreFetch = undefined;
});

test("a Markdown copy at another spelling redirects to its canonical mirror", async () => {
  const spy = spyOn(globalThis, "fetch").mockImplementation(
    Object.assign(
      async (input: string | URL | Request) => {
        const path = new URL(input instanceof Request ? input.url : input).pathname;
        if (path.endsWith("/content-model")) return Response.json({ data: builtinContentModel });
        if (path.endsWith("/languages")) return Response.json({ data: [{ code: "en", url_prefix: "", is_default: true, direction: "ltr" }] });
        return Response.json({ data: { languages: {}, agent_settings: {} } });
      },
      { preconnect: globalThis.fetch.preconnect },
    ),
  );
  restoreFetch = () => spy.mockRestore();
  const response = await markdownCopyResponse({
    locals: {},
    props: {},
    request: new Request("https://example.test/blog/café.md"),
    site: new URL("https://example.test/"),
  });
  expect(response.status).toBe(301);
  expect(response.headers.get("Location")).toBe("/blog/caf%C3%A9.md");
});

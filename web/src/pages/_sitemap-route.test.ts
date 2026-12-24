import { afterEach, expect, mock, spyOn, test } from "bun:test";
import { builtinContentModel } from "../lib/cms";
import { languageSitemapResponse } from "./sitemap-[lang].xml";

afterEach(() => mock.restore());

function serve() {
  const paths: string[] = [];
  spyOn(globalThis, "fetch").mockImplementation(
    Object.assign(
      async (input: string | URL | Request) => {
        const path = new URL(input instanceof Request ? input.url : input).pathname.replace("/api/public/v1", "");
        paths.push(path);
        if (path === "/content-model") return Response.json({ data: builtinContentModel });
        if (path === "/languages") return Response.json({ data: [{ code: "en", url_prefix: "", is_default: true, direction: "ltr" }] });
        if (path === "/settings") return Response.json({ data: {} });
        return Response.json({ data: [], next_cursor: null, counts: {} });
      },
      { preconnect: globalThis.fetch.preconnect },
    ),
  );
  return paths;
}

test("a sitemap for an unknown language answers 404 without reading entries or terms", async () => {
  const paths = serve();
  const response = await languageSitemapResponse({ params: { lang: "zz" }, props: {}, site: new URL("https://example.test/") });
  expect(response.status).toBe(404);
  expect(paths).toEqual(["/languages"]);
});

test("a sitemap for an active language still reads the entries", async () => {
  const paths = serve();
  const response = await languageSitemapResponse({ params: { lang: "en" }, props: {}, site: new URL("https://example.test/") });
  expect(response.status).toBe(200);
  expect(paths).toContain("/entries");
});

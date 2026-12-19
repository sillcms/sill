import { expect, test } from "bun:test";
import type { Entry, Language } from "./cms";
import { jsonLdGraph, jsonLdHtml } from "./jsonld";

const langs: Language[] = [{ code: "en", url_prefix: "", is_default: true, direction: "ltr" }];
const entry: Entry = {
  id: "entry-1",
  type: "post",
  slug: "hello",
  lang: "en",
  translation_group: "group-1",
  title: "Hello",
  body: [],
  seo: { title: "Hello agents", og_image: "/hello.jpg" },
  published_at: "2026-01-01T00:00:00Z",
  updated_at: "2026-01-02T00:00:00Z",
};

test("jsonLdGraph builds one connected graph for a post", () => {
  const result = jsonLdGraph({
    entry,
    langs,
    site: "https://example.test",
    canonical: "https://example.test/blog/hello/",
    siteName: "Example Site",
    logoUrl: "/logo.svg",
  });

  expect(result["@graph"].map((node) => node["@type"])).toEqual([
    "WebSite",
    "Organization",
    "BlogPosting",
    "BreadcrumbList",
  ]);
  expect(result["@graph"][0]).toMatchObject({ inLanguage: "en" });
  expect(result["@graph"][1]).toMatchObject({ name: "Example Site", logo: "https://example.test/logo.svg" });
  expect(result["@graph"][2]).toMatchObject({
    author: { name: "Example Site" },
    image: "https://example.test/hello.jpg",
    mainEntityOfPage: { "@id": "https://example.test/blog/hello/" },
    datePublished: entry.published_at,
    dateModified: entry.updated_at,
  });
  expect(result["@graph"][3]).toMatchObject({ itemListElement: [{ position: 1 }, { position: 2 }, { position: 3 }] });
});

test("jsonLdGraph omits optional logo and image", () => {
  const result = jsonLdGraph({
    entry: { ...entry, type: "page", slug: "about", seo: {} },
    langs,
    site: "https://example.test",
    canonical: "https://example.test/about/",
    siteName: "Example Site",
  });
  expect(result["@graph"][1]).not.toHaveProperty("logo");
  expect(result["@graph"][2]).not.toHaveProperty("image");
  expect(result["@graph"][3]).toMatchObject({ itemListElement: [{ position: 1 }, { position: 2 }] });
});

test("jsonLdGraph skips an image or logo URL that does not parse", () => {
  const result = jsonLdGraph({
    entry: { ...entry, seo: { og_image: "http://" } },
    langs,
    site: "https://example.test",
    canonical: "https://example.test/blog/hello-agents/",
    siteName: "Example Site",
    logoUrl: "https://[bad",
  });
  expect(result["@graph"][1]).not.toHaveProperty("logo");
  expect(result["@graph"][2]).not.toHaveProperty("image");
});

test("jsonLdHtml prevents a title from closing the script element", () => {
  expect(jsonLdHtml({ title: "</script>" })).toBe('{"title":"\\u003c/script>"}');
});

function graphWith(json_ld: { organization?: boolean; website?: boolean; article?: boolean; breadcrumbs?: boolean }) {
  return jsonLdGraph({
    entry,
    langs,
    settings: { languages: {}, agent_settings: { json_ld } },
    site: "https://example.test",
    canonical: "https://example.test/blog/hello/",
    siteName: "Example Site",
  });
}

test("a switched-off JSON-LD type is left out of the graph", () => {
  expect(graphWith({ breadcrumbs: false })["@graph"].map((node) => node["@type"])).toEqual(["WebSite", "Organization", "BlogPosting"]);
  expect(graphWith({ website: false, article: false })["@graph"].map((node) => node["@type"])).toEqual(["Organization", "BreadcrumbList"]);
});

test("with Organization off nothing refers to it", () => {
  const graph = graphWith({ organization: false });
  expect(graph["@graph"].map((node) => node["@type"])).toEqual(["WebSite", "BlogPosting", "BreadcrumbList"]);
  const ids = new Set(graph["@graph"].map((node) => node["@id"]));
  const json = JSON.stringify(graph);
  expect(json).not.toContain("#organization");
  for (const [, id] of json.matchAll(/"@id":"([^"]+#[^"]+)"/g)) expect(ids.has(id ?? "")).toBe(true);
});

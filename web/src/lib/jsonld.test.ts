import { expect, test } from "bun:test";
import { modelWithEvent } from "../../test/content-model";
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


test("a static export writes an API media image in JSON-LD on the site origin", () => {
  const before = process.env.STATIC_MEDIA_COPIED;
  process.env.STATIC_MEDIA_COPIED = "1";
  try {
    const result = jsonLdGraph({
      entry: { ...entry, seo: { og_image: "http://localhost:4321/media/hello.jpg" } },
      langs,
      site: "https://example.test",
      canonical: "https://example.test/blog/hello/",
      siteName: "Example Site",
    });
    expect(result["@graph"][2]).toMatchObject({ image: "https://example.test/media/hello.jpg" });
  } finally {
    if (before === undefined) delete process.env.STATIC_MEDIA_COPIED;
    else process.env.STATIC_MEDIA_COPIED = before;
  }
});

test("a static export writes an API media logo in JSON-LD on the site origin", () => {
  const before = process.env.STATIC_MEDIA_COPIED;
  process.env.STATIC_MEDIA_COPIED = "1";
  try {
    const result = jsonLdGraph({
      entry,
      langs,
      site: "https://example.test",
      canonical: "https://example.test/blog/hello/",
      siteName: "Example Site",
      logoUrl: "http://localhost:8795/media/logo.png",
    });
    expect(result["@graph"][1]).toMatchObject({ logo: "https://example.test/media/logo.png" });
  } finally {
    if (before === undefined) delete process.env.STATIC_MEDIA_COPIED;
    else process.env.STATIC_MEDIA_COPIED = before;
  }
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

test("jsonLdGraph treats a declared custom type as a web page under its type list", () => {
  const result = jsonLdGraph({
    entry: { ...entry, type: "event", slug: "launch" },
    langs,
    model: modelWithEvent(),
    site: "https://example.test",
    canonical: "https://example.test/events/launch/",
    siteName: "Example Site",
  });
  expect(result["@graph"][2]).toMatchObject({ "@type": "WebPage", url: "https://example.test/events/launch/" });
  expect(result["@graph"][3]).toMatchObject({
    itemListElement: [
      { position: 1, name: "Home" },
      { position: 2, name: "Events", item: "https://example.test/events/" },
      { position: 3, name: "Hello", item: "https://example.test/events/launch/" },
    ],
  });
});

test("the breadcrumbs of a homepage hold only the homepage, whatever its type", () => {
  for (const type of ["post", "event"]) {
    const result = jsonLdGraph({
      entry: { ...entry, type },
      langs,
      settings: { languages: { en: { home: { type, slug: entry.slug } } } },
      model: modelWithEvent(),
      site: "https://example.test",
      canonical: "https://example.test/",
      siteName: "Example Site",
    });
    expect(result["@graph"].find((node) => node["@type"] === "BreadcrumbList")).toMatchObject({
      itemListElement: [{ position: 1, name: "Home", item: "https://example.test/" }],
    });
  }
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

const jsonLdTypes = ["organization", "website", "article", "breadcrumbs"] as const;
type JsonLdType = (typeof jsonLdTypes)[number];
const typesOf: Record<JsonLdType, string[]> = {
  organization: ["Organization"],
  website: ["WebSite"],
  article: ["BlogPosting", "WebPage"],
  breadcrumbs: ["BreadcrumbList"],
};
const idSuffix: Record<JsonLdType, string> = { organization: "#organization", website: "#website", article: "#article", breadcrumbs: "#breadcrumb" };

// Every @type and @id anywhere in the value, nested objects and arrays included.
function walk(value: unknown, found: { types: string[]; ids: string[] } = { types: [], ids: [] }) {
  if (Array.isArray(value)) for (const item of value) walk(item, found);
  else if (value && typeof value === "object") {
    for (const [key, child] of Object.entries(value)) {
      if (key === "@type" && typeof child === "string") found.types.push(child);
      else if (key === "@id" && typeof child === "string") found.ids.push(child);
      else walk(child, found);
    }
  }
  return found;
}

test("a switched-off type appears nowhere in the graph, nested values included", () => {
  for (const off of jsonLdTypes) {
    const { types, ids } = walk(graphWith({ [off]: false }));
    for (const type of typesOf[off]) expect(types).not.toContain(type);
    for (const id of ids) expect(id.endsWith(idSuffix[off])).toBe(false);
  }
});

test("an editor's focus keyword stays out of JSON-LD even when an entry carries one", () => {
  const carrying = { ...entry, focus_keyword: "zanzibar", fields: { _focus_keyword: "zanzibar" } };
  const graph = jsonLdGraph({
    entry: carrying,
    langs,
    site: "https://example.test",
    canonical: "https://example.test/blog/hello/",
    siteName: "Example Site",
  });
  expect(jsonLdHtml(graph)).toContain("Hello");
  expect(jsonLdHtml(graph)).not.toMatch(/zanzibar|focus_keyword/);
});

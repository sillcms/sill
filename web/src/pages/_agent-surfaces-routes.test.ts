import { afterEach, beforeEach, describe, expect, mock, spyOn, test } from "bun:test";
import type { AgentSettings } from "../lib/aipolicy";
import { builtinContentModel, type Entry, type Language, type SiteSettings } from "../lib/cms";
import { jsonLdGraph } from "../lib/jsonld";
import { agentsMdResponse } from "./AGENTS.md";
import { llmsFullTxtResponse } from "./llms-full.txt";
import { llmsTxtResponse } from "./llms.txt";
import { sitemapMdResponse } from "./sitemap.md";

const site = new URL("https://example.test/");
const langs: Language[] = [
  { code: "en", url_prefix: "", is_default: true, direction: "ltr" },
  { code: "de", url_prefix: "de", is_default: false, direction: "ltr" },
];

function entry(type: "post" | "page", lang: string, slug: string, title: string): Entry {
  return {
    id: `${type}-${lang}-${slug}`,
    type,
    slug,
    lang,
    translation_group: `group-${slug}`,
    title,
    body: [{ _type: "block", children: [{ _type: "span", text: `Body of ${title}` }] }],
    seo: { description: `${title} description` },
    published_at: "2026-01-02T03:04:05Z",
    updated_at: "2026-01-03T04:05:06Z",
  };
}

const examplePost = entry("post", "en", "example-post", "Example post");
const all = [entry("page", "en", "home", "Home"), entry("page", "en", "about", "About"), examplePost, entry("post", "de", "hallo", "Hallo")];

const routes = {
  "llms.txt": llmsTxtResponse,
  "llms-full.txt": llmsFullTxtResponse,
  "sitemap.md": sitemapMdResponse,
  "AGENTS.md": agentsMdResponse,
};

let restore: () => void;
beforeEach(() => {
  const saved = process.env.SITE_DESCRIPTION;
  delete process.env.SITE_DESCRIPTION;
  restore = () => {
    mock.restore();
    if (saved !== undefined) process.env.SITE_DESCRIPTION = saved;
  };
});
afterEach(() => restore());

function serve(settings: SiteSettings) {
  const fetch = spyOn(globalThis, "fetch").mockImplementation(
    Object.assign(
      async (input: string | URL | Request) => {
        const url = new URL(input instanceof Request ? input.url : input);
        const path = url.pathname.replace("/api/public/v1", "");
        if (path === "/content-model") return Response.json({ data: builtinContentModel });
        if (path === "/settings") return Response.json({ data: settings });
        if (path === "/languages") return Response.json({ data: langs });
        if (path === "/entries") {
          const lang = url.searchParams.get("lang");
          return Response.json({ data: all.filter((item) => item.lang === lang), next_cursor: null, counts: {} });
        }
        return new Response("not found", { status: 404 });
      },
      { preconnect: globalThis.fetch.preconnect },
    ),
  );
  return fetch;
}

function stored(agentSettings?: AgentSettings): SiteSettings {
  return agentSettings ? { languages: {}, agent_settings: agentSettings } : { languages: {} };
}

// The snapshots were written by main before the switches existed, so a match
// proves each file is byte for byte what it was when nothing is stored.
describe("agent files with no stored switches", () => {
  for (const [label, settings] of [
    ["no agent_settings", stored()],
    ["empty agent_settings", stored({ ai_policy: {}, surfaces: {}, json_ld: {} })],
  ] as const) {
    test(`${label}: every file matches the output before the switches`, async () => {
      const fetch = serve(settings);
      for (const [name, render] of Object.entries(routes)) {
        const response = await render(site);
        expect(response.status).toBe(200);
        expect(await response.text()).toMatchSnapshot(name);
      }
      fetch.mockRestore();
    });
  }

  test("JSON-LD matches the graph before the switches", () => {
    for (const settings of [stored(), stored({ surfaces: {}, json_ld: {} })]) {
      const graph = jsonLdGraph({ entry: examplePost, langs, settings, site, canonical: "https://example.test/example-post/", siteName: "Example" });
      expect(JSON.stringify(graph)).toMatchSnapshot("json-ld");
    }
  });
});

describe("switched-off agent files", () => {
  test("each file switched off is a 404 with no body, and the others stay", async () => {
    const switches = { "llms.txt": "llms_txt", "llms-full.txt": "llms_full_txt", "sitemap.md": "sitemap_md", "AGENTS.md": "agents_md" } as const;
    for (const [name, surface] of Object.entries(switches)) {
      const fetch = serve(stored({ surfaces: { [surface]: false } }));
      for (const [other, render] of Object.entries(routes)) {
        const response = await render(site);
        if (other === name) {
          expect(response.status).toBe(404);
          expect(await response.text()).toBe("");
          expect(response.headers.get("X-Cache-Tags")).toBe("site");
        } else {
          expect(response.status).toBe(200);
        }
      }
      fetch.mockRestore();
    }
  });

  test("AGENTS.md no longer mentions a file that is off", async () => {
    const fetch = serve(stored({ surfaces: { llms_txt: false, sitemap_md: false } }));
    const text = await (await agentsMdResponse(site)).text();
    expect(text).not.toContain("llms.txt");
    expect(text).not.toContain("sitemap.md");
    expect(text).toContain("/llms-full.txt");
    expect(text).toContain("/sitemap-index.xml");
    fetch.mockRestore();
  });

  test("with Markdown copies off no file links a .md copy", async () => {
    const on = serve(stored({}));
    expect(await (await llmsTxtResponse(site)).text()).toContain("/blog/example-post.md");
    on.mockRestore();
    const fetch = serve(stored({ surfaces: { markdown_copies: false } }));
    for (const render of Object.values(routes)) {
      const text = await (await render(site)).text();
      expect(text).not.toContain("example-post.md");
      expect(text).not.toContain("Accept: text/markdown");
    }
    const llms = await (await llmsTxtResponse(site)).text();
    expect(llms).toContain("- [Example post](https://example.test/blog/example-post/): Example post description");
    const agents = await (await agentsMdResponse(site)).text();
    expect(agents).not.toContain("### Entry markdown");
    fetch.mockRestore();
  });
});

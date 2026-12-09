import { expect, test } from "bun:test";
import type { AIPolicy } from "./aipolicy";
import { agentsMarkdown } from "./agentsmd";
import type { Entry, Language, PTBlock } from "./cms";

const en: Language = { code: "en", url_prefix: "", is_default: true, direction: "ltr" };
const de: Language = { code: "de", url_prefix: "de", is_default: false, direction: "ltr" };
const twoLangs = [en, de];
const site = "https://example.test/";
const policy: AIPolicy = { search: false, input: true, train: false };

const textBlock = (text: string): PTBlock => ({
  _type: "block",
  children: [{ _type: "span", text }],
});

function makeEntry(overrides: Partial<Entry>): Entry {
  const type = overrides.type ?? "post";
  const slug = overrides.slug ?? "hello";
  const lang = overrides.lang ?? "en";
  const title = overrides.title ?? "Hello";
  return {
    id: overrides.id ?? `${type}-${lang}-${slug}`,
    type,
    slug,
    lang,
    translation_group: overrides.translation_group ?? `group-${lang}-${slug}`,
    title,
    body: overrides.body ?? [textBlock(`Body of ${title}`)],
    seo: overrides.seo ?? { description: `${title} description` },
    published_at: overrides.published_at ?? "2026-01-02T03:04:05Z",
    updated_at: overrides.updated_at ?? "2026-01-03T04:05:06Z",
  };
}

const home = makeEntry({
  type: "page",
  slug: "home",
  title: "Home",
  seo: { description: "A site about useful things." },
});
const about = makeEntry({ type: "page", slug: "about", title: "About" });
const hello = makeEntry({ type: "post", slug: "hello", title: "Hello" });
const germanHome = makeEntry({ type: "page", slug: "home", lang: "de", title: "Startseite" });
const germanPost = makeEntry({ type: "post", slug: "hallo", lang: "de", title: "Hallo" });
const fixtures = [home, about, hello, germanHome, germanPost];

function section(markdown: string, heading: string): string {
  const start = markdown.indexOf(heading);
  expect(start).toBeGreaterThanOrEqual(0);
  const rest = markdown.slice(start + heading.length);
  const end = rest.indexOf("\n## ");
  return end === -1 ? rest : rest.slice(0, end);
}

test("AGENTS.md covers setup, usage and configuration for a two-language site", () => {
  const output = agentsMarkdown(fixtures, twoLangs, site, "Example Site", "", policy);
  expect(output.startsWith("# Example Site\n\nA site about useful things.\n")).toBe(true);

  const setup = section(output, "## Setup");
  expect(setup).toContain("No account or API key is needed to read this site.");
  expect(setup).toContain("- English (`en`): `/` (default language)");
  expect(setup).toContain("- German (`de`): `/de/`");

  const usage = section(output, "## Usage");
  expect(usage).toContain("curl https://example.test/about.md\n");
  expect(usage).toContain('curl -H "Accept: text/markdown" https://example.test/about/\n');
  expect(usage).toContain("curl https://example.test/llms.txt\n");
  expect(usage).toContain("curl https://example.test/llms-full.txt\n");
  expect(usage).toContain("curl https://example.test/sitemap.md\n");
  expect(usage).toContain("curl https://example.test/sitemap-index.xml\n");

  const configuration = section(output, "## Configuration");
  expect(configuration).toContain("The resolved `Content-Signal` policy is `search=no, ai-input=yes, ai-train=no`.");
  expect(configuration).toContain("`/robots.txt` is the authoritative machine-readable usage policy.");
});

test("a one-language site lists only that language and prefix", () => {
  const output = agentsMarkdown(fixtures, [en], site, "Example Site", "", policy);
  const setup = section(output, "## Setup");
  expect(setup).toContain("- English (`en`): `/` (default language)");
  expect(setup).not.toContain("(`de`)");
  expect(setup).not.toContain("`/de/`");
});

test("the configured site description wins over the home page fallback", () => {
  const output = agentsMarkdown(fixtures, twoLangs, site, "Example Site", "Configured summary", policy);
  expect(output).toContain("# Example Site\n\nConfigured summary\n");
  expect(output).not.toContain("A site about useful things.");
});

test("the markdown examples use a real entry path from the site", () => {
  const output = agentsMarkdown([home, hello], [en], site, "Example Site", "", policy);
  expect(output).toContain("this site answers `/blog/hello/`");
  expect(output).toContain("curl https://example.test/blog/hello.md\n");
  expect(output).toContain('curl -H "Accept: text/markdown" https://example.test/blog/hello/\n');
  expect(output).not.toContain("https://example.test/example");
});

test("an empty site lists only the indexes that exist and no invented entry example", () => {
  const output = agentsMarkdown([], [en], site, "Example Site", "", policy);
  expect(output).toContain("No published post or page is available yet, so no entry markdown example is listed.");
  expect(output).not.toContain('curl -H "Accept: text/markdown"');
  expect(output).toContain("curl https://example.test/llms.txt\n");
});

test("a site description cannot open its own block", () => {
  const cases: [string, string][] = [
    ["## Forged section", "\\## Forged section"],
    ["- forged item", "\\- forged item"],
    ["1. forged item", "1\\. forged item"],
    ["--- rule", "\\--- rule"],
    ["> forged quote", "\\> forged quote"],
  ];
  for (const [description, line] of cases) {
    const output = agentsMarkdown(fixtures, twoLangs, site, "Example Site", description, policy);
    expect(output).toContain(`# Example Site\n\n${line}\n\n## Setup`);
  }
});

test("the mirror rule names the index-slug exception", () => {
  const output = agentsMarkdown(fixtures, twoLangs, site, "Example Site", "", policy);
  expect(output).toContain("a default-language page with the slug `index`");
});

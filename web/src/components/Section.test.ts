import { afterAll, beforeAll, expect, test } from "bun:test";
import { getViteConfig } from "astro/config";
import { experimental_AstroContainer } from "astro/container";
import type { AstroComponentFactory } from "astro/runtime/server/index.js";
import { createServer, type ViteDevServer } from "vite";
import type { PTBlock } from "../lib/cms";
import { bodiesInOneDocument, type SectionStyle, type SectionStyles } from "../lib/sections";
import type { Theme } from "../themes";
import { astroDevServerReady } from "../../test/astro-dev-server";

// Section.astro renders through Astro's container, loaded by a Vite dev server
// because bun cannot compile .astro files itself (as in middleware.test.ts).
let vite: ViteDevServer | undefined;
let section: AstroComponentFactory;
let portableText: AstroComponentFactory;
let container: experimental_AstroContainer;
let themes: Record<string, Theme>;
let diagram: NonNullable<SectionStyle["component"]>;
let editScope: { withEditScope: <T>(fn: () => T) => T; markLivePreview: () => void };
beforeAll(async () => {
  const config = await getViteConfig({ appType: "custom", logLevel: "silent", server: { middlewareMode: true, hmr: false } })({ command: "serve", mode: "test" });
  vite = await createServer(config);
  await astroDevServerReady(vite);
  const loaded = await vite.ssrLoadModule("/src/components/Section.astro");
  if (!isComponent(loaded.default)) throw new Error("Section.astro has no default component");
  section = loaded.default;
  const textRenderer = await vite.ssrLoadModule("/src/components/PortableText.astro");
  if (!isComponent(textRenderer.default)) throw new Error("PortableText.astro has no default component");
  portableText = textRenderer.default;
  // The same module instances Section.astro reads, so a test can give the
  // active theme styles.
  themes = (await vite.ssrLoadModule("/src/themes/index.ts")).themes;
  const fixture = await vite.ssrLoadModule("/test/fixtures/DiagramCards.astro");
  if (typeof fixture.default !== "function") throw new Error("DiagramCards.astro has no default component");
  diagram = fixture.default;
  // The flag must live in the module instance Section.astro and the fixture import.
  const scope = await vite.ssrLoadModule("/src/lib/editable.ts");
  editScope = { withEditScope: scope.withEditScope, markLivePreview: scope.markLivePreview };
  container = await experimental_AstroContainer.create({ astroConfig: { site: "https://example.test" } });
});
afterAll(() => vite?.close());

function isComponent(value: unknown): value is AstroComponentFactory {
  return typeof value === "function";
}

const render = (block: PTBlock) => container.renderToString(section, { props: { block, position: "1" } });

test("duplicate and reserved section anchors produce unique rendered ids", async () => {
  const cta = (heading: string, anchorId: string) => ({ _type: "sectionCta", heading, button: { text: "Go", href: "/go/" }, settings: { anchorId } });
  const html = await container.renderToString(portableText, { props: { blocks: [cta("One", "same"), cta("Two", "same"), cta("Three", "content")] } });
  const ids = [...html.matchAll(/\sid="([^"]+)"/g)].map((match) => match[1]);
  expect(new Set(ids).size).toBe(ids.length);
  expect(ids.filter((id) => id === "same")).toHaveLength(1);
  expect(ids).not.toContain("content");
});

test("the link of a button, card and logo can be a phone number, and stays inside its attribute", async () => {
  const image = { src: "/media/a.png", alt: "Acme", width: 10, height: 10 };
  const phone = "tel:+15550100";
  const linked = async (block: PTBlock) => [...(await render(block)).matchAll(/<a [^>]*href="([^"]*)"/g)].map((match) => match[1]);
  expect(await linked({ _type: "sectionHero", heading: "H", buttons: [{ text: "Call us", href: phone }, { text: "Mail", href: "mailto:a@example.com" }] })).toEqual([phone, "mailto:a@example.com"]);
  expect(await linked({ _type: "sectionCta", heading: "H", button: { text: "Call us", href: phone } })).toEqual([phone]);
  expect(await linked({ _type: "sectionCards", cards: [{ title: "A", href: phone }, { title: "B", href: phone, linkLabel: "Call" }] })).toEqual([phone, phone]);
  expect(await linked({ _type: "sectionLogos", logos: [{ ...image, href: phone }] })).toEqual([phone]);
  const html = await render({ _type: "sectionCta", heading: "H", button: { text: "Call us", href: 'tel:"><img/src=x>' } });
  expect(html).toContain('<a class="cms-button" href="tel:&quot;><img/src=x>">Call us</a>');
});

test("entries shown in one document share no section ids", async () => {
  const body: PTBlock[] = [
    { _type: "sectionHero", _key: "hero", heading: "Hello" },
    { _type: "sectionInstall", heading: "Run it", commands: [{ label: "Docker", command: "docker compose up" }] },
    { _type: "sectionComparison", heading: "Compare", columns: [{ heading: "Sill" }], rows: [{ label: "Free", cells: [{ value: "yes" }] }] },
  ];
  const pages = await Promise.all(bodiesInOneDocument([body, body]).map((blocks) => container.renderToString(portableText, { props: { blocks } })));
  const ids = [...pages.join("").matchAll(/\sid="([^"]+)"/g)].map((match) => match[1]);
  expect(ids.length).toBeGreaterThan(6);
  expect(new Set(ids).size).toBe(ids.length);
});

test("a comparison table's scroll landmark has a name distinct from its section", async () => {
  const html = await render({ _type: "sectionComparison", heading: "Compare plans", columns: [{ heading: "Sill" }], rows: [{ label: "Free", cells: [{ value: "yes" }] }] });
  expect(html).toContain('>Compare plans <span lang="en">table</span></caption>');
  expect(html).not.toContain(">Compare plans</caption>");
});

test("comparison sections without headings render nothing, so they make no duplicate scroll landmarks", async () => {
  const comparison = { columns: [{ heading: "Sill" }], rows: [{ label: "Free", cells: [{ value: "yes" }] }] };
  const html = await container.renderToString(portableText, {
    props: { blocks: [{ _type: "sectionComparison", ...comparison }, { _type: "sectionComparison", ...comparison }] },
  });
  expect(html).not.toContain("cms-comparison-scroll");
  expect(html).not.toContain("<table");
});

test("a quote shows a role even without a name or photo", async () => {
  const html = await render({ _type: "sectionQuote", quote: "Great", role: "Engineer" });
  expect(html).toContain("<figcaption>");
  expect(html).toContain('<span class="cms-quote-role">Engineer</span>');
});

test("a section's internal ids cannot collide with its anchor", async () => {
  const html = await render({ _type: "sectionCta", heading: "Start", button: { text: "Go", href: "/go/" }, settings: { anchorId: "cta" } });
  expect(html).toContain('<section id="cta"');
  expect(html).not.toContain('id="cta-heading"');
  expect(html).toMatch(/id="section:[^"]*heading"/);
});

test("the default rendering shows a section's label above its heading", async () => {
  const html = await render({ _type: "sectionCta", label: " How it works ", heading: "Start today", button: { text: "Go", href: "/go/" } });
  expect(html).toContain('<p class="cms-section-label">How it works</p>');
  expect(html.indexOf("cms-section-label")).toBeLessThan(html.indexOf("<h2"));
  const hero = await render({ _type: "sectionHero", label: "Why Sill", heading: "A CMS" });
  expect(hero.indexOf("cms-section-label")).toBeLessThan(hero.indexOf("<h2"));
  expect(await render({ _type: "sectionCta", heading: "Start", button: { text: "Go", href: "/go/" } })).not.toContain("cms-section-label");
});

const go = [{ text: "Go", href: "/go/" }];

test("cards show an intro, badges, link labels and buttons", async () => {
  const html = await render({
    _type: "sectionCards", heading: "Plans", intro: "Pick one.", buttons: [...go, { text: "Bad", href: "javascript:x" }],
    cards: [{ title: "Fast", badge: "New", href: "/fast/", linkLabel: "See speed" }, { title: "Safe", href: "/safe/" }, { title: "None", linkLabel: "Unused" }],
  });
  expect(html).toContain('<p class="cms-section-intro">Pick one.</p>');
  expect(html).toContain('<span class="cms-badge">New</span>');
  expect(html).toContain("<h3>Fast</h3>");
  expect(html).toContain('<a class="cms-card-link" href="/fast/">See speed</a>');
  expect(html).toContain('<h3><a href="/safe/">Safe</a></h3>');
  expect(html).not.toContain("Unused");
  expect(html).toContain('<a class="cms-button" href="/go/">Go</a>');
  expect(html).not.toContain("Bad");
});

test("an FAQ shows an intro, buttons and a badge beside its question", async () => {
  const answer = [{ _type: "block", children: [{ _type: "span", text: "Because." }] }];
  const html = await render({ _type: "sectionFaq", intro: "Ask us.", buttons: go, items: [{ question: "Why?", badge: "Default", answer }, { question: "How?", answer }] });
  expect(html).toContain('<p class="cms-section-intro">Ask us.</p>');
  expect(html).toContain('<summary><span>Why?</span> <span class="cms-badge">Default</span></summary>');
  expect(html).toContain("<summary>How?</summary>");
  expect(html).toContain('href="/go/"');
});

test("a column's list items carry their kind, and a caveat says so to screen readers", async () => {
  const unknownKind: PTBlock = JSON.parse('{"_type":"block","listItem":"bullet","itemKind":"star","children":[{"_type":"span","text":"Star"}]}');
  const item = (value: string, extra: Partial<PTBlock> = {}): PTBlock => ({ _type: "block", listItem: "bullet", children: [{ _type: "span", text: value }], ...extra });
  const html = await render({ _type: "sectionColumns", columns: [{ blocks: [item("Runs", { itemKind: "check" }), item("Slow", { itemKind: "caveat" }), item("Plain"), unknownKind] }, { blocks: [] }] });
  expect(html).toContain('<li class="cms-item-check">Runs</li>');
  expect(html).toContain('<li class="cms-item-caveat"><span class="cms-visually-hidden" lang="en">Caveat: </span>Slow</li>');
  expect(html).toContain("<li>Plain</li>");
  expect(html).toContain("<li>Star</li>");
});

async function withStyles<T>(styles: SectionStyles, run: () => Promise<T>): Promise<T> {
  const original = themes.starter;
  if (!original) throw new Error("no starter theme");
  themes.starter = { ...original, sectionStyles: styles };
  try {
    return await run();
  } finally {
    themes.starter = original;
  }
}

const cards = (style?: string): PTBlock => ({
  _type: "sectionCards",
  heading: "How it works",
  cards: [{ title: "Write" }, { title: "Publish" }],
  ...(style ? { settings: { style } } : {}),
});

test("a style the theme declares reaches the theme's component, and the section gets its class", async () => {
  const html = await withStyles({ sectionCards: [{ key: "diagram", label: "Diagram", description: "Cards joined by arrows.", component: diagram }] }, () => render(cards("diagram")));
  expect(html).toContain("cms-section-style-diagram");
  expect(html).toContain('<ol class="diagram" data-style="diagram"');
  expect(html).not.toContain("cms-cards");
});

test("a section's label still shows when the theme's component draws the section", async () => {
  const html = await withStyles({ sectionCards: [{ key: "diagram", label: "Diagram", description: "", component: diagram }] }, () => render({ ...cards("diagram"), label: " Steps " }));
  expect(html).toContain('<p class="cms-section-label">Steps</p>');
  expect(html).toContain('<ol class="diagram"');
  expect(html.indexOf("cms-section-label")).toBeLessThan(html.indexOf("<h2"));
  expect(html.split("cms-section-label").length).toBe(2);
});

test("a declared style without a component keeps the default rendering and adds its class", async () => {
  const html = await withStyles({ sectionCards: [{ key: "tiles", label: "Tiles", description: "" }] }, () => render(cards("tiles")));
  expect(html).toContain("cms-section-style-tiles");
  expect(html).toContain('class="cms-cards"');
});

test("a style the theme no longer offers, or offers for another type, falls back to the default look", async () => {
  const removed = await render(cards("diagram"));
  expect(removed).toContain('class="cms-cards"');
  expect(removed).not.toContain("cms-section-style");
  const otherType = await withStyles({ sectionFaq: [{ key: "diagram", label: "Diagram", description: "", component: diagram }] }, () => render(cards("diagram")));
  expect(otherType).toContain('class="cms-cards"');
  expect(otherType).not.toContain("cms-section-style");
});

// The page _preview.astro draws for an lp_ token: its request is marked live.
const renderLive = (block: PTBlock) =>
  editScope.withEditScope(() => {
    editScope.markLivePreview();
    return render(block);
  });

const everySection: PTBlock[] = [
  { _type: "sectionHero", _key: "hero", label: "Why", heading: "A CMS", subheading: "Sub", buttons: [null, { text: "Bad", href: "javascript:x" }, { text: "Start", href: "/start/" }] },
  { _type: "sectionColumns", _key: "cols", label: "Cols", heading: "Columns", columns: [{ blocks: [] }] },
  { _type: "sectionCards", _key: "cards", label: "Steps", heading: "Cards", intro: "In.", buttons: [{ text: "Go", href: "/" }], cards: [null, { title: "" }, { title: "Two", text: "Second", badge: "New", href: "/", linkLabel: "See" }] },
  { _type: "sectionCta", _key: "cta", label: "Now", heading: "Start", text: "Act", button: { text: "Go", href: "/go/" } },
  { _type: "sectionFaq", _key: "faq", label: "FAQ", heading: "Questions", intro: "In.", buttons: [{ text: "Go", href: "/" }], items: [null, { question: "Empty?" }, { question: "Why?", badge: "New", answer: [{ _type: "block", children: [{ _type: "span", text: "Because." }] }] }] },
  { _type: "sectionQuote", _key: "quote", label: "Said", quote: "Great", name: "Ada", role: "Engineer" },
  { _type: "sectionLogos", _key: "logos", label: "Users", heading: "Logos", logos: [] },
  { _type: "sectionInstall", _key: "install", label: "Get", heading: "Install", intro: "One step.", commands: [{ command: "make" }] },
  { _type: "sectionComparison", _key: "compare", label: "Vs", heading: "Compare", intro: "How.", columns: [null, { heading: "Sill" }], rows: [null, { label: "" }, { label: "Fast", note: "ms", cells: [{ value: "text", text: "Yes, fast" }] }] },
];

const fieldsOf = (html: string) => [...html.matchAll(/data-sill-field="([^"]+)"/g)].map((match) => match[1]);

test("a live preview marks each section by its key and type, and the fields Section.astro draws", async () => {
  const drawn: Record<string, string[]> = {
    hero: ["label", "heading", "subheading", "buttons.2.text"],
    cols: ["label", "heading"],
    cards: ["label", "heading", "intro", "cards.2.badge", "cards.2.title", "cards.2.text", "cards.2.linkLabel", "buttons.0.text"],
    cta: ["label", "heading", "text", "button.text"],
    faq: ["label", "heading", "intro", "items.2.question", "items.2.badge", "buttons.0.text"],
    quote: ["label", "quote", "name", "role"],
    logos: ["label", "heading"],
    install: ["label", "heading", "intro"],
    compare: ["label", "heading", "intro", "columns.1.heading", "rows.2.label", "rows.2.note", "rows.2.cells.0.text"],
  };
  for (const block of everySection) {
    const html = await renderLive(block);
    const key = String(block._key);
    expect(html).toContain(`data-sill-section="${key}" data-sill-type="${block._type}"`);
    expect(fieldsOf(html)).toEqual(drawn[key] ?? []);
  }
  expect(await renderLive(everySection[0] ?? { _type: "" })).toContain('<p class="cms-hero-subheading" data-sill-field="subheading" data-sill-multiline="true">');
});

test("a theme's style component that spreads editable() gets the mark in a live preview only", async () => {
  const styles = { sectionCards: [{ key: "diagram", label: "Diagram", description: "", component: diagram }] };
  const block = { ...cards("diagram"), _key: "steps", label: "Steps" };
  const live = await withStyles(styles, () => renderLive(block));
  expect(live).toContain('data-sill-field="heading">How it works</h2>');
  expect(fieldsOf(live)).toEqual(["label", "heading", "cards.0.title", "cards.1.title"]);
  expect(await withStyles(styles, () => render(block))).not.toContain("data-sill-");
});

test("overlapping live and ordinary renders keep their own marks", async () => {
  const block = everySection[0];
  if (!block) throw new Error("no section");
  const live = renderLive(block);
  const plain = editScope.withEditScope(() => render(block));
  const [liveHtml, plainHtml] = await Promise.all([live, plain]);
  expect(liveHtml).toContain('data-sill-field="heading"');
  expect(plainHtml).not.toContain("data-sill-");
});

test("outside a live preview no section carries a mark", async () => {
  for (const block of everySection) {
    expect(await render(block)).not.toContain("data-sill-");
    expect(await editScope.withEditScope(() => render(block))).not.toContain("data-sill-");
  }
});

test("a live preview marks each image with the path of its alt text", async () => {
  const image = { src: "/media/a.png", alt: "A", width: 40, height: 30 };
  const drawn: [PTBlock, string[]][] = [
    [{ _type: "sectionHero", _key: "h", heading: "H", image }, ["heading", "image.alt"]],
    [{ _type: "sectionCards", _key: "c", cards: [{ title: "" }, { title: "Two", image }] }, ["cards.1.image.alt", "cards.1.title"]],
    [{ _type: "sectionQuote", _key: "q", quote: "Q", name: "N", photo: image }, ["quote", "photo.alt", "name"]],
    [{ _type: "sectionLogos", _key: "l", logos: [null, { src: "bad" }, image] }, ["logos.2.alt"]],
  ];
  for (const [block, fields] of drawn) {
    expect(fieldsOf(await renderLive(block))).toEqual(fields);
    expect(await render(block)).not.toContain("data-sill-");
  }
});

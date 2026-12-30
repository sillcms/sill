import { expect, test } from "bun:test";
import type { PTBlock } from "./cms";
import { jsonLdGraph } from "./jsonld";
import { entryMarkdown, portableTextMarkdown } from "./markdown";
import { href } from "./sections";
import { badgeOf, bodiesInOneDocument, buttons, cardLinkLabel, columnBlocks, comparisonTable, faqItems, faqPageJsonLd, installCommands, sectionClasses, sectionId, sectionIdIsStable, sectionLabel, sectionStyle, sectionStylesJson, uniqueSectionAnchors, visibleBlocks } from "./sections";

const text = (value: string, extra: Partial<PTBlock> = {}): PTBlock => ({ _type: "block", style: "normal", markDefs: [], children: [{ _type: "span", text: value }], ...extra });


test("a static export keeps a section media link root-relative", () => {
  const before = process.env.STATIC_MEDIA_COPIED;
  process.env.STATIC_MEDIA_COPIED = "1";
  try {
    expect(href("http://localhost:4321/media/2026/12/file.pdf?download=1")).toBe("/media/2026/12/file.pdf?download=1");
  } finally {
    if (before === undefined) delete process.env.STATIC_MEDIA_COPIED;
    else process.env.STATIC_MEDIA_COPIED = before;
  }
});

test("settings map only to class names from the fixed lists", () => {
  const block: PTBlock = { _type: "sectionCta", heading: "H", style: "accent", settings: { background: "dark", spacing: "large", width: "full" } };
  expect(sectionClasses(block)).toEqual([
    "cms-section", "cms-section-cta", "cms-section-bg-dark", "cms-section-space-large", "cms-section-width-full", "cms-cta-accent",
  ]);
  const hostile: PTBlock = { _type: "sectionHero", heading: "H", alignment: "x; color: red", settings: { background: "red\" onload=\"x", spacing: 4, width: "100vw" } };
  expect(sectionClasses(hostile)).toEqual([
    "cms-section", "cms-section-hero", "cms-section-bg-default", "cms-section-space-medium", "cms-section-width-normal", "cms-hero-align-left",
  ]);
});

test("a section id is its valid anchor, else one made from its key or position", () => {
  expect(sectionId({ _type: "sectionFaq", settings: { anchorId: "faq" } }, "3")).toEqual({ id: "faq", anchored: true });
  expect(sectionId({ _type: "sectionFaq", _key: "a b\"<c", settings: { anchorId: "1bad" } }, "3")).toEqual({ id: "section-abc", anchored: false });
  expect(sectionId({ _type: "sectionFaq" }, "3")).toEqual({ id: "section-3", anchored: false });
});

test("reserved and duplicate section anchors do not reach the page", () => {
  const first: PTBlock = { _type: "sectionCta", heading: "One", settings: { anchorId: "same" } };
  const duplicate: PTBlock = { _type: "sectionCta", heading: "Two", settings: { anchorId: "same" } };
  const reserved: PTBlock[] = ["content", "language-menu", "language-menu-trigger"].map((anchorId) => ({ _type: "sectionCta", heading: anchorId, settings: { anchorId } }));
  const out = uniqueSectionAnchors([first, duplicate, ...reserved]);
  expect(out[0]).toBe(first);
  expect(out[1]?.settings).toEqual({});
  for (const [index, block] of reserved.entries()) {
    expect(out[index + 2]?.settings).toEqual({});
    expect(sectionId(block, "3")).toEqual({ id: "section-3", anchored: false });
  }
});

test("a section that draws nothing does not claim an anchor", () => {
  const empty: PTBlock = { _type: "sectionComparison", heading: "Compare", columns: [{ heading: "Sill" }], rows: [], settings: { anchorId: "pricing" } };
  const shown: PTBlock = { _type: "sectionCta", heading: "Prices", settings: { anchorId: "pricing" } };
  expect(uniqueSectionAnchors([empty, shown])[1]).toBe(shown);
});

test("sections of entries shown together get keys of their own", () => {
  const body: PTBlock[] = [text("a"), { _type: "sectionHero", _key: "hero", heading: "H" }, { _type: "sectionCta", heading: "C" }];
  expect(bodiesInOneDocument([[], body])[1]?.map((block) => block._key)).toEqual([undefined, "2-hero", "2-3"]);
});

test("an anchor two entries shown together use stays with the first", () => {
  const cta = (anchorId: string): PTBlock => ({ _type: "sectionCta", heading: anchorId, settings: { anchorId } });
  const bodies = bodiesInOneDocument([[cta("prices")], [cta("prices"), cta("team")]]);
  expect(bodies.map((body) => body.map((block) => sectionId(block, "1").id))).toEqual([["prices"], ["section-2-1", "team"]]);
});

test("hidden sections leave the visible blocks", () => {
  const shown: PTBlock = { _type: "sectionQuote", quote: "Q" };
  const hidden: PTBlock = { _type: "sectionQuote", quote: "Gone", settings: { hidden: true } };
  expect(visibleBlocks([text("a"), hidden, shown])).toEqual([text("a"), shown]);
});

test("buttons keep only safe targets", () => {
  const block: PTBlock = { _type: "sectionHero", heading: "H", buttons: [{ text: "Ok", href: "/ok/" }, { text: "Bad", href: "javascript:alert(1)" }, { text: "Ext", href: "https://example.com/" }] };
  expect(buttons(block)).toEqual([{ text: "Ok", href: "/ok/", index: 0 }, { text: "Ext", href: "https://example.com/", index: 2 }]);
});

test("malformed list entries do not renumber the buttons, questions and rows after them", () => {
  expect(buttons({ _type: "sectionHero", buttons: [null, { text: "Go", href: "/" }] })).toEqual([{ text: "Go", href: "/", index: 1 }]);
  expect(faqItems({ _type: "sectionFaq", items: [null, { question: "Why?", answer: [text("Because.")] }] })[0]?.index).toBe(1);
  const table = comparisonTable({ _type: "sectionComparison", columns: [null, { heading: "Sill" }], rows: [null, { label: "Free", cells: [{ value: "yes" }] }] });
  expect(table.rows[0]?.index).toBe(1);
});

test("a column never shows imported HTML or a nested section", () => {
  const column = { blocks: [{ _type: "importedHtml", html: "<script>x</script>" }, { _type: "sectionHero", heading: "H" }, text("kept")] };
  expect(columnBlocks(column)).toEqual([text("kept")]);
});

const faq = (heading: string, hidden = false): PTBlock => ({
  _type: "sectionFaq",
  heading,
  items: [{ question: `${heading} question?`, answer: [text(`${heading} answer.`), text("Second line.")] }],
  ...(hidden ? { settings: { hidden: true } } : {}),
});

test("FAQ sections make one FAQPage with each visible question", () => {
  const node = faqPageJsonLd([faq("One"), text("between"), faq("Two"), faq("Off", true)], "https://x.test/p/#faq");
  expect(node).toEqual({
    "@type": "FAQPage",
    "@id": "https://x.test/p/#faq",
    mainEntity: [
      { "@type": "Question", name: "One question?", acceptedAnswer: { "@type": "Answer", text: "One answer.\n\nSecond line." } },
      { "@type": "Question", name: "Two question?", acceptedAnswer: { "@type": "Answer", text: "Two answer.\n\nSecond line." } },
    ],
  });
  expect(faqPageJsonLd([text("no faq")], "x")).toBeNull();
});

test("the page's JSON-LD graph holds the FAQPage", () => {
  const entry = { id: "1", type: "page" as const, lang: "en", slug: "help", translation_group: "g", title: "Help", body: [faq("One")], seo: {}, updated_at: "2026-01-01T00:00:00Z" };
  const graph = jsonLdGraph({ entry, langs: [{ code: "en", url_prefix: "", is_default: true, direction: "ltr" as const }], site: "https://x.test/", canonical: "https://x.test/help/", siteName: "X" });
  expect(graph["@graph"].filter((node) => node["@type"] === "FAQPage")).toHaveLength(1);
});

test("the FAQPage follows the article JSON-LD switch", () => {
  const entry = { id: "1", type: "page" as const, lang: "en", slug: "help", translation_group: "g", title: "Help", body: [faq("One")], seo: {}, updated_at: "2026-01-01T00:00:00Z" };
  const graph = jsonLdGraph({
    entry,
    langs: [{ code: "en", url_prefix: "", is_default: true, direction: "ltr" as const }],
    settings: { languages: {}, agent_settings: { json_ld: { article: false } } },
    site: "https://x.test/",
    canonical: "https://x.test/help/",
    siteName: "X",
  });
  expect(graph["@graph"].some((node) => node["@type"] === "FAQPage")).toBe(false);
});

test("install commands keep only one-line commands, labels optional", () => {
  const block: PTBlock = { _type: "sectionInstall", commands: [{ label: " Docker ", command: "docker compose up " }, { command: "" }, { command: "a\nb" }, "x", { command: " make" }] };
  expect(installCommands(block)).toEqual([{ label: "Docker", command: "docker compose up " }, { label: "", command: " make" }]);
});

test("sections read as Markdown in order, without the hidden one", () => {
  const body: PTBlock[] = [
    { _type: "sectionHero", heading: "Welcome", subheading: "Build *fast*", buttons: [{ text: "Start", href: "/start/" }] },
    { _type: "sectionColumns", heading: "Why us", columns: [{ blocks: [text("Left")] }, { blocks: [{ _type: "importedHtml", html: "<b>x</b>" }, text("Right")] }] },
    { _type: "sectionCards", heading: "Features", cards: [{ title: "Fast", text: "Very", href: "/fast/", image: { src: "/media/f.png", alt: "Speedometer", width: 1, height: 1 } }, { title: "Safe", image: { src: "/media/s.png", alt: "", decorative: true, width: 1, height: 1 } }] },
    { _type: "sectionCta", heading: "Hidden CTA", button: { text: "No", href: "/no/" }, settings: { hidden: true } },
    { _type: "sectionCta", heading: "Ready?", text: "Join us", button: { text: "Sign up", href: "/signup/" } },
    { _type: "sectionCta", heading: "Talk to us", button: { text: "Call us", href: "tel:+15550100" } },
    faq("Help"),
    { _type: "sectionQuote", quote: "Great tool", name: "Ada", role: "Engineer" },
    { _type: "sectionLogos", heading: "Trusted by", logos: [{ src: "/media/a.png", alt: "Acme", width: 1, height: 1, href: "https://acme.test/" }, { src: "/media/b.png", alt: "", decorative: true, width: 1, height: 1 }] },
    { _type: "sectionInstall", heading: "Install", intro: "One step.", commands: [{ label: "Docker", command: "docker compose up" }, { command: "echo ```" }] },
    { _type: "sectionFuture", heading: "Unknown" },
  ];
  expect(portableTextMarkdown(body)).toBe(
    [
      "## Welcome",
      "Build \\*fast\\*",
      "[Start](/start/)",
      "## Why us",
      "Left",
      "Right",
      "## Features",
      "![Speedometer](/media/f.png)",
      "### [Fast](/fast/)",
      "Very",
      "### Safe",
      "## Ready?",
      "Join us",
      "[Sign up](/signup/)",
      "## Talk to us",
      "[Call us](tel:+15550100)",
      "## Help",
      "### Help question?",
      "Help answer.",
      "Second line.",
      "> Great tool\n>\n> — Ada, Engineer",
      "## Trusted by",
      "- [Acme](https://acme.test/)",
      "## Install",
      "One step.",
      "Docker",
      "```\ndocker compose up\n```",
      "````\necho ```\n````",
    ].join("\n\n") + "\n",
  );
  const entry = { id: "1", type: "page" as const, lang: "en", slug: "p", translation_group: "g", title: "P", body, seo: {}, updated_at: "2026-01-01T00:00:00Z" };
  expect(entryMarkdown(entry, "https://x.test/p/", "https://x.test/")).not.toContain("Hidden CTA");
});

test("intro, buttons, link labels, badges and item kinds read in the page's order in Markdown", () => {
  const unknownKind: PTBlock = JSON.parse('{"_type":"block","listItem":"bullet","itemKind":"star","children":[{"_type":"span","text":"Star"}]}');
  const start = [{ text: "Start", href: "/start/" }];
  const body: PTBlock[] = [
    { _type: "sectionCards", heading: "Plans", intro: "Pick one.", buttons: start, cards: [{ title: "Fast", badge: " New ", text: "Very", href: "/fast/", linkLabel: "See speed" }, { title: "Safe", href: "/safe/" }, { title: "No link", linkLabel: "Unused" }] },
    { _type: "sectionFaq", heading: "Help", intro: "Ask us.", buttons: start, items: [{ question: "Why?", badge: "Default", answer: [text("Because.")] }] },
    { _type: "sectionColumns", columns: [{ blocks: [text("Runs", { listItem: "bullet", itemKind: "check" }), text("Slow", { listItem: "bullet", itemKind: "caveat" }), text("Plain", { listItem: "bullet" }), unknownKind] }] },
  ];
  expect(portableTextMarkdown(body)).toBe(
    [
      "## Plans", "Pick one.", "### Fast (New)", "Very", "[See speed](/fast/)", "### [Safe](/safe/)", "### No link", "[Start](/start/)",
      "## Help", "Ask us.", "### Why? (Default)", "Because.", "[Start](/start/)",
      "- ✓ Runs\n- Caveat: Slow\n- Plain\n- Star",
    ].join("\n\n") + "\n",
  );
});

test("a badge or link label of only Unicode spaces is empty, as the API and the editor count it", () => {
  // U+0085 is white space to Go's strings.TrimSpace but not to JavaScript's trim.
  expect(cardLinkLabel({ href: "/a/", linkLabel: "\u0085" })).toBe("");
  expect(badgeOf({ badge: "\u0085" })).toBe("");
  expect(cardLinkLabel({ href: "/a/", linkLabel: "\u0085Read\u0085\u0085more\u0085" })).toBe("Read more");
  const card = { title: "T", href: "/a/", linkLabel: "\u0085", badge: "\u0085" };
  expect(portableTextMarkdown([{ _type: "sectionCards", cards: [card] }])).toBe("### [T](/a/)\n");
});

const comparison = (rows: unknown[], extra: Partial<PTBlock> = {}): PTBlock => ({
  _type: "sectionComparison",
  heading: "Sill vs others",
  intro: "How they compare.",
  columns: [{ heading: "Sill", highlighted: true }, { heading: "Other | CMS" }, { heading: "Third", highlighted: true }],
  rows,
  ...extra,
});

test("a comparison table reads as a Markdown table in the same order", () => {
  const body = [
    comparison([
      { label: "Free", cells: [{ value: "yes" }, { value: "no" }, { value: "partial" }] },
      { label: "Price", note: "per month", cells: [{ value: "text", text: "€0 *forever*" }, { value: "text", text: "a | b" }, { value: "yes" }] },
      { label: "Short row", cells: [{ value: "no" }] },
      { cells: [{ value: "yes" }, { value: "yes" }, { value: "yes" }] },
    ]),
  ];
  expect(portableTextMarkdown(body)).toBe(
    [
      "## Sill vs others",
      "How they compare.",
      [
        "|  | Sill | Other \\| CMS | Third |",
        "| --- | --- | --- | --- |",
        "| Free | Yes | No | Partial |",
        "| Price (per month) | €0 \\*forever\\* | a \\| b | Yes |",
        "| Short row | No |  |  |",
      ].join("\n"),
    ].join("\n\n") + "\n",
  );
});

test("a comparison without rows, or hidden, writes nothing", () => {
  expect(portableTextMarkdown([comparison([])])).toBe("");
  expect(portableTextMarkdown([comparison([{ label: "Free", cells: [{ value: "yes" }, { value: "no" }, { value: "no" }] }], { settings: { hidden: true } })])).toBe("");
});

test("a comparison table highlights at most one column", () => {
  const table = comparisonTable(comparison([]));
  expect(table.columns.map((column) => column.highlighted)).toEqual([true, false, false]);
});

test("a section's label is trimmed onto one line and reads above its heading in Markdown", () => {
  const cards: PTBlock = { _type: "sectionCards", label: "  Why\n Sill ", heading: "Built for teams", cards: [{ title: "A" }, { title: "B" }] };
  expect(sectionLabel(cards)).toBe("Why Sill");
  expect(sectionLabel({ _type: "sectionCards", label: 3 })).toBe("");
  expect(portableTextMarkdown([cards])).toStartWith("Why Sill\n\n## Built for teams");
});

test("a section's style is the theme's declared style for its type, else none", () => {
  const styles = { sectionCards: [{ key: "diagram", label: "Diagram", description: "Arrows." }] };
  const block = (style: unknown, type = "sectionCards"): PTBlock => ({ _type: type, settings: { style } });
  expect(sectionStyle(block("diagram"), styles)?.label).toBe("Diagram");
  expect(sectionStyle(block("tiles"), styles)).toBeUndefined();
  expect(sectionStyle(block("diagram", "sectionFaq"), styles)).toBeUndefined();
  expect(sectionStyle(block(3), styles)).toBeUndefined();
  expect(sectionStyle(block("diagram"), undefined)).toBeUndefined();
});

test("the admin's copy of the styles has keys, labels and descriptions only, for known types", () => {
  const component = () => null;
  expect(sectionStylesJson({ sectionCards: [{ key: "diagram", label: "Diagram", description: "Arrows.", component }], sectionFaq: [] })).toEqual({
    sectionCards: [{ key: "diagram", label: "Diagram", description: "Arrows." }],
  });
  expect(sectionStylesJson(undefined)).toEqual({});
});

test("a section id is stable when an anchor or a key with safe characters gives it", () => {
  expect(sectionIdIsStable({ _type: "sectionFaq", settings: { anchorId: "faq" } })).toBe(true);
  expect(sectionIdIsStable({ _type: "sectionFaq", settings: { anchorId: "section-" } })).toBe(true);
  expect(sectionIdIsStable({ _type: "sectionFaq", _key: "abc" })).toBe(true);
  expect(sectionIdIsStable({ _type: "sectionFaq", _key: "!!!" })).toBe(false);
  expect(sectionIdIsStable({ _type: "sectionFaq" })).toBe(false);
});

test("carriage returns and quote line starts cannot become Markdown blocks", () => {
  const markdown = portableTextMarkdown([
    { _type: "sectionHero", heading: "H", buttons: [{ text: "Go\r# not a heading", href: "/go/" }] },
    { _type: "sectionQuote", quote: "Quote\n# not a heading\r1. not a list", name: "Ada\r# still text" },
  ]);
  expect(markdown).not.toContain("\r");
  expect(markdown).toContain("[Go # not a heading](/go/)");
  expect(markdown).toContain("> Quote\\\n> \\# not a heading\\\n> 1\\. not a list");
  expect(markdown).toContain("— Ada # still text");
});

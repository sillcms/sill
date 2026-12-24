import { spawn, type ChildProcess } from "node:child_process";
import { mkdtempSync, rmSync } from "node:fs";
import { createServer, type Server } from "node:http";
import { join } from "node:path";
import { afterAll, beforeAll, expect, test } from "bun:test";
import { builtinContentModel } from "../src/lib/cms";
import { themes } from "../src/themes/index";

// The colours a browser computes for the default section rendering, so a rule
// that overrides an inherited colour fails here. Bun.WebView is the system
// WebKit on macOS and an installed Chrome or Chromium elsewhere.

const webRoot = new URL("..", import.meta.url).pathname;
const apiPrefix = "/api/public/v1";
const backgrounds = ["default", "muted", "accent", "dark"] as const;
type Background = (typeof backgrounds)[number];

const paragraph = { _type: "block", style: "normal", markDefs: [], children: [{ _type: "span", text: "Column text" }] };
const numbered = { ...paragraph, listItem: "number", level: 1 };
const button = { text: "Go", href: "/go/" };
const second = { text: "More", href: "/more/" };
const logo = { src: "/media/logo.svg", alt: "Logo", width: 120, height: 40 };
const shapes: Record<string, unknown>[] = [
  { _type: "sectionHero", label: "Label", heading: "Hero", subheading: "Sub", buttons: [button, second] },
  { _type: "sectionColumns", label: "Label", heading: "Columns", columns: [{ blocks: [{ ...paragraph, style: "h3" }, paragraph] }, { blocks: [paragraph, numbered, { ...numbered, itemKind: "check" }, { ...numbered, itemKind: "caveat" }] }] },
  { _type: "sectionCards", label: "Label", heading: "Cards", intro: "Intro", buttons: [button, second], cards: [{ title: "Card", text: "Text", badge: "New", href: "/card/", linkLabel: "Read" }, { title: "Linked", href: "/linked/" }] },
  { _type: "sectionCta", label: "Label", heading: "Call", text: "Text", button },
  { _type: "sectionQuote", label: "Label", quote: "Quote", name: "Ada", role: "Engineer" },
  { _type: "sectionLogos", label: "Label", heading: "Logos", logos: [logo] },
  { _type: "sectionFaq", label: "Label", heading: "FAQ", intro: "Intro", buttons: [button, second], items: [{ question: "Why?", badge: "New", answer: [paragraph] }, { question: "How?", answer: [paragraph] }] },
  { _type: "sectionInstall", label: "Label", heading: "Install", intro: "Intro", commands: [{ label: "macOS", command: "brew install sill" }] },
  { _type: "sectionComparison", label: "Label", heading: "Compare", intro: "Intro", columns: [{ heading: "Sill", highlighted: true }, { heading: "Other" }], rows: [{ label: "Fast", note: "Note", cells: [{ value: "text", text: "Yes, very" }, { value: "no" }] }] },
];
const page = {
  id: "00000000-0000-4000-8000-000000000001",
  type: "page",
  slug: "colors",
  lang: "en",
  translation_group: "00000000-0000-4000-8000-000000000011",
  title: "Colors",
  body: backgrounds.flatMap((background) => shapes.map((shape) => ({ ...shape, _key: `${background}-${shape._type}`, settings: { background } }))),
  seo: {},
  published_at: "2026-01-01T00:00:00Z",
  updated_at: "2026-01-01T00:00:00Z",
  translations: [],
  terms: [],
};

function mockCMS(): Server {
  return createServer((req, res) => {
    const path = new URL(req.url ?? "/", "http://cms.test").pathname;
    const json = (data: unknown, status = 200) => res.writeHead(status, { "content-type": "application/json" }).end(JSON.stringify(data));
    if (path === `${apiPrefix}/content-model`) return json({ data: builtinContentModel });
    if (path === `${apiPrefix}/languages`) return json({ data: [{ code: "en", url_prefix: "", is_default: true, direction: "ltr" }] });
    if (path === `${apiPrefix}/settings`) return json({ data: { languages: { en: { site_name: "Fixture" } } } });
    if (path === `${apiPrefix}/entries/page/en/colors`) return json({ data: page });
    if (path === `${apiPrefix}/entries` || path === `${apiPrefix}/terms`) return json({ data: [], next_cursor: null });
    if (path === `${apiPrefix}/redirects`) return json({ data: [] });
    return json({ error: "not found" }, 404);
  });
}

async function listen(server: Server): Promise<number> {
  await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", resolve));
  const address = server.address();
  if (!address || typeof address === "string") throw new Error("server did not bind");
  return address.port;
}

let api: Server;
let apiURL = "";
let work = "";
const renderers = new Map<string, { url: string; child: ChildProcess }>();

async function start(theme: string): Promise<void> {
  const probe = createServer();
  const port = await listen(probe);
  await new Promise<void>((resolve) => probe.close(() => resolve()));
  const child = spawn("node", [join(work, "out", "server", "entry.mjs")], {
    cwd: webRoot,
    env: { ...process.env, HOST: "127.0.0.1", PORT: String(port), CMS_API_URL: apiURL, SITE_URL: "https://colors.test/", SITE_THEME: theme },
    stdio: "ignore",
  });
  const url = `http://127.0.0.1:${port}/colors/`;
  renderers.set(theme, { url, child });
  for (let attempt = 0; attempt < 100; attempt++) {
    const status = await fetch(url).then((response) => response.status, () => 0);
    if (status === 200) return;
    if (status !== 0 || child.exitCode !== null) throw new Error(`the ${theme} renderer answered ${status}, exit code ${child.exitCode}`);
    await Bun.sleep(100);
  }
  throw new Error(`the ${theme} renderer did not start`);
}

beforeAll(async () => {
  work = mkdtempSync(join(webRoot, ".section-colors-"));
  api = mockCMS();
  apiURL = `http://127.0.0.1:${await listen(api)}`;
  const build = Bun.spawn(["bun", "run", "build"], {
    cwd: webRoot,
    env: { ...process.env, OUTPUT: "server", ASTRO_OUT_DIR: join(work, "out"), ASTRO_TELEMETRY_DISABLED: "1", CMS_API_URL: apiURL, CMS_MEDIA_URL: apiURL, SITE_URL: "https://colors.test/" },
    stdout: "pipe",
    stderr: "pipe",
  });
  const [stdout, stderr] = await Promise.all([new Response(build.stdout).text(), new Response(build.stderr).text()]);
  if ((await build.exited) !== 0) throw new Error(`build failed\n${stdout}\n${stderr}`);
  await Promise.all(Object.keys(themes).map(start));
}, 120_000);

afterAll(async () => {
  for (const { child } of renderers.values()) child.kill();
  Bun.WebView.closeAll();
  await new Promise<void>((resolve) => api.close(() => resolve()));
  rmSync(work, { recursive: true, force: true });
});

// Each color is a CSS value the page resolves itself, so the test follows the theme's tokens.
type Check = { section: string; selector: string; property: "color" | "backgroundColor"; want: string };

const none = "transparent";
const sectionColors: Record<Background, { text: string; background: string; muted: string }> = {
  default: { text: "var(--color-text)", background: none, muted: "var(--color-muted)" },
  muted: { text: "var(--color-text)", background: "var(--color-surface)", muted: "var(--color-muted)" },
  accent: { text: "var(--color-on-accent)", background: "var(--color-accent)", muted: "var(--color-on-accent)" },
  dark: { text: "var(--color-bg-light)", background: "var(--color-text-light)", muted: "var(--color-bg-light)" },
};
const primaryButton: Record<Background, { text: string; background: string }> = {
  default: { text: "var(--color-on-accent)", background: "var(--color-accent)" },
  muted: { text: "var(--color-on-accent)", background: "var(--color-accent)" },
  accent: { text: "var(--color-accent)", background: "var(--color-on-accent)" },
  dark: { text: "var(--color-text-light)", background: "var(--color-bg-light)" },
};

function checksFor(theme: string): Check[] {
  return backgrounds.flatMap((background) => {
    const colors = sectionColors[background];
    const all: Check[] = [];
    const add = (kind: string, selector: string, text: string | null, fill: string | null) => {
      const section = `.cms-section-${kind}.cms-section-bg-${background}`;
      if (text !== null) all.push({ section, selector, property: "color", want: text });
      if (fill !== null) all.push({ section, selector, property: "backgroundColor", want: fill });
    };
    for (const kind of ["hero", "columns", "cards", "cta", "quote", "logos", "faq", "install", "comparison"]) {
      add(kind, "", colors.text, colors.background);
      add(kind, ".cms-section-label", colors.text, none);
      if (kind !== "quote") add(kind, "h2", colors.text, none);
      if (["hero", "cards", "cta", "faq"].includes(kind)) add(kind, ".cms-button:not(.cms-button-secondary)", primaryButton[background].text, primaryButton[background].background);
      if (["hero", "cards", "faq"].includes(kind)) add(kind, ".cms-button-secondary", colors.text, none);
    }
    add("hero", ".cms-hero-subheading", colors.text, none);
    add("columns", ".cms-column h3", colors.text, none);
    add("columns", ".cms-column p", colors.text, none);
    add("cta", ".cms-section-inner > p:not(.cms-section-label, .cms-section-actions)", colors.text, none);
    add("cards", ".cms-section-intro", colors.text, none);
    // Twenty Twenty-Five draws a card on the section itself; the others give it a box of its own.
    const boxed = theme !== "twentytwentyfive";
    const card = boxed ? "var(--color-text)" : colors.text;
    add("cards", ".cms-card", card, !boxed ? none : theme === "starter" ? "var(--color-surface)" : "var(--color-bg)");
    for (const selector of [".cms-card h3", ".cms-card h3 a", ".cms-badge", ".cms-card-link"]) add("cards", selector, card, none);
    add("cards", ".cms-card p", boxed ? "var(--color-muted)" : colors.text, none);
    // Starter and Business quote in the muted colour; Twenty Twenty-Five in the section's text colour.
    add("quote", "blockquote", boxed ? colors.muted : colors.text, none);
    add("quote", ".cms-quote-name", colors.text, none);
    add("quote", ".cms-quote-role", colors.muted, none);
    for (const selector of [".cms-section-intro", "summary", "summary .cms-badge", "details:last-child summary", ".cms-faq-answer p"]) add("faq", selector, colors.text, none);
    for (const selector of [".cms-install-intro", ".cms-install-label", "pre", "code", ".cms-copy-button"]) add("install", selector, colors.text, none);
    add("install", ".cms-install-box", colors.text, background === "default" ? "var(--color-surface)" : none);
    add("comparison", ".cms-comparison-intro", colors.text, none);
    const highlight = "color-mix(in srgb, var(--color-accent) 12%, transparent)";
    add("comparison", "thead .cms-comparison-highlight", colors.text, highlight);
    add("comparison", "tbody .cms-comparison-highlight", colors.text, highlight);
    add("comparison", "thead th:last-child", colors.text, none);
    add("comparison", "tbody td:last-child .cms-comparison-icon", colors.text, none);
    // The sticky row header covers the cells that scroll under it.
    add("comparison", "tbody th", colors.text, background === "default" ? "var(--color-bg)" : colors.background);
    add("comparison", ".cms-comparison-note", colors.muted, none);
    return all;
  });
}

// Runs in the page. A scheme is set as the theme's own toggle does, in the color-scheme meta element.
function compare(checks: Check[], scheme: string): string[] {
  const meta = document.querySelector<HTMLMetaElement>('meta[name="color-scheme"]');
  if (!meta) return ["no color-scheme meta element"];
  meta.content = scheme;
  const probe = document.body.appendChild(document.createElement("i"));
  const problems = checks.flatMap(({ section, selector, property, want }) => {
    const path = `${section} ${selector}`.trim();
    const el = document.querySelector(path);
    if (!el) return [`${path}: not on the page`];
    probe.style.backgroundColor = want;
    const wanted = getComputedStyle(probe).backgroundColor;
    const got = getComputedStyle(el)[property];
    return got === wanted ? [] : [`${path} ${property}: ${got}, want ${wanted} (${want})`];
  });
  probe.remove();
  return problems;
}

async function problemsOf(view: Bun.WebView, checks: Check[], scheme: string): Promise<unknown> {
  return view.evaluate(`(${compare.toString()})(${JSON.stringify(checks)}, ${JSON.stringify(scheme)})`);
}

async function open(theme: string): Promise<Bun.WebView> {
  const view = new Bun.WebView({ width: 1280, height: 900, backend: process.platform === "darwin" ? "webkit" : { type: "chrome", url: false } });
  await view.navigate(renderers.get(theme)?.url ?? "");
  // navigate can return before the page's scripts have added the Copy buttons.
  await view.evaluate(`new Promise((done) => document.readyState === "complete" ? done(true) : addEventListener("load", () => done(true), { once: true }))`);
  return view;
}

// Listed here, not read off the page, so a theme that loses dark mode fails.
// Twenty Twenty-Five has none.
const colorSchemes: Record<string, string[]> = { starter: ["light", "dark"], business: ["light", "dark"], twentytwentyfive: ["light"] };

for (const theme of Object.keys(themes)) {
  test(`${theme}: every section has the text and background colours of its background setting`, async () => {
    await using view = await open(theme);
    const schemes = colorSchemes[theme] ?? [];
    expect(await view.evaluate(`document.querySelector('meta[name="color-scheme"]').content`)).toBe(schemes.join(" "));
    for (const scheme of schemes) {
      expect({ scheme, problems: await problemsOf(view, checksFor(theme), scheme) }).toEqual({ scheme, problems: [] });
    }
  }, 30_000);
}

// With the marker inside the line, the text starts where its marker ends.
function markerWidths(): number[] {
  return [...document.querySelectorAll<HTMLElement>(".cms-section-columns.cms-section-bg-default ol > li")].map((li) => {
    li.style.listStylePosition = "inside";
    const range = document.createRange();
    range.selectNodeContents(li.lastChild ?? li);
    return range.getBoundingClientRect().left - li.getBoundingClientRect().left;
  });
}

test("a numbered item marked as a check or a caveat shows its mark after the number", async () => {
  const css = await Bun.file(new URL("../src/components/sections.css", import.meta.url)).text();
  expect(css).toContain('list-style-type: "\\2713\\00a0";');
  expect(css).toContain('list-style-type: "!\\00a0";');
  expect(css).toContain('suffix: ".\\00a0\\2713\\00a0";');
  expect(css).toContain('suffix: ".\\00a0!\\00a0";');
  await using view = await open("starter");
  const [plain = 0, check = 0, caveat = 0] = JSON.parse(String(await view.evaluate(`JSON.stringify((${markerWidths.toString()})())`)));
  expect(plain).toBeGreaterThan(0);
  expect(check).toBeGreaterThan(plain + 4);
  expect(caveat).toBeGreaterThan(plain + 4);
  expect(check).not.toBe(caveat);
}, 30_000);

test("a later rule that recolours a card heading is reported", async () => {
  await using view = await open("twentytwentyfive");
  await view.evaluate(`document.head.appendChild(document.createElement("style")).textContent = ".cms-section-inner .cms-card h3 { color: rgb(1, 2, 3); }"`);
  const problems = await problemsOf(view, checksFor("twentytwentyfive"), "light");
  // Accent and dark sections set their heading colour with a more specific rule.
  expect(problems).toHaveLength(4);
  expect(String(problems)).toContain(".cms-card h3 color: rgb(1, 2, 3)");
}, 30_000);

// Seeds demo content for the twentytwentyfive theme through the admin API: a hand-built subset of
// the WordPress theme unit test posts and pages, enough to fill every template the theme ports.
// usage: CMS_API_URL=... CMS_ADMIN_TOKEN=... bun scripts/tt5-demo/seed.ts [--existing-content]
// Run it against a disposable database. It stops when the site has an entry or a menu, unless
// --existing-content is given: then it finds the fixtures by filename or slug and reuses them,
// publishes the ones that are drafts, and overwrites the main and footer menus.
const api = process.env.CMS_API_URL;
const token = process.env.CMS_ADMIN_TOKEN;
if (!api || !token) throw new Error("CMS_API_URL and CMS_ADMIN_TOKEN are required");
const existingContentAllowed = process.argv.slice(2).includes("--existing-content");

// Every request carries the admin token, so a redirect, which could name another host, is an error.
const request = (path: string, init: RequestInit = {}) =>
  fetch(`${api}/api/v1/admin${path}`, { ...init, headers: { authorization: `Bearer ${token}`, ...init.headers }, redirect: "error" });

class HttpError extends Error {
  constructor(
    readonly method: string,
    readonly path: string,
    readonly status: number,
    body: string,
  ) {
    super(`${method} ${path}: ${status} ${body}`);
  }
}

async function send<T>(method: string, path: string, body: BodyInit, headers: Record<string, string> = {}): Promise<T> {
  const res = await request(path, { method, headers, body });
  if (!res.ok) throw new HttpError(method, path, res.status, await res.text());
  return ((await res.json()) as { data: T }).data;
}
const call = <T>(method: string, path: string, body: unknown) =>
  send<T>(method, path, JSON.stringify(body), { "content-type": "application/json" });

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

// Reads one admin list page, whose data must be an array; a reused row must
// have the string fields its reuse map reads.
async function readList<T>(path: string, fields: readonly string[] = []): Promise<T[]> {
  const res = await request(path);
  if (!res.ok) throw new HttpError("GET", path, res.status, await res.text());
  const body: unknown = await res.json();
  if (typeof body !== "object" || body === null || !("data" in body) || !Array.isArray(body.data)) {
    throw new Error(`GET ${path}: unexpected response shape; expected data to be an array`);
  }
  if (body.data.some((item) => !isRecord(item) || fields.some((field) => typeof item[field] !== "string"))) {
    const rows = fields.length ? `rows with string fields ${fields.join(", ")}` : "object rows";
    throw new Error(`GET ${path}: unexpected response shape; expected ${rows}`);
  }
  return body.data;
}

// Reads every page of an admin list.
async function listAll<T>(path: string, fields: readonly string[]): Promise<T[]> {
  const all: T[] = [];
  for (let offset = 0; ; ) {
    const sep = path.includes("?") ? "&" : "?";
    const page = await readList<T>(`${path}${sep}limit=100&offset=${offset}`, fields);
    all.push(...page);
    offset += page.length;
    if (page.length === 0) return all;
  }
}

if (!existingContentAllowed) {
  const [entries, menus] = await Promise.all([readList<unknown>("/entries?limit=1"), readList<unknown>("/menus")]);
  if (entries.length > 0 || menus.length > 0) {
    console.error(
      "This site already has entries or menus, so nothing was changed. The seed publishes entries whose slug matches a demo page or post and overwrites the main and footer menus. Use an empty database, or pass --existing-content to accept that.",
    );
    process.exit(1);
  }
}

async function createOnly<T>(create: () => Promise<T>, object: string): Promise<T> {
  try {
    return await create();
  } catch (error) {
    if (!existingContentAllowed && error instanceof HttpError && error.status === 409) {
      throw new Error(
        `A conflicting ${object} already exists. The seed stopped instead of reusing or overwriting it. Use an empty database, or pass --existing-content to accept reuse and overwrites.`,
      );
    }
    throw error;
  }
}

const existingMedia = new Map<string, string>();
const existingTerms = new Map<string, Created & { taxonomy: string; slug: string }>();
const existingEntries = new Map<string, Created & { type: string; slug: string; status: string }>();
if (existingContentAllowed) {
  for (const item of await listAll<{ id: string; filename: string }>("/media", ["id", "filename"])) existingMedia.set(item.filename, item.id);
  for (const item of await listAll<Created & { taxonomy: string; slug: string }>("/terms?lang=en", ["id", "taxonomy", "slug"])) existingTerms.set(`${item.taxonomy}/${item.slug}`, item);
  for (const item of await listAll<Created & { type: string; slug: string; status: string }>("/entries?lang=en", ["id", "type", "slug", "status"])) existingEntries.set(`${item.type}/${item.slug}`, item);
}
let created = 0;

type Created = { id: string; translation_group: string };
type Span = string | { text: string; marks: string[] };

let key = 0;
const block = (style: string, ...spans: Span[]) => ({
  _type: "block",
  _key: `b${++key}`,
  style,
  markDefs: [],
  children: spans.map((span, index) =>
    typeof span === "string" ? { _type: "span", _key: `s${index}`, text: span, marks: [] } : { _type: "span", _key: `s${index}`, ...span },
  ),
});
const p = (...spans: Span[]) => block("normal", ...spans);
const item = (list: "bullet" | "number", text: string) => ({ ...p(text), listItem: list, level: 1 });

async function upload(file: string, alt: string): Promise<string> {
  const found = existingMedia.get(file);
  if (found) return found;
  const form = new FormData();
  form.append("file", Bun.file(new URL(`./${file}`, import.meta.url)), file);
  form.append("alt", alt);
  created++;
  return (await createOnly(() => send<{ id: string }>("POST", "/media", form), `media file ${file}`)).id;
}

async function publish(input: { type: "post" | "page"; slug: string; title: string; body: unknown[]; excerpt?: string; cover?: string }) {
  const found = existingEntries.get(`${input.type}/${input.slug}`);
  if (found) {
    if (found.status !== "published") await call("POST", `/entries/${found.id}/status`, { status: "published" });
    return found;
  }
  created++;
  const entry = await createOnly(
    () =>
      call<Created>("POST", "/entries", {
        type: input.type,
        lang: "en",
        slug: input.slug,
        title: input.title,
        body: input.body,
        seo: {},
        ...(input.excerpt ? { excerpt: input.excerpt } : {}),
        ...(input.cover ? { cover_media_id: input.cover } : {}),
      }),
    `entry ${input.type}/${input.slug}`,
  );
  await call("POST", `/entries/${entry.id}/status`, { status: "published" });
  return entry;
}

async function term(taxonomy: "category" | "tag", slug: string, name: string, description = ""): Promise<Created> {
  const found = existingTerms.get(`${taxonomy}/${slug}`);
  if (found) return found;
  created++;
  return createOnly(
    () => call<Created>("POST", "/terms", { taxonomy, lang: "en", slug, name, ...(description ? { description } : {}) }),
    `term ${taxonomy}/${slug}`,
  );
}

const buttercups = await upload("northern-buttercups-flowers.webp", "Yellow buttercup flowers in a botanical drawing");
const delphinium = await upload("delphinium-flowers.webp", "Blue delphinium flowers on a tall stem");
const campanula = await upload("campanula-alliariifolia-flower.webp", "White Cornish bellflowers hanging from a stem");

const markup = await term("category", "markup", "Markup", "Posts that show how the theme styles common HTML.");
const template = await term("category", "template", "Template", "Posts that exercise a particular template feature.");
const edge = await term("category", "edge-case", "Edge Case", "Posts with unusual content that layouts must survive.");
await term("category", "uncategorized", "Uncategorized");
const tag = (slug: string) => term("tag", slug, slug.replace("-", " "));
const tags = {
  content: await tag("content"),
  css: await tag("css"),
  formatting: await tag("formatting"),
  html: await tag("html"),
  image: await tag("image"),
  excerpt: await tag("excerpt"),
  featuredImage: await tag("featured-image"),
  layout: await tag("layout"),
  title: await tag("title"),
};
await term("tag", "unused", "unused");

// Oldest first: the API stamps published_at when an entry is published.
const posts: { slug: string; title: string; body: unknown[]; excerpt?: string; cover?: string; terms: Created[] }[] = [
  {
    slug: "markup-html-tags-and-formatting",
    title: "Markup: HTML Tags and Formatting",
    terms: [markup, tags.content, tags.css, tags.formatting, tags.html],
    body: [
      p("A post that runs through the text styles a theme has to handle: headings, quotes, lists and inline markup."),
      block("h2", "Headings"),
      p("Second-level headings start a new part of a post. Smaller headings break that part up."),
      block("h3", "A third-level heading"),
      p("Text under a smaller heading keeps the same measure as the rest of the post."),
      block("h4", "A fourth-level heading"),
      p("Inline styles: ", { text: "strong text", marks: ["strong"] }, ", ", { text: "emphasized text", marks: ["em"] }, " and ", { text: "inline code", marks: ["code"] }, "."),
      block("h2", "Blockquote"),
      block("blockquote", "A quotation stands apart from the text around it, so a reader can tell whose words they are reading."),
      block("h2", "Lists"),
      item("bullet", "An unordered list item"),
      item("bullet", "Another item, a little longer so it may wrap onto a second line on a narrow screen"),
      item("bullet", "A last item"),
      item("number", "First step"),
      item("number", "Second step"),
      item("number", "Third step"),
    ],
  },
  {
    slug: "template-excerpt-defined",
    title: "Template: Excerpt (Defined)",
    excerpt: "This is a user-defined excerpt. It should show on the blog and archive pages instead of the start of the post.",
    terms: [template, tags.content, tags.excerpt],
    body: [
      p("This post has a hand-written excerpt. The blog and archive pages show the excerpt, not this opening paragraph."),
      p("The full post shows the body as written."),
    ],
  },
  {
    slug: "template-excerpt-generated",
    title: "Template: Excerpt (Generated)",
    terms: [template, tags.content, tags.excerpt],
    body: [
      p(
        "This post has no hand-written excerpt, so the list pages cut one from the start of the body. The text runs long enough that the generated excerpt has to stop part way through a sentence and end with an ellipsis, which is what a reader should see on the blog page.",
      ),
      p("A second paragraph that never appears in the excerpt."),
    ],
  },
  {
    slug: "template-featured-image-horizontal",
    title: "Template: Featured Image (Horizontal)",
    cover: buttercups,
    terms: [template, tags.image, tags.featuredImage],
    body: [p("This post has a landscape featured image. The theme crops cover images to three by two on the post and on the blog page.")],
  },
  {
    slug: "template-featured-image-vertical",
    title: "Template: Featured Image (Vertical)",
    cover: delphinium,
    terms: [template, tags.image, tags.featuredImage],
    body: [p("This post has a portrait featured image, cropped the same way as the landscape one so the list keeps an even rhythm.")],
  },
  {
    slug: "edge-case-no-content",
    title: "Edge Case: No Content",
    terms: [edge, tags.content],
    body: [],
  },
  {
    slug: "edge-case-many-categories",
    title: "Edge Case: Many Categories",
    terms: [edge, markup, template, tags.layout],
    body: [p("This post sits in three categories, so its byline lists all three.")],
  },
  {
    slug: "edge-case-many-tags",
    title: "Edge Case: Many Tags",
    cover: campanula,
    terms: [edge, ...Object.values(tags)],
    body: [p("This post carries every tag, so the tag list at the end of the post has to wrap.")],
  },
  {
    slug: "antidisestablishmentarianism",
    title: "Antidisestablishmentarianism",
    terms: [edge, tags.title, tags.layout],
    body: [p("A one-word title long enough to overflow a narrow screen unless the theme lets it break.")],
  },
  {
    slug: "title-should-not-overflow-the-content-area",
    title: "This Is a Really Long Post Title That Should Wrap Across Several Lines Without Overflowing the Content Area",
    terms: [edge, tags.title, tags.layout],
    body: [p("Long titles wrap on the blog page, on archive pages and on the post itself.")],
  },
];

for (const post of posts) {
  const entry = await publish({ type: "post", ...post });
  await call("PUT", `/entries/${entry.id}/terms`, { term_ids: post.terms.map((t) => t.id) });
}

await publish({
  type: "page",
  slug: "home",
  title: "Twenty Twenty-Five",
  body: [
    p("A demo of the Twenty Twenty-Five theme ported to Sill. The latest posts are on the blog page."),
    p("Content comes from a subset of the WordPress theme unit test: long titles, posts with and without featured images, several categories and tags, and a page."),
  ],
});
const about = await publish({
  type: "page",
  slug: "about-the-tests",
  title: "About The Tests",
  cover: buttercups,
  body: [
    p("This page belongs to the theme unit test content. It shows how the theme lays out a page with a featured image."),
    block("h2", "What the posts cover"),
    p("Each post exercises one part of the templates: markup, excerpts, featured images, or an edge case such as a post with no content."),
  ],
});

const mainMenu = {
  name: "Main",
  items: [
    { position: 0, label: "Blog", url: "/blog/", children: [] },
    { position: 1, label: "About", entry_id: about.id, children: [] },
  ],
};
if (existingContentAllowed) await call("PUT", "/menus/main/en", mainMenu);
else await createOnly(() => call("POST", "/menus/main/en", mainMenu), "menu main/en");

const footerMenu = {
  name: "Footer",
  items: [
    { position: 0, label: "Blog", url: "/blog/", children: [] },
    { position: 1, label: "About", entry_id: about.id, children: [] },
    { position: 2, label: "Markup", url: "/category/markup/", children: [] },
    { position: 3, label: "Edge cases", url: "/category/edge-case/", children: [] },
  ],
};
if (existingContentAllowed) await call("PUT", "/menus/footer/en", footerMenu);
else await createOnly(() => call("POST", "/menus/footer/en", footerMenu), "menu footer/en");

console.log(`fixture: ${posts.length} posts, 2 pages, ${Object.keys(tags).length + 1} tags, 4 categories, 3 images; created ${created} objects`);

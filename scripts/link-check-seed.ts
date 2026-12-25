// Seeds published content in en and de through the admin API for scripts/link-check.sh.
// Expects the de language to exist already (there is no admin endpoint for languages).
export {};

const api = process.env.CMS_API_URL;
const token = process.env.CMS_ADMIN_TOKEN;
if (!api || !token) throw new Error("CMS_API_URL and CMS_ADMIN_TOKEN are required");

async function call<T>(method: string, path: string, body: unknown): Promise<T> {
  const res = await fetch(`${api}/api/v1/admin${path}`, {
    method,
    headers: { authorization: `Bearer ${token}`, "content-type": "application/json" },
    body: JSON.stringify(body),
  });
  if (!res.ok) throw new Error(`${method} ${path}: ${res.status} ${await res.text()}`);
  return ((await res.json()) as { data: T }).data;
}

type Created = { id: string; translation_group: string };

const paragraph = (text: string, href?: string) => ({
  _type: "block",
  _key: crypto.randomUUID().slice(0, 8),
  style: "normal",
  markDefs: href ? [{ _type: "link", _key: "l1", href }] : [],
  children: [{ _type: "span", _key: "s1", text, marks: href ? ["l1"] : [] }],
});

async function publish(type: string, lang: string, slug: string, title: string, body: unknown[], group?: string) {
  const entry = await call<Created>("POST", "/entries", {
    type,
    lang,
    slug,
    title,
    body,
    seo: {},
    ...(group ? { translation_group: group } : {}),
  });
  await call("POST", `/entries/${entry.id}/status`, { status: "published" });
  return entry;
}

const home = await publish("page", "en", "home", "Home", [paragraph("About us", "/about/"), paragraph("Blog", "/blog/")]);
await publish("page", "de", "home", "Startseite", [paragraph("Über uns", "/de/ueber-uns/")], home.translation_group);
const about = await publish("page", "en", "about", "About", [paragraph("Read the first post", "/blog/hello/")]);
await publish("page", "de", "ueber-uns", "Über uns", [paragraph("Zum Beitrag", "/de/blog/hallo/")], about.translation_group);
const post = await publish("post", "en", "hello", "Hello", [paragraph("Back home", "/")]);
const postDe = await publish("post", "de", "hallo", "Hallo", [paragraph("Zur Startseite", "/de/")], post.translation_group);
await publish("page", "en", "contact", "Contact", [paragraph("Write to us.")]);

const news = await call<Created>("POST", "/terms", { taxonomy: "category", lang: "en", slug: "news", name: "News" });
await call("POST", "/terms", { taxonomy: "category", lang: "de", slug: "neuigkeiten", name: "Neuigkeiten", translation_group: news.translation_group });
await call("PUT", `/entries/${post.id}/terms`, { term_ids: [news.id] });
await call("PUT", `/entries/${postDe.id}/terms`, { term_ids: [] });

await call("PUT", "/menus/main/en", {
  name: "Main",
  items: [
    { position: 0, label: "About", entry_id: about.id, children: [] },
    { position: 1, label: "Blog", url: "/blog/", children: [] },
  ],
});
await call("PUT", "/menus/main/de", { name: "Haupt", items: [{ position: 0, label: "Blog", url: "/de/blog/", children: [] }] });

await call("POST", "/redirects", { source_path: "/old-about/", target: "/about/", status: 301 });

console.log("seeded en and de content");

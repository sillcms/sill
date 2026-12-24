// The search page of a static export (#513): Pagefind searches the index the
// build wrote, in the visitor's browser and in the page's own language.

const bundle = "/pagefind/";
// As many as the search API returns in server mode.
const maxHits = 20;

type Hit = { url: string; meta: Record<string, string | undefined>; plain_excerpt: string };
type Engine = { search(query: string): Promise<{ results: { data(): Promise<Hit> }[] }> };
type Found = { total: number; hits: Hit[] };

let engine: Promise<Engine> | undefined;
let starts = 0;
let failures = 0;

// Pagefind logs an index file it could not download and searches without it,
// so a lost connection would read as "no results".
// https://github.com/sillcms/sill/issues/513
export function watchDownloads(download: typeof fetch, failed: () => void): (...args: Parameters<typeof fetch>) => Promise<Response> {
  return async (...args) => {
    const [input] = args;
    const url = new URL(input instanceof Request ? input.url : input, "http://page");
    if (!url.pathname.startsWith(bundle)) return download(...args);
    try {
      const response = await download(...args);
      if (!response.ok) failed();
      return response;
    } catch (error) {
      failed();
      throw error;
    }
  };
}

function forget() {
  engine = undefined;
}

async function start(): Promise<Engine> {
  // Pagefind answers from another language when its index has no page in this one.
  // https://github.com/sillcms/sill/issues/513
  const list = await fetch(`${bundle}pagefind-entry.json`, { cache: "no-cache" });
  const { languages }: { languages: Record<string, unknown> } = await list.json();
  if (!Object.hasOwn(languages, document.documentElement.lang.toLowerCase())) return { search: async () => ({ results: [] }) };
  // Some browsers keep a module that failed to load, so a retry asks for a new address.
  const retry = starts++ > 0 ? `?retry=${starts}` : "";
  const pagefind: { createInstance(options: { noWorker: boolean }): Engine } = await import(/* @vite-ignore */ `${bundle}pagefind.js${retry}`);
  // watchDownloads does not see what a worker fetches.
  return pagefind.createInstance({ noWorker: true });
}

async function find(query: string): Promise<Found> {
  const before = failures;
  try {
    engine ??= start();
    const { results } = await (await engine).search(query);
    const hits = await Promise.all(results.slice(0, maxHits).map((result) => result.data()));
    if (failures !== before) throw new Error("part of the search index did not download");
    return { total: results.length, hits };
  } catch (error) {
    forget();
    throw error;
  }
}

export function summary(shown: number, total: number): string {
  if (total > shown) return `The first ${shown} of ${total} results.`;
  return total === 1 ? "1 result." : `${total} results.`;
}

// Pagefind escapes these two characters in its excerpts and no others.
export function excerptText(excerpt: string): string {
  return excerpt.replaceAll("&lt;", "<").replaceAll("&gt;", ">");
}

function hitElement(template: HTMLTemplateElement, hit: Hit, lang: string): DocumentFragment {
  const item = document.importNode(template.content, true);
  for (const link of item.querySelectorAll("a")) link.href = hit.url;
  item.querySelector("[data-hit-title]")?.replaceChildren(hit.meta["title"] ?? hit.url);
  item.querySelector("[data-hit-excerpt]")?.replaceChildren(excerptText(hit.plain_excerpt));
  const time = item.querySelector("time");
  const published = hit.meta["published"];
  if (time && published) {
    time.dateTime = published;
    const dateStyle = time.dataset["hitDate"] === "long" ? "long" : "medium";
    // UTC, so the date does not depend on where the visitor is.
    time.textContent = new Intl.DateTimeFormat(lang, { dateStyle, timeZone: "UTC" }).format(new Date(published));
  }
  return item;
}

const queryInAddress = () => (new URLSearchParams(location.search).get("q") ?? "").trim();

function attach(root: HTMLElement) {
  const form = root.querySelector("form");
  const input = root.querySelector<HTMLInputElement>('input[name="q"]');
  const list = root.querySelector<HTMLElement>("[data-search-list]");
  const template = root.querySelector<HTMLTemplateElement>("template[data-search-hit]");
  if (!form || !input || !list || !template) return;
  let latest = 0;

  const show = (state: string, found: Found = { total: 0, hits: [] }) => {
    for (const element of root.querySelectorAll<HTMLElement>("[data-search-state]")) element.hidden = element.dataset["searchState"] !== state;
    root.querySelector("[data-search-summary]")?.replaceChildren(summary(found.hits.length, found.total));
    list.replaceChildren(...found.hits.map((hit) => hitElement(template, hit, list.lang)));
    list.hidden = found.hits.length === 0;
  };

  const search = async (query: string) => {
    // An answer that arrives after a newer search started is dropped.
    const turn = ++latest;
    input.value = query;
    root.querySelector("[data-search-query]")?.replaceChildren(query);
    if (!query) return show("prompt");
    show("loading");
    try {
      const found = await find(query);
      if (turn === latest) show(found.total > 0 ? "found" : "none", found);
    } catch (error) {
      console.error(error);
      if (turn === latest) show("failed");
    }
  };

  form.addEventListener("submit", (event) => {
    event.preventDefault();
    const query = input.value.trim();
    if (query !== queryInAddress()) history.pushState(null, "", query ? `?${new URLSearchParams({ q: query })}` : location.pathname);
    void search(query);
  });
  root.querySelector("[data-search-retry]")?.addEventListener("click", () => {
    // The button is about to disappear, and focus with it.
    input.focus();
    void search(queryInAddress());
  });
  addEventListener("popstate", () => void search(queryInAddress()));
  if (queryInAddress()) void search(queryInAddress());
}

export function initStaticSearch() {
  const roots = document.querySelectorAll<HTMLElement>("[data-static-search]");
  if (roots.length === 0) return;
  window.fetch = Object.assign(
    watchDownloads(window.fetch.bind(window), () => {
      failures++;
      forget();
    }),
    window.fetch,
  );
  for (const root of roots) attach(root);
}

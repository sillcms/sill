// The Go side of this contract is TestArchiveCollisionsMatchWebCases in
// api/internal/importer/archive_contract_test.go.
import { expect, test } from "bun:test";
import { modelWithTalk, modelWithTopic } from "../../test/content-model";
import cases from "../../test/site-paths.json";
import { firstPageLines } from "../pages/_redirects";
import { staticTermPages, staticTypeArchivePages, type ListedTerm } from "./archives";
import type { Language, SiteSettings } from "./cms";
import { shownIn, type ListedEntry } from "./fallback";
import { pageExists } from "./pagination";
import { resolveRequestPath, type PathResolution, type TermResolution } from "./resolve";

const contract = cases.archives;
const langs: Language[] = cases.languages.map((lang) => ({ ...lang, direction: lang.direction === "rtl" ? "rtl" : "ltr" }));
const posts: ListedEntry[] = contract.posts.flatMap((group, g) =>
  Array.from({ length: group.count }, (_, i) => group.langs.map((lang) => ({ type: "post" as const, lang, translation_group: `${g}-${i}` }))).flat(),
);
const terms: ListedTerm[] = contract.terms.map((term) => ({
  ...term,
  taxonomy: term.taxonomy === "tag" ? "tag" : "category",
  count: contract.posts.filter((group) => group.terms.includes(term.slug)).reduce((sum, group) => sum + group.count, 0),
}));

const advice = "archive addresses changed: update the cases in web/test/site-paths.json, then redirects.ArchivePage and publicSitePathServedTx in api/ until both test suites pass";

// A new resolution kind or taxonomy fails the type check here. Mark whether it
// is an archive, and give an archive its cases in web/test/site-paths.json.
const isArchive = { archive: true, term: true, entry: false, search: false, redirect: false, "not-found": false } satisfies Record<PathResolution["kind"], boolean>;
const taxonomies = { category: true, tag: true } satisfies Record<TermResolution["taxonomy"], true>;

function serverAnswer(path: string, settings: SiteSettings): string {
  const resolution = resolveRequestPath(path, langs, settings);
  if (resolution.kind === "redirect") return "first-page";
  if (resolution.kind === "archive") return pageExists(resolution.page, shownIn(posts, resolution.type, resolution.lang, langs, settings).length) ? "list" : "missing";
  if (resolution.kind === "term") {
    const term = terms.find((t) => t.taxonomy === resolution.taxonomy && t.lang === resolution.lang && t.slug === resolution.slug);
    return term && pageExists(resolution.page, term.count ?? 0) ? "list" : "missing";
  }
  return resolution.kind === "not-found" ? "missing" : resolution.kind;
}

for (const fallback of [true, false]) {
  const settings: SiteSettings = { languages: {}, language_fallback: { post: fallback ? "default" : "hide", page: "hide" } };
  const want = (c: (typeof contract.cases)[number]) => (fallback ? c.answer : (c.without_fallback ?? c.answer));

  test(`server mode answers the shared archive cases, language fallback ${fallback ? "on" : "off"}`, () => {
    for (const c of contract.cases) expect(`${c.path} ${serverAnswer(c.path, settings)}`, advice).toBe(`${c.path} ${want(c)}`);
  });

  test(`a static build writes the shared archive cases and no others, language fallback ${fallback ? "on" : "off"}`, () => {
    const lists = [...staticTypeArchivePages(posts, langs, settings), ...staticTermPages(terms, langs)].map(({ path }) => path);
    const aliases = firstPageLines(langs, terms).map((line) => line.split(" ")[0]);
    const listed = (answer: string) => [...new Set(contract.cases.filter((c) => want(c) === answer).map((c) => c.path.replace(/\/?$/, "/")))];
    expect(lists.sort(), advice).toEqual(listed("list").sort());
    expect(aliases.sort(), advice).toEqual(listed("first-page").sort());
  });
}

test("every archive kind and taxonomy has a listed case", () => {
  const resolved = contract.cases.filter((c) => c.answer === "list").map((c) => resolveRequestPath(c.path, langs));
  for (const [kind, archive] of Object.entries(isArchive)) {
    if (archive) expect(resolved.some((r) => r.kind === kind), `no case for ${kind}: ${advice}`).toBe(true);
  }
  for (const taxonomy of Object.keys(taxonomies)) {
    expect(resolved.some((r) => r.kind === "term" && r.taxonomy === taxonomy), `no case for ${taxonomy}: ${advice}`).toBe(true);
  }
});

test("a static build writes list pages for every type that has pages, and none for a type without", () => {
  const listed = (type: string, count: number): ListedEntry[] => Array.from({ length: count }, (_, i) => ({ type, lang: "en", translation_group: `${type}-${i}` }));
  const english = langs.filter((lang) => lang.code === "en");
  const pages = staticTypeArchivePages([...listed("event", 11), ...listed("talk", 11)], english, undefined, modelWithTalk());
  expect(pages.map(({ path }) => path)).toEqual(["/blog/", "/events/", "/events/page/2/"]);
});

test("a first-page redirect goes to the archive's first page with a 301", () => {
  for (const line of firstPageLines(langs, terms)) {
    const [source, target, status] = line.split(" ");
    if (!source || !target || !status) throw new Error(`bad redirect line ${line}`);
    expect(status, line).toBe("301");
    expect(target, line).toBe(source.replace(/page\/1\/$/, ""));
    expect(resolveRequestPath(source, langs)).toEqual({ kind: "redirect", location: target });
  }
});

test("a static build writes a declared taxonomy's archives and their page/1/ redirect, and nothing for one without archives", () => {
  const topics: ListedTerm[] = [
    { taxonomy: "topic", slug: "climate", lang: "en", count: 11 },
    { taxonomy: "topic", slug: "klima", lang: "de", count: 1 },
    { taxonomy: "series", slug: "part-one", lang: "en", count: 11 },
    { taxonomy: "undeclared", slug: "x", lang: "en", count: 11 },
  ];
  const model = modelWithTopic();
  expect(staticTermPages(topics, langs, model).map(({ path }) => path)).toEqual(["/topics/climate/", "/topics/climate/page/2/", "/de/topics/klima/"]);
  expect(firstPageLines(langs, topics, model).filter((line) => !/^\/(de\/|pt\/br\/)?(blog|events)\//.test(line))).toEqual([
    "/topics/climate/page/1/ /topics/climate/ 301",
    "/de/topics/klima/page/1/ /de/topics/klima/ 301",
  ]);
});

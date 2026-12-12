import { expect, test } from "bun:test";
import { getStaticPaths } from "./[...path].md";
import { GET as llmsFull } from "./llms-full.txt";

// The Markdown mirrors print each entry's image links, so they read entries
// with media resolved: a link to a replaced file then names its current key.
function recordEntryReads() {
  const reads: URL[] = [];
  const original = globalThis.fetch;
  globalThis.fetch = (async (input: URL | Request | string) => {
    const url = new URL(String(input));
    if (url.pathname.endsWith("/languages")) return Response.json({ data: [{ code: "en", url_prefix: "", is_default: true, direction: "ltr" }] });
    if (url.pathname.endsWith("/settings")) return Response.json({ data: { languages: {} } });
    reads.push(url);
    return Response.json({ data: [], next_cursor: null, counts: {} });
  }) as typeof fetch;
  return { reads, restore: () => (globalThis.fetch = original) };
}

test("static Markdown mirrors and llms-full.txt read entries with media resolved", async () => {
  const { reads, restore } = recordEntryReads();
  try {
    await (getStaticPaths as unknown as () => Promise<unknown>)();
    await llmsFull({ site: new URL("https://example.test/") } as unknown as Parameters<typeof llmsFull>[0]);
  } finally {
    restore();
  }
  const entryReads = reads.filter((url) => url.pathname.endsWith("/entries"));
  expect(entryReads.length).toBeGreaterThanOrEqual(2);
  for (const url of entryReads) expect(url.searchParams.get("resolve_media")).toBe("true");
});

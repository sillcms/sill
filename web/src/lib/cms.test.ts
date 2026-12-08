import { describe, expect, test } from "bun:test";
import { ApiError } from "./api/client";
import { searchEntries, type SearchHit } from "./cms";

function recorder(status: number, payload?: unknown) {
  const calls: { url: string; init: RequestInit }[] = [];
  const fetch = (async (url: URL, init: RequestInit) => {
    calls.push({ url: url.toString(), init });
    return new Response(payload === undefined ? null : JSON.stringify(payload), { status });
  }) as unknown as typeof globalThis.fetch;
  return { calls, fetch };
}

describe("searchEntries", () => {
  test("calls the public search endpoint with the language, query and default limit", async () => {
    const hit: SearchHit = { type: "post", slug: "hello", title: "Hello", excerpt: "A hello excerpt", rank: 0.8, url: "https://example.test/blog/hello/", published_at: "2026-01-02T03:04:05Z" };
    const { calls, fetch } = recorder(200, { data: [hit] });
    const result = await searchEntries("en", "hello world", 20, fetch);
    expect(result).toEqual({ ok: true, hits: [hit] });
    const url = new URL(calls[0].url);
    expect(url.pathname).toBe("/api/public/v1/search");
    expect(url.searchParams.get("q")).toBe("hello world");
    expect(url.searchParams.get("lang")).toBe("en");
    expect(url.searchParams.get("limit")).toBe("20");
  });

  test("maps validation failure to the invalid-query state", async () => {
    const { fetch } = recorder(422, { status: 422, detail: "q has more than 12 words", code: "validation" });
    expect(await searchEntries("en", "one two three", 20, fetch)).toEqual({ ok: false, reason: "invalid" });
  });

  test.each([429, 503])("maps HTTP %i to the busy state", async (status) => {
    const { fetch } = recorder(status, { status, detail: "try later", code: "busy" });
    expect(await searchEntries("en", "hello", 20, fetch)).toEqual({ ok: false, reason: "busy" });
  });

  test("lets other API failures throw", async () => {
    const { fetch } = recorder(500, { status: 500, detail: "internal error", code: "internal" });
    const error = await searchEntries("en", "hello", 20, fetch).catch((cause: unknown) => cause);
    expect(error).toBeInstanceOf(ApiError);
  });
});

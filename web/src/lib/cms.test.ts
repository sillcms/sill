import { describe, expect, spyOn, test } from "bun:test";
import { ApiError } from "./api/client";
import { aiPolicyCacheHeaders, entries, entriesPage, previewEntry, previewTheme, previewWithTheme, loadedSettings, publishedEntry, searchEntries, siteKeyHeader, resetLastStoredAIPolicy, siteAIPolicy, siteSettings, termArchive, terms, withRequestSettings, type Entry, type SearchHit, type Term } from "./cms";
import { mustAt } from "../test-utils";
import { resolveAIPolicy } from "./aipolicy";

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
    const url = new URL(mustAt(calls, 0).url);
    expect(url.pathname).toBe("/api/public/v1/search");
    expect(url.searchParams.get("q")).toBe("hello world");
    expect(url.searchParams.get("lang")).toBe("en");
    expect(url.searchParams.get("limit")).toBe("20");
  });

  test("passes the front door's site key on to the API, and sends none without one", async () => {
    const { calls, fetch } = recorder(200, { data: [] });
    await searchEntries("en", "hello", 20, fetch, "door-key");
    await searchEntries("en", "hello", 20, fetch);
    expect(new Headers(mustAt(calls, 0).init.headers).get(siteKeyHeader)).toBe("door-key");
    expect(new Headers(mustAt(calls, 1).init.headers).get(siteKeyHeader)).toBeNull();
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

function entry(id: number): Entry {
  return {
    id: `00000000-0000-4000-8000-${String(id).padStart(12, "0")}`,
    type: "post",
    slug: `post-${id}`,
    lang: "en",
    translation_group: `group-${id}`,
    title: `Post ${id}`,
    body: [],
    seo: {},
    updated_at: "2026-01-02T03:04:05Z",
  };
}

async function withFetch(fetcher: typeof fetch, run: () => Promise<void>) {
  const original = globalThis.fetch;
  globalThis.fetch = fetcher;
  try {
    await run();
  } finally {
    globalThis.fetch = original;
  }
}

describe("keyset-backed site reads", () => {
  test("entriesPage asks for only the rows its first page shows", async () => {
    const rows = Array.from({ length: 25 }, (_, index) => entry(index));
    const calls: string[] = [];
    const fetcher = (async (input: URL | Request | string) => {
      const url = new URL(String(input));
      calls.push(url.pathname + url.search);
      const limit = Number(url.searchParams.get("limit"));
      return Response.json({ data: rows.slice(0, limit), next_cursor: "page-2", counts: { en: 25 } });
    }) as typeof fetch;

    await withFetch(fetcher, async () => {
      const page = await entriesPage("en", "post", 10, 1);
      expect(page.data.map((item) => item.slug)).toEqual(rows.slice(0, 10).map((item) => item.slug));
      expect(page.counts).toEqual({ en: 25 });
    });
    expect(calls).toHaveLength(1);
    expect(new URL(mustAt(calls, 0), "https://cms.test").searchParams.get("limit")).toBe("10");
  });

  test("a request that is given up stops reading the list", async () => {
    const visitor = new AbortController();
    let calls = 0;
    const fetcher = Object.assign(
      async (_input: URL | Request | string, init?: RequestInit) => {
        init?.signal?.throwIfAborted();
        calls += 1;
        if (calls === 2) visitor.abort();
        return Response.json({ data: [entry(calls)], next_cursor: calls < 50 ? `page-${calls + 1}` : null, counts: { en: 50 } });
      },
      { preconnect: globalThis.fetch.preconnect },
    );

    await withFetch(fetcher, async () => {
      const read = withRequestSettings(() => entries("en", "post"), visitor.signal);
      await expect(read).rejects.toThrow("aborted");
    });
    expect(calls).toBe(2);
  });

  test("entries lists a default-language entry another language borrows once", async () => {
    const english = entry(1);
    const german = { ...entry(2), lang: "de" };
    const fetcher = (async (input: URL | Request | string) => {
      const url = new URL(String(input));
      if (url.pathname.endsWith("/languages")) {
        return Response.json({ data: [{ code: "en", url_prefix: "", is_default: true, direction: "ltr" }, { code: "de", url_prefix: "de", is_default: false, direction: "ltr" }] });
      }
      const data = url.searchParams.get("lang") === "de" ? [german, english] : [english];
      return Response.json({ data, next_cursor: null, counts: { en: 1, de: 2 } });
    }) as typeof fetch;

    await withFetch(fetcher, async () => {
      expect((await entries()).map((item) => item.id).sort()).toEqual([english.id, german.id].sort());
    });
  });

  test("terms walks the public keyset pages", async () => {
    const term = (id: number): Term => ({ id: `term-${id}`, taxonomy: "tag", lang: "en", slug: `term-${String(id).padStart(3, "0")}`, name: `Term ${id}`, description: "", translation_group: `tg-${id}` });
    const rows = Array.from({ length: 101 }, (_, index) => term(index));
    const fetcher = (async (input: URL | Request | string) => {
      const url = new URL(String(input));
      if (url.pathname.endsWith("/languages")) return Response.json({ data: [{ code: "en", url_prefix: "", is_default: true, direction: "ltr" }] });
      const cursor = url.searchParams.get("cursor");
      return Response.json({ data: cursor ? rows.slice(100) : rows.slice(0, 100), next_cursor: cursor ? null : "terms-2" });
    }) as typeof fetch;

    await withFetch(fetcher, async () => {
      const all = await terms();
      expect(all).toHaveLength(101);
      expect(all.some((item) => item.slug === "term-100")).toBe(true);
    });
  });

  test("terms has the terms of declared taxonomies", async () => {
    const row = (taxonomy: string) => ({ id: taxonomy, taxonomy, lang: "en", slug: "climate", name: "Climate", description: "", translation_group: taxonomy });
    const answer = async (input: URL | Request | string) =>
      new URL(String(input)).pathname.endsWith("/languages")
        ? Response.json({ data: [{ code: "en", url_prefix: "", is_default: true, direction: "ltr" }] })
        : Response.json({ data: ["category", "tag", "topic"].map(row), next_cursor: null });
    const fetcher = Object.assign(answer, { preconnect: globalThis.fetch.preconnect });

    await withFetch(fetcher, async () => {
      expect((await terms()).map((term) => term.id)).toEqual(["category", "tag", "topic"]);
    });
  });

  test("termArchive asks for only the rows its first page shows", async () => {
    const rows = Array.from({ length: 25 }, (_, index) => entry(index));
    const calls: string[] = [];
    const fetcher = (async (input: URL | Request | string) => {
      const url = new URL(String(input));
      calls.push(url.pathname + url.search);
      const limit = Number(url.searchParams.get("limit"));
      return Response.json({
        data: rows.slice(0, limit),
        next_cursor: "page-2",
        counts: {},
        term: { id: "term-1", taxonomy: "tag", lang: "en", slug: "news", name: "News", description: "", translation_group: "tg", count: 25 },
        translations: [],
      });
    }) as typeof fetch;

    await withFetch(fetcher, async () => {
      const archive = await termArchive("tag", "en", "news", 10, 1);
      expect(archive?.entries.map((item) => item.slug)).toEqual(rows.slice(0, 10).map((item) => item.slug));
    });
    expect(calls).toHaveLength(1);
    expect(new URL(mustAt(calls, 0), "https://cms.test").searchParams.get("limit")).toBe("10");
  });

  // Answers like the public API: at most limit rows of a numbered page or after
  // the cursor, with the count of the whole list, and an error for a page past
  // the first 100,000 entries.
  function longList(total: number) {
    const row = entry(0);
    const calls: string[] = [];
    const answer = async (input: URL | Request | string) => {
      const url = new URL(String(input));
      calls.push(url.pathname + url.search);
      const limit = Number(url.searchParams.get("limit"));
      const page = Number(url.searchParams.get("page") ?? 1);
      if (page * limit > 100_000) return Response.json({ status: 422 }, { status: 422 });
      const start = Number(url.searchParams.get("cursor") ?? (page - 1) * limit);
      const end = Math.min(start + limit, total);
      const [, taxonomy, lang, slug] = /\/terms\/([^/]+)\/([^/]+)\/([^/]+)\/entries$/.exec(url.pathname) ?? [];
      return Response.json({
        data: Array.from({ length: Math.max(0, end - start) }, (_, index) => ({ ...row, id: String(start + index) })),
        next_cursor: end < total ? String(end) : null,
        ...(taxonomy
          ? { term: { id: "term-1", taxonomy, lang, slug, name: "News", description: "", translation_group: "tg", count: total }, translations: [] }
          : { counts: url.searchParams.get("counts") === "false" ? {} : { [url.searchParams.get("lang") ?? ""]: total } }),
      });
    };
    return { calls, fetcher: Object.assign(answer, { preconnect: globalThis.fetch.preconnect }) };
  }

  const listKinds: [string, (page: number) => Promise<Entry[] | undefined>][] = [
    ["blog", async (page) => (await entriesPage("en", "post", 10, page)).data],
    ["declared type", async (page) => (await entriesPage("de", "event", 10, page)).data],
    ["category", async (page) => (await termArchive("category", "en", "news", 10, page))?.entries],
    ["tag", async (page) => (await termArchive("tag", "de", "news", 10, page))?.entries],
    ["declared taxonomy", async (page) => (await termArchive("topic", "en", "news", 10, page))?.entries],
  ];
  const ids = (from: number, to: number) => Array.from({ length: to - from }, (_, index) => String(from + index));

  test.each(listKinds)("a numbered %s page reads its own rows with one request", async (_kind, read) => {
    const { calls, fetcher } = longList(4995);
    await withFetch(fetcher, async () => {
      for (const page of [1, 2, 40, 499, 500]) {
        calls.length = 0;
        expect((await read(page))?.map((item) => item.id)).toEqual(ids((page - 1) * 10, Math.min(page * 10, 4995)));
        expect(calls).toHaveLength(1);
        expect(mustAt(calls, 0)).toContain(`limit=10&page=${page}`);
      }
    });
  });

  test.each(listKinds)("a %s page past the end costs one API request", async (_kind, read) => {
    const { calls, fetcher } = longList(5000);
    await withFetch(fetcher, async () => {
      // The first page past the end, then the highest page number a path can carry.
      for (const page of [501, 999_999]) {
        calls.length = 0;
        expect(await read(page)).toEqual([]);
        expect(calls).toHaveLength(1);
      }
    });
  });

  test.each(listKinds)("a %s page further in than the API numbers pages reads on from there", async (_kind, read) => {
    const { calls, fetcher } = longList(100_215);
    await withFetch(fetcher, async () => {
      expect((await read(10_000))?.map((item) => item.id)).toEqual(ids(99_990, 100_000));
      expect(calls).toHaveLength(1);
      expect((await read(10_001))?.map((item) => item.id)).toEqual(ids(100_000, 100_010));
      expect((await read(10_022))?.map((item) => item.id)).toEqual(ids(100_210, 100_215));
    });
  });

  test("a whole list is read by cursor without its counts", async () => {
    const { calls, fetcher } = longList(250);
    await withFetch(fetcher, async () => {
      expect((await entries("en", "post")).map((item) => item.id)).toEqual(ids(0, 250));
    });
    expect(calls).toHaveLength(3);
    for (const call of calls) expect(call).toContain("counts=false");
  });

  test("publishedEntry reads embedded translations and terms", async () => {
    const value = {
      ...entry(1),
      translations: [{ lang: "de", slug: "hallo", url: "https://example.test/de/blog/hallo/" }],
      terms: [{ id: "term-1", taxonomy: "tag", slug: "news", name: "News" }],
    };
    const fetcher = (async () => Response.json({ data: value })) as unknown as typeof fetch;
    await withFetch(fetcher, async () => {
      const result = await publishedEntry("post", "en", "post-1");
      expect(result?.translations).toEqual([{ lang: "de", slug: "hallo", url: "https://example.test/de/blog/hallo/" }]);
      expect(result?.terms).toEqual([{ id: "term-1", taxonomy: "tag", slug: "news", name: "News" }]);
    });
  });
});

describe("previewTheme", () => {
  const theme = { key: "business", options: { accent: "#0057b8" } };

  test("returns the theme of a theme preview and of no other preview", async () => {
    expect(await previewTheme("lp_theme", recorder(200, { theme }).fetch)).toEqual({ state: "ok", theme });
    expect(await previewTheme("lp_entry", recorder(200, { data: entry(1) }).fetch)).toEqual({ state: "not-found" });
    expect(await previewEntry("lp_theme", recorder(200, { theme }).fetch)).toEqual({ state: "not-found" });
    expect(await previewTheme("lp_theme", recorder(401, { status: 401 }).fetch)).toEqual({ state: "signed-out" });
  });

  test("draws one request with the theme and without analytics, and leaves the next request alone", async () => {
    const saved = { languages: {}, theme: { key: "starter", options: {} }, analytics: { provider: "plausible", site_id: "a.example" } };
    const original = globalThis.fetch;
    globalThis.fetch = recorder(200, { data: saved }).fetch;
    try {
      const previewed = await withRequestSettings(() => {
        previewWithTheme(theme);
        // Astro runs the middleware again for the page the preview rewrites to.
        return withRequestSettings(async () => {
          expect(loadedSettings()).toBeUndefined();
          const settings = await siteSettings();
          expect(loadedSettings()).toEqual(settings);
          return settings;
        });
      });
      expect(previewed).toEqual({ languages: {}, theme, analytics: null });
      expect(await withRequestSettings(() => withRequestSettings(() => siteSettings()), undefined, true)).toEqual({ ...saved, analytics: null });
      expect(await withRequestSettings(() => siteSettings())).toEqual(saved);
    } finally {
      globalThis.fetch = original;
    }
  });
});

describe("previewEntry", () => {
  test("posts the token in the body, never the URL, and returns the working copy", async () => {
    const draft: Entry = { ...entry(1), title: "Draft", terms: [{ id: "t", taxonomy: "tag", slug: "news", name: "News" }] };
    const { calls, fetch } = recorder(200, { data: draft });
    const result = await previewEntry("pv_secret", fetch);
    expect(result).toEqual({ state: "ok", entry: draft, translations: [], terms: draft.terms ?? [] });
    const call = mustAt(calls, 0);
    expect(new URL(call.url).pathname).toBe("/api/public/v1/preview");
    expect(call.url).not.toContain("pv_secret");
    expect(call.init.method).toBe("POST");
    expect(JSON.parse(String(call.init.body))).toEqual({ token: "pv_secret" });
  });

  test("a release link carries every entry with its pinned content", async () => {
    const first: Entry = { ...entry(1), title: "Pinned one" };
    const second: Entry = { ...entry(2), title: "Pinned two" };
    const { fetch } = recorder(200, { data: first, entries: [first, second] });
    const result = await previewEntry("pv_release", fetch);
    expect(result).toEqual({ state: "ok", entry: first, translations: [], terms: [], releaseEntries: [first, second] });
  });

  test.each([
    [410, "expired"],
    [401, "signed-out"],
    [403, "forbidden"],
    [404, "not-found"],
  ] as const)("maps HTTP %i to the %s state", async (status, state) => {
    const { fetch } = recorder(status, { status });
    expect(await previewEntry("pv_x", fetch)).toEqual({ state });
  });

  test("throws on other failures so the front door shows the not-ready page", async () => {
    const { fetch } = recorder(500, { status: 500 });
    const error = await previewEntry("pv_x", fetch).catch((cause: unknown) => cause);
    expect(error).toBeInstanceOf(Error);
    expect(String(error)).toContain("CMS /preview: 500");
  });
});

describe("siteSettings in one request", () => {
  test("reads the settings once per request and resolves the stored AI policy from that read", async () => {
    const original = globalThis.fetch;
    const { calls, fetch } = recorder(200, { data: { languages: {}, agent_settings: { ai_policy: { ai_train: true }, ai_crawlers: { GPTBot: "block" } } } });
    globalThis.fetch = fetch;
    try {
      const policy = await withRequestSettings(async () => {
        await siteSettings();
        return siteAIPolicy();
      });
      expect(calls.length).toBe(1);
      expect(policy.stored).toBe(true);
      expect(policy.policy.train).toBe(true);
      expect(policy.policy.crawlers).toEqual({ GPTBot: "block" });

      await withRequestSettings(() => siteAIPolicy());
      expect(calls.length).toBe(2);
    } finally {
      globalThis.fetch = original;
    }
  });
});

describe("siteAIPolicy when the settings read fails", () => {
  test("serves the last stored policy, opt-outs included, after an earlier successful read", async () => {
    resetLastStoredAIPolicy();
    const original = globalThis.fetch;
    const stored = { data: { languages: {}, agent_settings: { ai_policy: { ai_train: false }, ai_crawlers: { GPTBot: "block" } } } };
    globalThis.fetch = recorder(200, stored).fetch;
    const good = await withRequestSettings(() => siteAIPolicy());
    expect(good.stored).toBe(true);

    const refuse = async (): Promise<Response> => {
      throw new Error("connection refused");
    };
    globalThis.fetch = Object.assign(refuse, { preconnect: original.preconnect });
    const warn = spyOn(console, "warn").mockImplementation(() => {});
    const prev = process.env.SITE_AI_TRAIN;
    process.env.SITE_AI_TRAIN = "yes";
    try {
      const down = await withRequestSettings(() => siteAIPolicy());
      expect(down.stored).toBe(false);
      expect(down.policy).toEqual(good.policy);
      expect(down.policy.train).toBe(false);
      expect(down.policy.crawlers).toEqual({ GPTBot: "block" });
      expect(aiPolicyCacheHeaders(down)).toEqual({ "Cache-Control": "no-store" });
      expect(warn).toHaveBeenCalledTimes(1);
    } finally {
      if (prev === undefined) delete process.env.SITE_AI_TRAIN;
      else process.env.SITE_AI_TRAIN = prev;
      globalThis.fetch = original;
      warn.mockRestore();
      resetLastStoredAIPolicy();
    }
  });

  test("a slow read from before a save does not replace a newer stored policy", async () => {
    resetLastStoredAIPolicy();
    const original = globalThis.fetch;
    const settings = (train: boolean) => ({ data: { languages: {}, agent_settings: { ai_policy: { ai_train: train } } } });
    let releaseOld: (r: Response) => void = () => {};
    const oldRead = new Promise<Response>((resolve) => {
      releaseOld = resolve;
    });
    let calls = 0;
    const ordered = async (): Promise<Response> => {
      calls += 1;
      if (calls === 1) return oldRead;
      if (calls === 2) return new Response(JSON.stringify(settings(false)), { status: 200 });
      throw new Error("connection refused");
    };
    globalThis.fetch = Object.assign(ordered, { preconnect: original.preconnect });
    const warn = spyOn(console, "warn").mockImplementation(() => {});
    let allowPolicy: () => void = () => {};
    const policyPaused = new Promise<void>((resolve) => {
      allowPolicy = resolve;
    });
    try {
      const before = withRequestSettings(async () => {
        // The HTML path reads the settings while rendering and resolves the
        // AI policy only after the page finishes.
        void siteSettings();
        await policyPaused;
        return siteAIPolicy();
      });
      const after = await withRequestSettings(() => siteAIPolicy());
      expect(after.policy.train).toBe(false);
      allowPolicy();
      releaseOld(new Response(JSON.stringify(settings(true)), { status: 200 }));
      expect((await before).policy.train).toBe(true);
      const down = await withRequestSettings(() => siteAIPolicy());
      expect(down.stored).toBe(false);
      expect(down.policy.train).toBe(false);
    } finally {
      globalThis.fetch = original;
      warn.mockRestore();
      resetLastStoredAIPolicy();
    }
  });

  test("falls back to the environment policy and warns once per request", async () => {
    resetLastStoredAIPolicy();
    const refuse = async (): Promise<Response> => {
      throw new Error("connection refused");
    };
    const fetch = spyOn(globalThis, "fetch").mockImplementation(Object.assign(refuse, { preconnect: globalThis.fetch.preconnect }));
    const warn = spyOn(console, "warn").mockImplementation(() => {});
    try {
      const results = await withRequestSettings(() => Promise.all([siteAIPolicy(), siteAIPolicy()]));
      expect(results.map((r) => r.stored)).toEqual([false, false]);
      expect(mustAt(results, 0).policy).toEqual(resolveAIPolicy(undefined));
      expect(warn).toHaveBeenCalledTimes(1);
    } finally {
      fetch.mockRestore();
      warn.mockRestore();
    }
  });
});

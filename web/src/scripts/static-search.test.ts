import { describe, expect, test } from "bun:test";
import { excerptText, summary, watchDownloads } from "./static-search";

test("summary counts the results and says when there are more than the page shows", () => {
  expect(summary(1, 1)).toBe("1 result.");
  expect(summary(20, 20)).toBe("20 results.");
  expect(summary(20, 214)).toBe("The first 20 of 214 results.");
});

test("excerptText undoes only what Pagefind escapes", () => {
  expect(excerptText("a &lt;b&gt; &amp; c")).toBe("a <b> &amp; c");
});

describe("watchDownloads", () => {
  const failuresFor = async (url: string, answer: () => Promise<Response>) => {
    let failures = 0;
    const download = watchDownloads(Object.assign(answer, { preconnect() {} }), () => failures++);
    await download(url).catch(() => undefined);
    return failures;
  };

  test("reports an index file that answers with an error or not at all", async () => {
    expect(await failuresFor("/pagefind/index/en_1.pf_index", async () => new Response("", { status: 404 }))).toBe(1);
    expect(await failuresFor("/pagefind/index/en_1.pf_index", () => Promise.reject(new TypeError("offline")))).toBe(1);
    expect(await failuresFor("/pagefind/index/en_1.pf_index", async () => new Response("ok"))).toBe(0);
  });

  test("leaves other requests of the page alone", async () => {
    expect(await failuresFor("https://plausible.io/api/event", async () => new Response("", { status: 500 }))).toBe(0);
  });
});

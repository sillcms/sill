import { expect, spyOn, test } from "bun:test";
import { themePreviewResponse, type ThemePreviewContext } from "./_preview-site";
import { withRequestSettings } from "../lib/cms";

function previewContext(rewritten: Response): ThemePreviewContext {
  return {
    params: { token: "lp_test", path: "old" },
    url: new URL("https://example.test/preview/lp_test/site/old/"),
    site: new URL("https://example.test/"),
    rewrite: async () => rewritten,
  };
}

function previewAnswer(payload: unknown, status = 200) {
  return spyOn(globalThis, "fetch").mockImplementation(
    Object.assign(async () => new Response(JSON.stringify(payload), { status }), { preconnect: globalThis.fetch.preconnect }),
  );
}

test("the preview route tells the front door whether the theme token was accepted", async () => {
  const fetch = previewAnswer({ theme: { key: "business", options: {} } });
  try {
    const response = await withRequestSettings(() => themePreviewResponse(previewContext(new Response("<html>page</html>", { headers: { "Content-Type": "text/html" } }))));
    expect(response.headers.get("X-Sill-Preview-State")).toBe("ok");
  } finally {
    fetch.mockRestore();
  }
});

test("the preview route marks an expired token before answering", async () => {
  const fetch = previewAnswer({ status: 410 }, 410);
  try {
    const response = await withRequestSettings(() => themePreviewResponse(previewContext(new Response("never", { status: 200 }))));
    expect(response.status).toBe(410);
    expect(response.headers.get("X-Sill-Preview-State")).toBe("expired");
  } finally {
    fetch.mockRestore();
  }
});

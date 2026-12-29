import { expect, test } from "bun:test";
import { fileURLToPath } from "node:url";

const script = fileURLToPath(new URL("./agent-readiness-path.ts", import.meta.url));

test("prints the language root for a post chosen as home", async () => {
  const data: Record<string, unknown> = {
    "/api/public/v1/entries": [{ type: "post", slug: "hello", lang: "de" }],
    "/api/public/v1/languages": [{ code: "de", url_prefix: "de", is_default: false }],
    "/api/public/v1/settings": { languages: { de: { home: { type: "post", slug: "hello" } } } },
  };
  using server = Bun.serve({ port: 0, fetch: (request) => Response.json({ data: data[new URL(request.url).pathname] }) });
  // Not spawnSync: it would block the server above.
  const child = Bun.spawn([process.execPath, script], { env: { ...process.env, CMS_API_URL: server.url.href }, stdout: "pipe" });

  expect(await new Response(child.stdout).text()).toBe("/de/");
  expect(await child.exited).toBe(0);
});

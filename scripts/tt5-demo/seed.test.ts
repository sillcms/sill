import { afterEach, expect, test } from "bun:test";

type Handler = (request: Request) => Response | undefined;
const servers: { stop: (force: boolean) => void }[] = [];
afterEach(() => {
  for (const server of servers.splice(0)) server.stop(true);
});

// A CMS with the given entries and menus that records every request.
function cms(content: { entries?: unknown[]; menus?: unknown[] }, override: Handler = () => undefined) {
  const requests: string[] = [];
  const server = Bun.serve({
    port: 0,
    hostname: "127.0.0.1",
    fetch(request) {
      const url = new URL(request.url);
      const path = url.pathname.replace("/api/v1/admin", "");
      requests.push(`${request.method} ${path}`);
      const answer = override(request);
      if (answer) return answer;
      if (request.method === "GET") {
        const all = path === "/entries" ? content.entries : path === "/menus" ? content.menus : [];
        return Response.json({ data: (all ?? []).slice(Number(url.searchParams.get("offset") ?? 0)) });
      }
      return Response.json({ data: { id: crypto.randomUUID(), translation_group: crypto.randomUUID() } });
    },
  });
  servers.push(server);
  return { url: `http://127.0.0.1:${server.port}`, requests, writes: () => requests.filter((line) => !line.startsWith("GET ")) };
}

async function seed(url: string, ...args: string[]) {
  const child = Bun.spawn(["bun", `${import.meta.dir}/seed.ts`, ...args], {
    env: { ...process.env, CMS_API_URL: url, CMS_ADMIN_TOKEN: "test-token" },
    stdout: "pipe",
    stderr: "pipe",
  });
  const [stdout, stderr] = await Promise.all([new Response(child.stdout).text(), new Response(child.stderr).text()]);
  return { code: await child.exited, stdout, stderr };
}

const homeDraft = { id: "draft-1", translation_group: "group-1", type: "page", slug: "home", lang: "en", status: "draft" };

test("a site with a home draft is left alone and the message says how to go on", async () => {
  const site = cms({ entries: [homeDraft] });
  const run = await seed(site.url);
  expect(site.writes()).toEqual([]);
  expect(run.code).toBe(1);
  expect(run.stderr).toContain("already has entries or menus");
  expect(run.stderr).toContain("--existing-content");
});

test("a site that has only a menu is left alone", async () => {
  const site = cms({ menus: [{ location: "main" }] });
  expect((await seed(site.url)).code).toBe(1);
  expect(site.writes()).toEqual([]);
});

test("an empty site is seeded, and --existing-content reuses what is there", async () => {
  const empty = cms({});
  expect(await seed(empty.url)).toMatchObject({ code: 0, stderr: "" });
  expect(empty.writes()).toContain("PUT /menus/main/en");

  const site = cms({ entries: [homeDraft] });
  expect((await seed(site.url, "--existing-content")).code).toBe(0);
  expect(site.writes()).toContain("POST /entries/draft-1/status");
});

test("no request follows a redirect", async () => {
  for (const method of ["GET", "POST"]) {
    const other = cms({});
    const site = cms({}, (request) =>
      request.method === method ? Response.redirect(`${other.url}${new URL(request.url).pathname}`, 307) : undefined,
    );
    expect((await seed(site.url)).code).not.toBe(0);
    expect(other.requests).toEqual([]);
  }
});

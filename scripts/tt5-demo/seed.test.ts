import { afterEach, expect, test } from "bun:test";

type Handler = (request: Request) => Response | undefined | Promise<Response | undefined>;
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
    async fetch(request) {
      const url = new URL(request.url);
      const path = url.pathname.replace("/api/v1/admin", "");
      requests.push(`${request.method} ${path}`);
      const answer = await override(request);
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
  expect(empty.writes()).toContain("POST /menus/main/en");
  expect(empty.writes()).not.toContain("PUT /menus/main/en");

  const site = cms({ entries: [homeDraft] });
  expect((await seed(site.url, "--existing-content")).code).toBe(0);
  expect(site.writes()).toContain("POST /entries/draft-1/status");
  expect(site.writes()).toContain("PUT /menus/main/en");
});

test("an unexpected list shape stops before the first write", async () => {
  for (const endpoint of ["/entries", "/menus"]) {
    const site = cms({}, (request) => {
      const path = new URL(request.url).pathname.replace("/api/v1/admin", "");
      if (request.method === "GET" && path === endpoint) return Response.json({ data: { items: [] } });
    });
    const run = await seed(site.url);
    expect(run.code).toBe(1);
    expect(run.stderr).toContain("unexpected response shape");
    expect(site.writes()).toEqual([]);
  }

  for (const endpoint of ["/media", "/terms", "/entries"]) {
    const site = cms({}, (request) => {
      const path = new URL(request.url).pathname.replace("/api/v1/admin", "");
      if (request.method === "GET" && path === endpoint) return Response.json({});
    });
    const run = await seed(site.url, "--existing-content");
    expect(run.code).toBe(1);
    expect(run.stderr).toContain("unexpected response shape");
    expect(site.writes()).toEqual([]);
  }
});

test("an existing-content row without a field the reuse map reads stops before the first write", async () => {
  const malformed: [string, unknown][] = [
    ["/media", { filename: "northern-buttercups-flowers.webp" }],
    ["/terms", { taxonomy: "category", slug: "markup" }],
    ["/entries", { type: "page", slug: "home", status: "draft" }],
  ];
  for (const [endpoint, row] of malformed) {
    const site = cms({}, (request) => {
      const url = new URL(request.url);
      const path = url.pathname.replace("/api/v1/admin", "");
      if (request.method === "GET" && path === endpoint && url.searchParams.get("offset") === "0") return Response.json({ data: [row] });
    });
    const run = await seed(site.url, "--existing-content");
    expect(run.code, endpoint).toBe(1);
    expect(run.stderr, endpoint).toContain("unexpected response shape");
    expect(site.writes(), endpoint).toEqual([]);
  }
});

test("an entry that appears after the guard is not reused or published", async () => {
  const site = cms({}, async (request) => {
    const url = new URL(request.url);
    const path = url.pathname.replace("/api/v1/admin", "");
    if (request.method === "GET" && path === "/entries" && url.searchParams.get("lang") === "en") {
      return Response.json({ data: Number(url.searchParams.get("offset") ?? 0) === 0 ? [homeDraft] : [] });
    }
    if (request.method === "POST" && path === "/entries") {
      const body: unknown = await request.json();
      if (typeof body === "object" && body !== null && "slug" in body && body.slug === "home") {
        return Response.json({ error: "conflict" }, { status: 409 });
      }
    }
  });
  const run = await seed(site.url);
  expect(run.code).toBe(1);
  expect(run.stderr).toContain("conflicting entry page/home already exists");
  expect(run.stderr).toContain("--existing-content");
  expect(site.writes()).not.toContain("POST /entries/draft-1/status");
  expect(site.writes().some((line) => line.endsWith("/menus/main/en") || line.endsWith("/menus/footer/en"))).toBe(false);
});

test("a menu that appears after the guard is not overwritten", async () => {
  const site = cms({}, (request) => {
    const path = new URL(request.url).pathname.replace("/api/v1/admin", "");
    if (request.method === "POST" && path === "/menus/main/en") return Response.json({ error: "conflict" }, { status: 409 });
  });
  const run = await seed(site.url);
  expect(run.code).toBe(1);
  expect(run.stderr).toContain("conflicting menu main/en already exists");
  expect(site.writes()).not.toContain("PUT /menus/main/en");
  expect(site.writes()).not.toContain("PUT /menus/footer/en");
  expect(site.writes()).not.toContain("POST /menus/footer/en");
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

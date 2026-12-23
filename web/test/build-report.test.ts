import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { afterEach, expect, test } from "bun:test";
import { pageReport } from "../src/lib/build-report";

const webRoot = new URL("..", import.meta.url).pathname;
const dirs: string[] = [];
afterEach(() => {
  for (const dir of dirs.splice(0)) rmSync(dir, { recursive: true, force: true });
});

// Inside web/, so the fixture sites resolve astro from its node_modules.
function tempDir(): string {
  const dir = mkdtempSync(join(webRoot, ".build-report-"));
  dirs.push(dir);
  return dir;
}

/** Builds a small site with these pages and returns the report it leaves. */
async function build(pages: Record<string, string>): Promise<{ code: number; output: string; report: unknown }> {
  const root = tempDir();
  const reportPath = join(root, "report.json");
  mkdirSync(join(root, "src/pages"), { recursive: true });
  for (const [name, source] of Object.entries(pages)) writeFileSync(join(root, "src/pages", name), source);
  writeFileSync(
    join(root, "astro.config.mjs"),
    `import { buildReport } from "../src/lib/build-report.ts";
export default { trailingSlash: "always", integrations: [buildReport(process.env.ASTRO_BUILD_REPORT)] };\n`,
  );
  const child = Bun.spawn(["bun", join(webRoot, "node_modules/astro/bin/astro.mjs"), "build", "--root", root], {
    cwd: root,
    env: { ...process.env, ASTRO_BUILD_REPORT: reportPath, ASTRO_TELEMETRY_DISABLED: "1" },
    stdout: "pipe",
    stderr: "pipe",
  });
  const [stdout, stderr, code] = await Promise.all([
    new Response(child.stdout).text(),
    new Response(child.stderr).text(),
    child.exited,
  ]);
  return { code, output: stdout + stderr, report: JSON.parse(readFileSync(reportPath, "utf8")) };
}

const fine = `<html><body><h1>Fine</h1></body></html>`;

test("the report names the page that failed, not one it printed", async () => {
  const { code, output, report } = await build({
    "a.astro": fine,
    "broken.astro": `---
console.log("12:00:00   ├─ /printed/index.html");
---
<html><body>{(() => { throw new Error("no such field"); })()}</body></html>`,
  });
  expect(output).toContain("/printed/index.html");
  expect(code).not.toBe(0);
  expect(report).toEqual({ page: "/broken/" });
}, 60_000);

test("the report names no page after a build that rendered every page", async () => {
  const { code, output, report } = await build({ "a.astro": fine });
  expect(output).toContain("/a/index.html");
  expect(code).toBe(0);
  expect(report).toEqual({ page: "" });
}, 60_000);

test("the report follows each page while it renders", async () => {
  const reportPath = join(tempDir(), "report.json");
  const page = () => JSON.parse(readFileSync(reportPath, "utf8")).page;
  const report = pageReport(reportPath);

  const response = await report("http://localhost/%D7%A9%D7%9C%D7%95%D7%9D/", async () => {
    expect(page()).toBe("/שלום/");
    return new Response("ok", { headers: { "X-Kept": "1" } });
  });
  expect(response instanceof Response && response.headers.get("X-Kept")).toBe("1");
  expect(page()).toBe("");

  const broken = new ReadableStream({
    pull() {
      throw new Error("failed while streaming");
    },
  });
  await expect(report("http://localhost/stream/", async () => new Response(broken))).rejects.toThrow("failed while streaming");
  expect(page()).toBe("/stream/");
});

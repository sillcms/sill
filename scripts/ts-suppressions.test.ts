import { afterEach, expect, test } from "bun:test";
import { copyFileSync, mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { execFileSync, spawnSync } from "node:child_process";
import { fileURLToPath } from "node:url";

const script = fileURLToPath(new URL("./ts-suppressions.sh", import.meta.url));
const dirs: string[] = [];

afterEach(() => {
  for (const dir of dirs.splice(0)) rmSync(dir, { recursive: true, force: true });
});

function repo(files: Record<string, string>) {
  const dir = mkdtempSync(join(tmpdir(), "ts-suppressions-test-"));
  dirs.push(dir);
  mkdirSync(join(dir, "scripts"));
  copyFileSync(script, join(dir, "scripts/ts-suppressions.sh"));
  for (const [file, text] of Object.entries(files)) {
    mkdirSync(join(dir, file, ".."), { recursive: true });
    writeFileSync(join(dir, file), text);
  }
  execFileSync("git", ["init", "-q"], { cwd: dir });
  execFileSync("git", ["add", "."], { cwd: dir });
  const result = spawnSync("bash", ["scripts/ts-suppressions.sh"], { cwd: dir, encoding: "utf8" });
  return { status: result.status, output: result.stderr };
}

test("allows expect-error in tests and nocheck in generated files", () => {
  const r = repo({
    "web/src/a.test.ts": "// @ts-expect-error wrong role\n",
    "admin/src/routeTree.gen.ts": "// @ts-nocheck\n",
  });
  expect(r.status).toBe(0);
});

test("fails on ts-ignore anywhere and suppressions in source files", () => {
  const r = repo({
    "web/src/a.test.ts": "// @ts-ignore\n",
    "admin/src/page.tsx": "// @ts-expect-error\n",
    "web/src/lib.ts": "// @ts-nocheck\n",
    "web/test/hidden.ts": "// @ts-ignore\n",
    "admin/vite.config.ts": "// @ts-expect-error\n",
    "web/src/allowed.test.ts:evil.ts": "// @ts-expect-error\n",
  });
  expect(r.status).toBe(1);
  expect(r.output).toContain("web/test/hidden.ts");
  expect(r.output).toContain("admin/vite.config.ts");
  expect(r.output).toContain("web/src/allowed.test.ts:evil.ts");
  expect(r.output).toContain("web/src/a.test.ts");
  expect(r.output).toContain("admin/src/page.tsx");
  expect(r.output).toContain("web/src/lib.ts");
});

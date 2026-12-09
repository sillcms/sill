import { afterEach, describe, expect, test } from "bun:test";
import { copyFileSync, mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { execFileSync, spawnSync } from "node:child_process";
import { fileURLToPath } from "node:url";

const script = fileURLToPath(new URL("./review-context.sh", import.meta.url));
const dirs: string[] = [];

afterEach(() => {
  for (const dir of dirs.splice(0)) rmSync(dir, { recursive: true, force: true });
});

function git(cwd: string, args: string[]) {
  return execFileSync("git", args, { cwd, encoding: "utf8", stdio: ["ignore", "pipe", "ignore"] });
}

function run(cwd: string, args: string[]) {
  const result = spawnSync(join(cwd, "scripts/review-context.sh"), args, { cwd, encoding: "utf8" });
  return { status: result.status, output: `${result.stdout}${result.stderr}` };
}

function fixture() {
  const dir = mkdtempSync(join(tmpdir(), "review-context-test-"));
  dirs.push(dir);
  const repo = join(dir, "repo");
  mkdirSync(repo, { recursive: true });
  git(repo, ["init", "-b", "main"]);
  git(repo, ["config", "user.name", "Test User"]);
  git(repo, ["config", "user.email", "test@example.test"]);
  writeFileSync(join(repo, "README.md"), "base\n");
  git(repo, ["add", "."]);
  git(repo, ["commit", "-m", "base"]);
  const base = git(repo, ["rev-parse", "HEAD"]).trim();

  const changed = [
    "api/internal/httpapi/testdata/routes.golden",
    "api/internal/content/entries.go",
    "api/internal/db/migrations/00002_change.sql",
    "web/src/pages/index.astro",
    "admin/src/routes/index.tsx",
    "docs/reference/api.md",
    "scripts/other.sh",
  ];
  for (const file of changed) {
    mkdirSync(join(repo, file, ".."), { recursive: true });
    writeFileSync(join(repo, file), "changed\n");
  }
  mkdirSync(join(repo, "scripts"), { recursive: true });
  copyFileSync(script, join(repo, "scripts/review-context.sh"));
  git(repo, ["add", "."]);
  git(repo, ["commit", "-m", "Review me (#76) (#136)"]);
  const head = git(repo, ["rev-parse", "HEAD"]).trim();
  return { repo, base, head };
}

describe("review-context.sh", () => {
  test("rejects missing arguments as a usage error", () => {
    const result = spawnSync(script, [], { encoding: "utf8" });
    expect(result.status).toBe(2);
    expect(`${result.stdout}${result.stderr}`).toContain("usage: scripts/review-context.sh <base> <head>");
  });

  test("prints grouped files, the linked issue and golden status", () => {
    const { repo, base, head } = fixture();
    const result = run(repo, [base, head]);
    expect(result.status).toBe(0);
    expect(result.output).toContain("linked issue: #76");
    expect(result.output).toContain("diff stat:");
    expect(result.output).toContain("  Go:\n    api/internal/content/entries.go");
    expect(result.output).toContain("  migrations:\n    api/internal/db/migrations/00002_change.sql");
    expect(result.output).toContain("  web:\n    web/src/pages/index.astro");
    expect(result.output).toContain("  admin:\n    admin/src/routes/index.tsx");
    expect(result.output).toContain("  docs:\n    docs/reference/api.md");
    expect(result.output).toContain("routes golden changed: yes");
    expect(result.output).toContain("route guards golden changed: no");
  });

  test("fails when the range has no changes", () => {
    const { repo, base } = fixture();
    const result = run(repo, [base, base]);
    expect(result.status).toBe(1);
    expect(result.output).toContain("no changes");
  });
});

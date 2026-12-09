import { afterEach, describe, expect, test } from "bun:test";
import { copyFileSync, mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { execFileSync, spawnSync } from "node:child_process";
import { fileURLToPath } from "node:url";

const landScript = fileURLToPath(new URL("./land.sh", import.meta.url));
const dirs: string[] = [];

function git(cwd: string, args: string[]) {
  return execFileSync("git", args, { cwd, encoding: "utf8", stdio: ["ignore", "pipe", "ignore"] });
}

function configure(cwd: string) {
  git(cwd, ["config", "user.name", "Test User"]);
  git(cwd, ["config", "user.email", "test@example.test"]);
}

function runLand(cwd: string, args: string[] = [], script = landScript) {
  const result = spawnSync(script, args, { cwd, encoding: "utf8" });
  return {
    status: result.status,
    output: `${result.stdout}${result.stderr}`,
  };
}

function fixture() {
  const dir = mkdtempSync(join(tmpdir(), "land-test-"));
  dirs.push(dir);
  const origin = join(dir, "origin.git");
  const seed = join(dir, "seed");
  mkdirSync(seed, { recursive: true });
  git(seed, ["init", "-b", "main"]);
  configure(seed);
  mkdirSync(join(seed, "api/internal/testdb"), { recursive: true });
  writeFileSync(join(seed, "api/internal/testdb/testdb.go"), "package testdb\n// base\n");
  writeFileSync(join(seed, "scripts-check-placeholder"), "");
  git(seed, ["add", "."]);
  git(seed, ["commit", "-m", "base"]);
  execFileSync("git", ["init", "--bare", "-b", "main", origin], { encoding: "utf8", stdio: ["ignore", "pipe", "ignore"] });
  git(seed, ["remote", "add", "origin", origin]);
  git(seed, ["push", "-u", "origin", "main"]);

  for (const name of ["work", "other"]) {
    execFileSync("git", ["clone", origin, join(dir, name)], { encoding: "utf8", stdio: ["ignore", "pipe", "ignore"] });
    configure(join(dir, name));
  }

  const work = join(dir, "work");
  mkdirSync(join(work, "scripts"), { recursive: true });
  copyFileSync(landScript, join(work, "scripts/land.sh"));
  mkdirSync(join(work, "skills/landing-branches/scripts"), { recursive: true });
  copyFileSync(fileURLToPath(new URL("../skills/landing-branches/scripts/check-merge-resolution.sh", import.meta.url)), join(work, "skills/landing-branches/scripts/check-merge-resolution.sh"));
  writeFileSync(join(work, "scripts/check.sh"), "#!/usr/bin/env bash\necho 'check: ok'\n", { mode: 0o755 });
  return { dir, work, other: join(dir, "other") };
}

describe("land.sh", () => {
  test("rejects arguments as a usage error", () => {
    const result = runLand(process.cwd(), ["extra"]);
    expect(result.status).toBe(2);
    expect(result.output).toContain("usage: scripts/land.sh");
  });

  test("groups conflicts, catches leftover markers, then passes a resolved merge", () => {
    const { work, other } = fixture();
    writeFileSync(join(work, "api/internal/testdb/testdb.go"), "package testdb\n// branch\n");
    git(work, ["add", "."]);
    git(work, ["commit", "-m", "branch change"]);
    writeFileSync(join(other, "api/internal/testdb/testdb.go"), "package testdb\n// main\n");
    git(other, ["add", "."]);
    git(other, ["commit", "-m", "main change"]);
    git(other, ["push", "origin", "main"]);

    const workScript = join(work, "scripts/land.sh");
    let result = runLand(work, [], workScript);
    expect(result.status).toBe(1);
    expect(result.output).toContain("testdb TRUNCATE list");
    expect(result.output).toContain("api/internal/testdb/testdb.go");

    git(work, ["add", "api/internal/testdb/testdb.go"]);
    result = runLand(work, [], workScript);
    expect(result.status).toBe(1);
    expect(result.output).toContain("leftover conflict marker");

    writeFileSync(join(work, "api/internal/testdb/testdb.go"), "package testdb\n// base\n// branch\n// main\n");
    git(work, ["add", "api/internal/testdb/testdb.go"]);
    result = runLand(work, [], workScript);
    expect(result.status).toBe(0);
    expect(result.output).toContain("land: check ok");
    expect(result.output).toContain("state=resolution-ready");
  });
});

afterEach(() => {
  for (const dir of dirs.splice(0)) rmSync(dir, { recursive: true, force: true });
});

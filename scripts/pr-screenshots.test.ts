import { afterEach, expect, test } from "bun:test";
import { chmodSync, copyFileSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { execFileSync, spawnSync } from "node:child_process";
import { fileURLToPath } from "node:url";

const script = fileURLToPath(new URL("./pr-screenshots.sh", import.meta.url));
const dirs: string[] = [];

afterEach(() => {
  for (const dir of dirs.splice(0)) rmSync(dir, { recursive: true, force: true });
});

// A fake bunx stands in for Playwright: it logs each screenshot call and writes the URL into the
// output file, so the test needs no browser.
const fakeBunx = `#!/usr/bin/env bash
[ "$2" = screenshot ] || exit 0
echo "$*" >>"$CALLS"
args=("$@")
printf '%s' "\${args[$#-2]}" >"\${args[$#-1]}"
`;

function git(cwd: string, ...args: string[]) {
  return execFileSync("git", args, { cwd, encoding: "utf8" });
}

// run copies the script outside any scripts/ folder and runs it from a checkout whose origin is a
// local bare repository, so the publish step runs without touching GitHub.
function run(list: string, ...flags: string[]) {
  const dir = mkdtempSync(join(tmpdir(), "pr-screenshots-test-"));
  dirs.push(dir);
  const bin = join(dir, "bin");
  mkdirSync(bin);
  writeFileSync(join(bin, "bunx"), fakeBunx);
  chmodSync(join(bin, "bunx"), 0o755);
  copyFileSync(script, join(dir, "pr-screenshots.sh"));
  const origin = join(dir, "origin.git");
  git(dir, "init", "-q", "--bare", origin);
  const checkout = join(dir, "checkout");
  mkdirSync(checkout);
  git(checkout, "init", "-q");
  git(checkout, "remote", "add", "origin", origin);
  mkdirSync(join(checkout, "designs"));
  writeFileSync(join(checkout, "designs/entries.png"), "design image");
  writeFileSync(join(checkout, "shots.txt"), list);
  const calls = join(dir, "calls.txt");
  writeFileSync(calls, "");
  const result = spawnSync("bash", [join(dir, "pr-screenshots.sh"), ...flags, "7", "shots.txt"], {
    cwd: checkout,
    encoding: "utf8",
    env: { ...process.env, PATH: `${bin}:${process.env.PATH}`, CALLS: calls, GIT_AUTHOR_NAME: "t", GIT_AUTHOR_EMAIL: "t@example.com", GIT_COMMITTER_NAME: "t", GIT_COMMITTER_EMAIL: "t@example.com" },
  });
  const published = result.status === 0 ? git(origin, "ls-tree", "-r", "--name-only", "pr-screenshots").trim().split("\n") : [];
  const show = (path: string) => git(origin, "show", `pr-screenshots:${path}`);
  return { status: result.status, stdout: result.stdout, stderr: result.stderr, calls: readFileSync(calls, "utf8"), published, show };
}

test("a copy outside scripts/ publishes from the checkout it runs in", () => {
  const r = run("home public http://localhost:8080/ Home page\n");
  expect(r.stderr).not.toContain("usage");
  expect(r.status).toBe(0);
  expect(r.published).toEqual(["pr-7/home-desktop.png", "pr-7/home-mobile.png"]);
  expect(r.stdout).toContain("| Desktop (1440×900) | Mobile (390×844) |");
  expect(r.calls).toContain("--color-scheme light");
});

test("--color-scheme dark captures dark and names the images -dark", () => {
  const r = run("home public http://localhost:8080/ Home page\n", "--color-scheme", "dark");
  expect(r.status).toBe(0);
  expect(r.calls).toContain("--color-scheme dark");
  expect(r.calls).not.toContain("--color-scheme light");
  expect(r.published).toEqual(["pr-7/home-desktop-dark.png", "pr-7/home-mobile-dark.png"]);
  expect(r.stdout).toContain("/pr-7/home-desktop-dark.png");
});

test("rejects an unknown color scheme", () => {
  const r = run("home public http://localhost:8080/ Home page\n", "--color-scheme", "sepia");
  expect(r.status).toBe(2);
});

test("a row with a design prints a Claude design | Built table", () => {
  const r = run(
    [
      "entries public http://localhost:8080/entries design=designs/entries.png Entries list",
      "board public http://localhost:8080/ design=http://localhost:9000/Main.dc.html Home page",
    ].join("\n") + "\n",
  );
  expect(r.status).toBe(0);
  expect(r.stdout).toContain("**Entries list**\n\n| Claude design | Built |");
  expect(r.stdout).toContain('src="https://raw.githubusercontent.com/sillcms/sill/pr-screenshots/pr-7/entries-desktop-design.png" alt="Entries list, Claude design, desktop"');
  expect(r.stdout).toContain('alt="Entries list, desktop"');
  expect(r.stdout).not.toContain("design=");
  expect(r.show("pr-7/entries-mobile-design.png")).toBe("design image");
  expect(r.show("pr-7/board-mobile-design.png")).toBe("http://localhost:9000/Main.dc.html");
  expect(r.calls).toContain("--viewport-size 390,844 http://localhost:9000/Main.dc.html");
});

test("rejects a design file that does not exist", () => {
  const r = run("entries public http://localhost:8080/ design=designs/missing.png Entries\n");
  expect(r.status).toBe(2);
  expect(r.stderr).toContain("design file not found");
});

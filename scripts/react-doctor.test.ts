import { afterEach, expect, test } from "bun:test";
import { chmodSync, copyFileSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { execFileSync, spawnSync } from "node:child_process";
import { fileURLToPath } from "node:url";

const script = fileURLToPath(new URL("./react-doctor.sh", import.meta.url));
const dirs: string[] = [];

afterEach(() => {
  for (const dir of dirs.splice(0)) rmSync(dir, { recursive: true, force: true });
});

// A fake bunx stands in for React Doctor: it records its arguments, prints the finding and exits
// the way --blocking error does (1 on an error, 0 on warnings only), so no network is needed.
function run(finding: "error" | "warning", opts: { base?: string } = {}) {
  const dir = mkdtempSync(join(tmpdir(), "react-doctor-test-"));
  dirs.push(dir);
  mkdirSync(join(dir, "scripts"));
  mkdirSync(join(dir, "bin"));
  copyFileSync(script, join(dir, "scripts/react-doctor.sh"));
  writeFileSync(
    join(dir, "bin/bunx"),
    `#!/usr/bin/env bash
printf '%s\\n' "$@" > "${dir}/args"
blocking=""
prev=""
for a in "$@"; do [ "$prev" = --blocking ] && blocking=$a; prev=$a; done
if [ "${finding}" = error ]; then echo "✖ Ref mutated during render"; [ "$blocking" = error ] && exit 1; exit 0; fi
echo "⚠ Autofocus on an element"; exit 0
`,
  );
  chmodSync(join(dir, "bin/bunx"), 0o755);
  execFileSync("git", ["init", "-q"], { cwd: dir });
  execFileSync("git", ["-c", "user.email=t@t", "-c", "user.name=t", "commit", "-q", "--allow-empty", "-m", "x"], { cwd: dir });
  execFileSync("git", ["update-ref", "refs/remotes/origin/main", "HEAD"], { cwd: dir });
  const env: Record<string, string | undefined> = { ...process.env, PATH: `${join(dir, "bin")}:${process.env.PATH}` };
  delete env.REACT_DOCTOR_BASE;
  if (opts.base) env.REACT_DOCTOR_BASE = opts.base;
  const result = spawnSync("bash", ["scripts/react-doctor.sh"], { cwd: dir, encoding: "utf8", env });
  const args = readFileSync(join(dir, "args"), "utf8").trim().split("\n");
  return { status: result.status, output: result.stdout + result.stderr, args };
}

test("fails on an error finding", () => {
  const r = run("error");
  expect(r.status).toBe(1);
  expect(r.output).toContain("Ref mutated during render");
});

test("passes on warnings only", () => {
  const r = run("warning");
  expect(r.status).toBe(0);
  expect(r.output).toContain("Autofocus on an element");
});

test("pins the version, keeps code off the score service and scans changes against the base", () => {
  const r = run("warning");
  expect(r.args[0]).toBe("react-doctor@0.9.21");
  expect(r.args).toContain("--no-score");
  expect(r.args).toContain("--no-supply-chain");
  expect(r.args.join(" ")).toContain("--scope changed --base origin/main");
});

test("scans all of admin when the base ref is missing", () => {
  const r = run("error", { base: "origin/nope" });
  expect(r.status).toBe(1);
  expect(r.args.join(" ")).toContain("--scope full");
  expect(r.args).not.toContain("changed");
  expect(r.output).toContain("origin/nope not found");
});

import { afterEach, describe, expect, test } from "bun:test";
import { copyFileSync, mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { spawnSync } from "node:child_process";
import { fileURLToPath } from "node:url";

const script = fileURLToPath(new URL("./bench.sh", import.meta.url));
const dirs: string[] = [];

afterEach(() => {
  for (const dir of dirs.splice(0)) rmSync(dir, { recursive: true, force: true });
});

function fixture() {
  const dir = mkdtempSync(join(tmpdir(), "bench-test-"));
  dirs.push(dir);
  const repo = join(dir, "repo");
  mkdirSync(join(repo, "scripts"), { recursive: true });
  mkdirSync(join(repo, "api"), { recursive: true });
  copyFileSync(script, join(repo, "scripts/bench.sh"));
  const bin = join(dir, "bin");
  mkdirSync(bin);
  writeFileSync(join(bin, "go"), `#!/usr/bin/env bash
set -euo pipefail
if [ "\$1" = test ]; then
  echo 'goos: darwin'
  echo 'goarch: arm64'
  echo 'pkg: fake'
  for i in 1 2 3 4 5 6 7 8 9 10; do
    printf 'BenchmarkThing-8\\t1000\\t%s ns/op\\t200 B/op\\t2 allocs/op\\n' "\${FAKE_NS:-1000}"
  done
elif [ "\$1" = run ]; then
  cat <<'OUT'
goos: darwin
goarch: arm64
pkg: fake
,old.txt,,new.txt,,,
,sec/op,CI,sec/op,CI,vs base,P
Thing-8,1e-6,1%,9e-7,1%,-10.00%,p=0.000 n=10
geomean,1e-6,,9e-7,,-10.00%,

,old.txt,,new.txt,,,
,B/op,CI,B/op,CI,vs base,P
Thing-8,200,0%,200,0%,~,p=1.000 n=10
OUT
fi
`, { mode: 0o755 });
  return { repo, bin };
}

function run(repo: string, bin: string, args: string[]) {
  const result = spawnSync(join(repo, "scripts/bench.sh"), args, {
    cwd: repo,
    encoding: "utf8",
    env: { ...process.env, PATH: `${bin}:${process.env.PATH}` },
  });
  return { status: result.status, output: `${result.stdout}${result.stderr}` };
}

describe("bench.sh", () => {
  test("rejects a bad mode as a usage error", () => {
    const result = spawnSync(script, ["./internal/x", "BenchmarkX", "wrong"], { encoding: "utf8" });
    expect(result.status).toBe(2);
    expect(`${result.stdout}${result.stderr}`).toContain("usage: scripts/bench.sh <pkg> <BenchmarkName> baseline|compare");
  });

  test("requires a baseline before compare", () => {
    const { repo, bin } = fixture();
    const result = run(repo, bin, ["./internal/sitecache", "BenchmarkThing", "compare"]);
    expect(result.status).toBe(1);
    expect(result.output).toContain("run baseline first");
  });

  test("records a baseline and prints only significant comparison rows", () => {
    const { repo, bin } = fixture();
    let result = run(repo, bin, ["./internal/sitecache", "BenchmarkThing", "baseline"]);
    expect(result.status).toBe(0);
    expect(result.output).toContain("bench: baseline ok rows=10");

    result = run(repo, bin, ["./internal/sitecache", "BenchmarkThing", "compare"]);
    expect(result.status).toBe(0);
    expect(result.output).toContain("sec/op,Thing-8");
    expect(result.output).not.toContain("B/op,Thing-8");
    expect(result.output).not.toContain("~");
    expect(result.output).toContain("bench: compare significant=1");
  });
});

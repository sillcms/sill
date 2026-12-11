// Runs the vs script against a fake checkout, a fake docker that only logs its psql calls, and fake
// servers, so the database guard and the failed-start cleanup are checked without Postgres or a build.
import { afterEach, beforeEach, describe, expect, test } from "bun:test";
import { chmodSync, existsSync, mkdirSync, mkdtempSync, readFileSync, realpathSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";

const vs = join(import.meta.dir, "vs");
let t: string;
let repo: string;

function script(path: string, body: string) {
  writeFileSync(path, `#!/bin/bash\n${body}\n`);
  chmodSync(path, 0o755);
}

function key(): string {
  return new Bun.CryptoHasher("sha256").update(repo).digest("hex").slice(0, 16);
}

const base = () => join(t, "tmp", "sill-verify", key());
const db = () => `cms_dev_${key()}`;
const dockerLog = () => (existsSync(join(t, "docker.log")) ? readFileSync(join(t, "docker.log"), "utf8") : "");

function runVs(...args: string[]) {
  const out = Bun.spawnSync(["bash", vs, ...args], {
    cwd: repo,
    env: { ...process.env, PATH: `${join(t, "bin")}:${process.env.PATH}`, TMPDIR: join(t, "tmp") },
  });
  return { code: out.exitCode, out: out.stdout.toString() + out.stderr.toString() };
}

beforeEach(() => {
  t = realpathSync(mkdtempSync(join(tmpdir(), "vs-shell-")));
  repo = join(t, "repo");
  mkdirSync(join(repo, "api", "cmd", "server"), { recursive: true });
  writeFileSync(join(repo, "api", "cmd", "server", "main.go"), "package main\n");
  Bun.spawnSync(["git", "init", "-q", repo]);
  Bun.spawnSync(["git", "-C", repo, "-c", "user.email=t@t", "-c", "user.name=t", "commit", "-q", "--allow-empty", "-m", "x"]);
  mkdirSync(join(t, "bin"));
  mkdirSync(join(t, "tmp"));
  // The database exists when FAKE_DB has been touched; every psql call is logged.
  script(
    join(t, "bin", "docker"),
    `echo "$*" >>"${t}/docker.log"\ncase "$*" in *"SELECT 1"*) [ -f "${t}/FAKE_DB" ] && echo 1 ;; esac\nexit 0`,
  );
});

afterEach(() => {
  Bun.spawnSync(["pkill", "-f", join(t, "bin")]);
  rmSync(t, { recursive: true, force: true });
});

describe("vs down", () => {
  test("refuses to drop a database with no ownership record", () => {
    writeFileSync(join(t, "FAKE_DB"), "");
    const r = runVs("down");
    expect(r.code).not.toBe(0);
    expect(r.out).toContain("no ownership record");
    expect(dockerLog()).not.toContain("DROP");
  });

  test("refuses when the record names another checkout", () => {
    writeFileSync(join(t, "FAKE_DB"), "");
    mkdirSync(base(), { recursive: true });
    writeFileSync(join(base(), "owner.json"), JSON.stringify({ database: db(), root: "/somewhere/else" }));
    expect(runVs("down").code).not.toBe(0);
    expect(dockerLog()).not.toContain("DROP");
  });

  test("drops the database its record names for this checkout", () => {
    writeFileSync(join(t, "FAKE_DB"), "");
    mkdirSync(base(), { recursive: true });
    writeFileSync(join(base(), "owner.json"), JSON.stringify({ database: db(), root: repo }));
    const r = runVs("down");
    expect(r.code, r.out).toBe(0);
    expect(dockerLog()).toContain(`DROP DATABASE IF EXISTS ${db()} WITH (FORCE)`);
    expect(existsSync(join(base(), "owner.json"))).toBe(false);
  });
});

describe("vs up", () => {
  test("a failed start stops what it started and leaves no stack", () => {
    const bin = join(t, "bin");
    // go build writes a server that exits at once, so the API never becomes ready.
    script(join(bin, "go"), `while [ "$#" -gt 0 ]; do [ "$1" = -o ] && { printf '#!/bin/bash\\nexit 1\\n' >"$2"; chmod +x "$2"; }; shift; done`);
    script(join(bin, "hold"), "while :; do sleep 1; done");
    for (const app of ["web", "admin"]) {
      mkdirSync(join(repo, app));
      writeFileSync(join(repo, app, "package.json"), JSON.stringify({ name: app, private: true, scripts: { dev: `${join(bin, "hold")} ${app}` } }));
    }
    const pw = join(t, "tmp", "sill-verify", "tools", "node_modules", "playwright");
    mkdirSync(pw, { recursive: true });
    writeFileSync(join(pw, "package.json"), JSON.stringify({ name: "playwright", main: "index.js" }));
    writeFileSync(join(pw, "cli.js"), "");
    writeFileSync(join(pw, "index.js"), `exports.chromium = { executablePath: () => ${JSON.stringify(join(bin, "chrome"))} };`);
    script(join(bin, "chrome"), "while :; do sleep 1; done");

    const r = runVs("up");
    expect(r.code).not.toBe(0);
    expect(r.out).toContain("API not ready");
    const left = Bun.spawnSync(["pgrep", "-f", bin]).stdout.toString().trim();
    expect(left, `still running: ${left}\n${r.out}`).toBe("");
    expect(existsSync(join(base(), "stack"))).toBe(false);
    expect(existsSync(join(base(), "failed-up", "api.log"))).toBe(true);
    expect(dockerLog()).toContain(`CREATE DATABASE ${db()}`);
    expect(dockerLog()).toContain(`DROP DATABASE IF EXISTS ${db()} WITH (FORCE)`);
  }, 60_000);
});

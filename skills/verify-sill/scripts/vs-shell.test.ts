// Runs the vs script against a fake checkout, a fake docker that only logs its psql calls, and fake
// servers, so the database guard and the failed-start cleanup are checked without Postgres or a build.
import { afterEach, beforeEach, describe, expect, test } from "bun:test";
import { chmodSync, existsSync, mkdirSync, mkdtempSync, readFileSync, realpathSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";

const vs = join(import.meta.dir, "vs");
let t: string;
let repo: string;
let tmp: string;

function script(path: string, body: string) {
  writeFileSync(path, `#!/bin/bash\n${body}\n`);
  chmodSync(path, 0o755);
}

function key(): string {
  return new Bun.CryptoHasher("sha256").update(repo).digest("hex").slice(0, 16);
}

const base = () => join(tmp, "sill-verify", key());
const db = () => `cms_dev_${key()}`;
const dockerLog = () => (existsSync(join(t, "docker.log")) ? readFileSync(join(t, "docker.log"), "utf8") : "");

function runVs(...args: string[]) {
  const out = Bun.spawnSync(["bash", vs, ...args], {
    cwd: repo,
    env: { ...process.env, PATH: `${join(t, "bin")}:${process.env.PATH}`, TMPDIR: tmp },
  });
  return { code: out.exitCode, out: out.stdout.toString() + out.stderr.toString() };
}

function makeRepo(dir: string) {
  repo = dir;
  mkdirSync(join(repo, "api", "cmd", "server"), { recursive: true });
  writeFileSync(join(repo, "api", "cmd", "server", "main.go"), "package main\n");
  Bun.spawnSync(["git", "init", "-q", repo]);
  Bun.spawnSync(["git", "-C", repo, "-c", "user.email=t@t", "-c", "user.name=t", "commit", "-q", "--allow-empty", "-m", "x"]);
}

// Fakes the builds, the web and admin dev servers, Playwright and Chromium; with readyAPI the API and
// every readiness probe answer, otherwise the API exits at once.
function fakeStack(readyAPI: boolean) {
  const bin = join(t, "bin");
  script(join(bin, "hold"), "while :; do sleep 1; done");
  // The ready server keeps ./server in its command line, as the real binary does, so down knows it.
  const server = readyAPI ? `exec bash -c "while :; do sleep 1; done" ./server ${t}` : "exit 1";
  script(join(bin, "go"), `while [ "$#" -gt 0 ]; do [ "$1" = -o ] && { printf '#!/bin/bash\\n${server}\\n' >"$2"; chmod +x "$2"; }; shift; done`);
  for (const app of ["web", "admin"]) {
    mkdirSync(join(repo, app));
    writeFileSync(join(repo, app, "package.json"), JSON.stringify({ name: app, private: true, scripts: { dev: `${join(bin, "hold")} ${app}` } }));
  }
  const pw = join(tmp, "sill-verify", "tools", "node_modules", "playwright");
  mkdirSync(pw, { recursive: true });
  writeFileSync(join(pw, "package.json"), JSON.stringify({ name: "playwright", main: "index.js" }));
  writeFileSync(join(pw, "cli.js"), "");
  writeFileSync(join(pw, "index.js"), `exports.chromium = { executablePath: () => ${JSON.stringify(join(bin, "chrome"))} };`);
  script(join(bin, "chrome"), "while :; do sleep 1; done");
  if (readyAPI) {
    script(join(bin, "curl"), "exit 0");
    // Seeding needs a real API; every other bun call goes to the real bun.
    script(join(bin, "bun"), `[ "\${2:-}" = seed ] && exit 0\nexec ${JSON.stringify(process.execPath)} "$@"`);
  }
}

beforeEach(() => {
  t = realpathSync(mkdtempSync(join(tmpdir(), "vs-shell-")));
  makeRepo(join(t, "repo"));
  tmp = join(t, "tmp");
  mkdirSync(join(t, "bin"));
  mkdirSync(tmp);
  // The database exists when FAKE_DB has been touched; every psql call is logged.
  script(
    join(t, "bin", "docker"),
    `echo "$*" >>"${t}/docker.log"\ncase "$*" in *"SELECT 1"*) [ -f "${t}/FAKE_DB" ] && echo 1 ;; esac\nexit 0`,
  );
});

afterEach(() => {
  Bun.spawnSync(["pkill", "-f", t]);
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
    fakeStack(false);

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

describe("vs up and down with an awkward path", () => {
  test("write a run.json that parses and that down reads", () => {
    const bin = join(t, "bin");
    // A backslash only in the checkout: bun reads a backslash in an entry point's path as a separator,
    // so it can't run the tools under such a TMPDIR at all.
    makeRepo(join(t, 'we"ird\\path $x', "repo"));
    tmp = join(t, 'tm"p $x');
    mkdirSync(tmp);
    fakeStack(true);

    const up = runVs("up");
    expect(up.code, up.out).toBe(0);
    const run = JSON.parse(readFileSync(join(base(), "stack", "run.json"), "utf8"));
    expect(run.root).toBe(repo);
    expect(run.root).toContain('"');
    expect(run.root).toContain("\\");
    expect(run.evidence).toBe(join(base(), "evidence"));
    expect(run.database).toBe(db());
    for (const name of ["api", "web", "admin", "chrome"]) expect(Number.isInteger(run.pids[name]), name).toBe(true);

    const down = runVs("down");
    expect(down.code, down.out).toBe(0);
    const left = Bun.spawnSync(["pgrep", "-f", bin]).stdout.toString().trim();
    expect(left, `still running: ${left}\n${down.out}`).toBe("");
    // down found the PIDs through run.json: none of them is still alive.
    for (const pid of Object.values(run.pids) as number[]) expect(Bun.spawnSync(["kill", "-0", String(pid)]).exitCode, String(pid)).not.toBe(0);
    expect(existsSync(join(base(), "stack"))).toBe(false);
  }, 60_000);
});

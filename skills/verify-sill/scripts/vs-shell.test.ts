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
  return runVsEnv({}, ...args);
}

function fixtureEnv() {
  return {
    VS_TEST_BIN: join(t, "bin"),
    VS_TEST_BUN: process.execPath,
    VS_TEST_LISTENER: join(t, "bin", "listener.js"),
    VS_TEST_CHROME: join(t, "bin", "chrome"),
  };
}

function runVsEnv(env: Record<string, string>, ...args: string[]) {
  const out = Bun.spawnSync(["bash", vs, ...args], {
    cwd: repo,
    env: { ...process.env, ...fixtureEnv(), PATH: `${join(t, "bin")}:${process.env.PATH}`, TMPDIR: tmp, ...env },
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

// Fakes the builds, the web and admin dev servers, Playwright and Chromium. Every fake server listens on
// the port vs gave it, with the bin folder on its command line so a test can find it; the web and admin
// listeners are children of the dev server process, as Astro's and Vite's are. With ready the API and
// seeding work, otherwise the API exits at once. curl always succeeds unless realCurl is set. intruder
// names a server whose port another process group takes, as a program that won the race for it would;
// that program answers 404. The web server then runs on without listening, as Astro does when it moves
// ports, and the admin exits, as a strict server does.
type Fake = { ready?: boolean; intruder?: "web" | "admin"; realCurl?: boolean };
function fakeStack({ ready = true, intruder, realCurl = false }: Fake = {}) {
  const bin = join(t, "bin");
  const listen = join(bin, "listen");
  writeFileSync(
    join(bin, "listener.js"),
    `const status = process.argv.includes("listener-intruder") ? 404 : 200;
for (const a of process.argv.slice(2)) if (/^[0-9]+$/.test(a)) Bun.serve({ hostname: "127.0.0.1", port: Number(a), fetch: () => new Response("", { status }) });
setInterval(() => {}, 1 << 30);
`,
  );
  script(listen, `exec "$VS_TEST_BUN" "$VS_TEST_LISTENER" "$@"`);
  script(join(bin, "hold"), "while :; do sleep 1; done");
  script(
    join(bin, "fake-server"),
    ready ? `exec "$VS_TEST_BIN/listen" listener-owned "\${LISTEN_ADDR##*:}" "\${SITE_LISTEN_ADDR##*:}"` : "exit 1",
  );
  script(join(bin, "go"), `while [ "$#" -gt 0 ]; do [ "$1" = -o ] && cp "$VS_TEST_BIN/fake-server" "$2"; shift; done`);
  const portArg = `while [ "$#" -gt 0 ]; do [ "$1" = --port ] && port=$2; shift; done`;
  script(join(bin, "serve-dev"), `${portArg}\n"$VS_TEST_BIN/listen" listener-owned "$port" &\nwait`);
  const intrude = `${portArg}\nperl -e 'setpgrp(0, 0); exec @ARGV' "$VS_TEST_BIN/listen" listener-intruder "$port" &`;
  script(join(bin, "intrude-web"), `${intrude}\nexec "$VS_TEST_BIN/hold"`);
  script(join(bin, "intrude-admin"), `${intrude}\nsleep 2\nexit 1`);
  for (const app of ["web", "admin"]) {
    mkdirSync(join(repo, app));
    const server = intruder === app ? `intrude-${app}` : "serve-dev";
    script(join(bin, `dev-${app}`), `exec "$VS_TEST_BIN/${server}" "$@"`);
    writeFileSync(join(repo, app, "package.json"), JSON.stringify({ name: app, private: true, scripts: { dev: join(bin, `dev-${app}`) } }));
  }
  const pw = join(tmp, "sill-verify", "tools", "node_modules", "playwright");
  mkdirSync(pw, { recursive: true });
  writeFileSync(join(pw, "package.json"), JSON.stringify({ name: "playwright", main: "index.js" }));
  writeFileSync(join(pw, "cli.js"), "");
  writeFileSync(join(pw, "index.js"), `exports.chromium = { executablePath: () => process.env.VS_TEST_CHROME };`);
  script(join(bin, "chrome"), `for a; do case "$a" in --remote-debugging-port=*) port=\${a#*=} ;; esac; done\nexec "$VS_TEST_BIN/listen" listener-owned "$port"`);
  if (ready) {
    if (!realCurl) script(join(bin, "curl"), "exit 0");
    // Seeding needs a real API. bun run fails in a folder with a backslash in its path, so the dev
    // servers start directly. Every other bun call goes to the real bun.
    script(
      join(bin, "bun"),
      `[ "\${2:-}" = seed ] && exit 0\nif [ "$1 $2" = "run dev" ]; then shift 2; exec "$VS_TEST_BIN/dev-\${PWD##*/}" "$@"; fi\nexec "$VS_TEST_BUN" "$@"`,
    );
  }
}

const running = (pattern: string) => Bun.spawnSync(["pgrep", "-f", pattern]).stdout.toString().trim();
const alive = (pid: number) => Bun.spawnSync(["kill", "-0", String(pid)]).exitCode === 0;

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
    fakeStack({ ready: false });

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

  test("fails when a process it did not start holds a server's port", () => {
    fakeStack({ intruder: "web" });

    const r = runVs("up");
    expect(r.code, r.out).not.toBe(0);
    expect(r.out).toMatch(/web: port \d+ is held by pid \d+/);
    expect(existsSync(join(base(), "stack"))).toBe(false);
    // The intruder is not vs's to stop; every listener vs started is.
    expect(running("listener-intruder")).not.toBe("");
    expect(running("listener-owned")).toBe("");
  }, 60_000);

  test("names the holder of a lost port when the server it started fails readiness", () => {
    // The admin exits and the program on its port answers 404, so the readiness probe fails first.
    fakeStack({ intruder: "admin", realCurl: true });

    const r = runVs("up");
    expect(r.code, r.out).not.toBe(0);
    expect(r.out).toMatch(/admin: port \d+ is held by pid \d+ \(.*intruder.*\), not by the process vs started \(admin not ready/);
    expect(existsSync(join(base(), "stack"))).toBe(false);
    expect(running("listener-intruder")).not.toBe("");
    expect(running("listener-owned")).toBe("");
  }, 60_000);
});

describe("vs down with a running stack", () => {
  test("leaves running a PID whose start time is not the recorded one", () => {
    fakeStack();
    const up = runVs("up");
    expect(up.code, up.out).toBe(0);
    const runPath = join(base(), "stack", "run.json");
    const run = JSON.parse(readFileSync(runPath, "utf8"));
    // As if the web server had exited and its PID now belonged to an unrelated process.
    run.started.web = "Thu Jan  1 00:00:00 1970";
    writeFileSync(runPath, JSON.stringify(run));

    const down = runVs("down");
    expect(down.code, down.out).toBe(0);
    expect(down.out).toContain(`pid ${run.pids.web} started at`);
    try {
      expect(alive(run.pids.web)).toBe(true);
      for (const name of ["api", "admin", "chrome"]) expect(alive(run.pids[name]), name).toBe(false);
    } finally {
      process.kill(-run.pids.web);
    }
  }, 60_000);
});

describe("vs down after up in another time zone", () => {
  test("stops every server", () => {
    const bin = join(t, "bin");
    fakeStack();
    const up = runVsEnv({ TZ: "UTC" }, "up");
    expect(up.code, up.out).toBe(0);
    const run = JSON.parse(readFileSync(join(base(), "stack", "run.json"), "utf8"));

    const down = runVsEnv({ TZ: "Asia/Tokyo" }, "down");
    expect(down.code, down.out).toBe(0);
    expect(down.out).not.toContain("left running");
    for (const name of ["api", "web", "admin", "chrome"]) expect(alive(run.pids[name]), name).toBe(false);
    const left = running(bin);
    expect(left, `still running: ${left}\n${down.out}`).toBe("");
  }, 60_000);
});

describe("vs down with a run.json from an older vs", () => {
  test("prints cleanup advice that stops a server outside its own process group", async () => {
    fakeStack();
    const legacy = join(t, "bin", "legacy-web");
    const middle = join(t, "bin", "legacy-middle");
    script(middle, `"$VS_TEST_BIN/listen" listener-owned 0 &\nwait`);
    script(legacy, `"$VS_TEST_BIN/legacy-middle" &\nwait`);
    const server = Bun.spawn(["bash", legacy], {
      env: { ...process.env, ...fixtureEnv() },
      stdout: "ignore",
      stderr: "ignore",
    });
    const pid = server.pid;
    const childOf = (parent: number) => Number(Bun.spawnSync(["pgrep", "-P", String(parent)]).stdout.toString().trim().split("\n")[0] || 0);
    let child = 0;
    let grandchild = 0;
    for (let i = 0; i < 20 && (child === 0 || grandchild === 0); i++) {
      if (child === 0) child = childOf(pid);
      if (child !== 0) grandchild = childOf(child);
      if (child === 0 || grandchild === 0) await new Promise((resolve) => setTimeout(resolve, 50));
    }

    try {
      expect(child).not.toBe(0);
      expect(grandchild).not.toBe(0);
      const pgid = Number(Bun.spawnSync(["ps", "-p", String(pid), "-o", "pgid="]).stdout.toString().trim());
      expect(pgid).not.toBe(pid);
      mkdirSync(join(base(), "stack"), { recursive: true });
      const runPath = join(base(), "stack", "run.json");
      writeFileSync(runPath, JSON.stringify({ pids: { web: pid } }));

      const down = runVs("down");
      expect(down.code, down.out).not.toBe(0);
      expect(down.out).toContain("records no start time");
      const advice = down.out.match(/stop the ones that are this stack's servers with '([^']+)'/)?.[1];
      if (!advice) throw new Error(`no cleanup advice in:\n${down.out}`);
      Bun.spawnSync(["bash", "-c", advice.replaceAll("<pid>", String(pid))]);
      for (let i = 0; i < 20 && (alive(pid) || alive(child) || alive(grandchild)); i++) await new Promise((resolve) => setTimeout(resolve, 50));
      expect(alive(pid), `parent alive after ${advice}`).toBe(false);
      expect(alive(child), `child alive after ${advice}`).toBe(false);
      expect(alive(grandchild), `grandchild alive after ${advice}`).toBe(false);
    } finally {
      for (const p of [pid, child, grandchild]) {
        if (p) {
          try {
            process.kill(p);
          } catch {
            // The advice already stopped it.
          }
        }
      }
    }
  }, 60_000);

  test("leaves its live servers, run.json and database alone and says how to clean up", () => {
    fakeStack();
    const up = runVs("up");
    expect(up.code, up.out).toBe(0);
    const runPath = join(base(), "stack", "run.json");
    const run = JSON.parse(readFileSync(runPath, "utf8"));
    delete run.started;
    writeFileSync(runPath, JSON.stringify(run));
    writeFileSync(join(t, "FAKE_DB"), "");

    const down = runVs("down");
    try {
      expect(down.code, down.out).not.toBe(0);
      expect(down.out).toContain("records no start time");
      expect(down.out).toContain(`rm ${runPath}`);
      expect(down.out).not.toContain("not a process vs started");
      for (const name of ["api", "web", "admin", "chrome"]) expect(alive(run.pids[name]), name).toBe(true);
      expect(existsSync(runPath)).toBe(true);
      expect(dockerLog()).not.toContain("DROP");
    } finally {
      for (const name of ["api", "web", "admin", "chrome"]) process.kill(-run.pids[name]);
    }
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
    fakeStack();

    const up = runVs("up");
    expect(up.code, up.out).toBe(0);
    const run = JSON.parse(readFileSync(join(base(), "stack", "run.json"), "utf8"));
    expect(run.root).toBe(repo);
    expect(run.root).toContain('"');
    expect(run.root).toContain("\\");
    expect(run.evidence).toBe(join(base(), "evidence"));
    expect(run.database).toBe(db());
    for (const name of ["api", "web", "admin", "chrome"]) {
      expect(Number.isInteger(run.pids[name]), name).toBe(true);
      expect(run.started[name], name).toMatch(/\d\d:\d\d:\d\d/);
    }

    const down = runVs("down");
    expect(down.code, down.out).toBe(0);
    // The web and admin listeners are children of the bun processes vs recorded, so down must stop each group whole.
    const left = running(bin);
    expect(left, `still running: ${left}\n${down.out}`).toBe("");
    // down found the PIDs through run.json: none of them is still alive.
    for (const pid of Object.values(run.pids) as number[]) expect(Bun.spawnSync(["kill", "-0", String(pid)]).exitCode, String(pid)).not.toBe(0);
    expect(existsSync(join(base(), "stack"))).toBe(false);
  }, 60_000);
});

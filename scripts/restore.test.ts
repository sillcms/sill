import { afterEach, expect, test } from "bun:test";
import { chmodSync, existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { spawn, spawnSync } from "node:child_process";
import { fileURLToPath } from "node:url";

const script = fileURLToPath(new URL("./restore.sh", import.meta.url));
const heartbeatSource = readFileSync(new URL("../api/internal/backups/heartbeat.go", import.meta.url), "utf8");
const lockKeyMatch = heartbeatSource.match(/serverMembershipLockKey int64 = (0x[0-9a-f]+)/);
if (!lockKeyMatch) throw new Error("serverMembershipLockKey not found in heartbeat.go");
const membershipLockKey = BigInt(lockKeyMatch[1]).toString();
const dirs: string[] = [];

afterEach(() => {
  for (const dir of dirs.splice(0)) rmSync(dir, { recursive: true, force: true });
});

function shellQuote(value: string) {
  return `'${value.replaceAll("'", "'\\''")}'`;
}

function sleep(ms: number) {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

async function waitFor(check: () => boolean, message: string, timeout = 3000) {
  const deadline = Date.now() + timeout;
  while (Date.now() < deadline) {
    if (check()) return;
    await sleep(10);
  }
  throw new Error(message);
}

function processExists(pid: number) {
  try {
    process.kill(pid, 0);
    return true;
  } catch {
    return false;
  }
}

function makeRestoreFixture(options: { heartbeats?: string; blockRestore?: boolean; stallAfterRestore?: boolean } = {}) {
  const dir = mkdtempSync(join(tmpdir(), "restore-script-test-"));
  dirs.push(dir);
  const bin = join(dir, "bin");
  const state = join(dir, "state");
  mkdirSync(bin);
  mkdirSync(state);
  const log = join(dir, "calls.log");
  const dump = join(dir, "site.dump");
  writeFileSync(dump, "dump");

  writeFileSync(
    join(bin, "psql"),
    `#!/usr/bin/env bash
printf 'psql %s\\n' "$*" >> ${shellQuote(log)}
state=${shellQuote(state)}
lockdir="$state/membership-lock"
if [[ "$*" == *"pg_locks"* ]]; then
  if [[ -d "$lockdir" ]]; then printf '1\\n'; else printf '0\\n'; fi
  exit 0
fi
if [[ "$*" == *"pg_advisory_xact_lock"* ]]; then
  printf 'attempted\\n' > "$state/registration-attempted"
  while ! mkdir "$lockdir" 2>/dev/null; do sleep 0.01; done
  printf 'acquired\\n' > "$state/registration-acquired"
  rmdir "$lockdir"
  exit 0
fi
case "$*" in
  *"pg_class"*) printf '0\\n'; exit 0 ;;
  *"to_regclass"*) printf 'server_heartbeats\\n'; exit 0 ;;
  *"server_heartbeats"*) printf '${options.heartbeats ?? "0"}\\n'; exit 0 ;;
  *"trash_restore_marker"*) exit 0 ;;
esac
held=false
cleanup() {
  if [[ "$held" == true ]]; then rmdir "$lockdir" 2>/dev/null || true; fi
}
trap cleanup EXIT
while IFS= read -r line; do
  if [[ "${options.stallAfterRestore === true}" == true && -f "$state/pg-restore-started" && ! -f "$state/holder-stalled" ]]; then
    printf 'stalled\\n' > "$state/holder-stalled"
    while true; do sleep 1; done
  fi
  case "$line" in
    *"pg_locks"*)
      if [[ "$line" =~ restore-lock-probe-[0-9]+ ]]; then
        if [[ -d "$lockdir" ]]; then printf '%s:1\\n' "\${BASH_REMATCH[0]}"; else printf '%s:0\\n' "\${BASH_REMATCH[0]}"; fi
      elif [[ -d "$lockdir" ]]; then printf '1\\n'; else printf '0\\n'; fi
      ;;
    *"pg_advisory_lock(${membershipLockKey})"*)
      while ! mkdir "$lockdir" 2>/dev/null; do sleep 0.01; done
      held=true
      holder_pid=$$
      printf '%s\\n' "$holder_pid" > "$state/lock-holder-pid"
      (
        while kill -0 "$holder_pid" 2>/dev/null; do sleep 0.01; done
        rmdir "$lockdir" 2>/dev/null || true
      ) &
      ;;
  esac
done
`,
  );
  writeFileSync(
    join(bin, "pg_restore"),
    `#!/usr/bin/env bash
printf 'pg_restore %s\\n' "$*" >> ${shellQuote(log)}
state=${shellQuote(state)}
if [[ " $* " == *" --list "* ]]; then
  cat <<'TOC'
;
; Selected TOC Entries:
;
100; 1259 1 TABLE public entries cms
101; 0 1 TABLE DATA public entries cms
102; 1259 2 TABLE public trash_restore_marker cms
103; 0 2 TABLE DATA public trash_restore_marker cms
104; 2606 3 CONSTRAINT public trash_restore_marker trash_restore_marker_pkey cms
TOC
  exit 0
fi
for a in "$@"; do
  case "$a" in
    --use-list=*) cp "\${a#--use-list=}" ${shellQuote(join(dir, "list-copy"))} ;;
  esac
done
printf 'started\\n' > "$state/pg-restore-started"
printf '%s\\n' "$$" > "$state/pg-restore-pid"
if [[ "${options.blockRestore === true}" == true ]]; then
  while [[ ! -f "$state/allow-restore" ]]; do sleep 0.01; done
fi
`,
  );
  chmodSync(join(bin, "psql"), 0o755);
  chmodSync(join(bin, "pg_restore"), 0o755);

  const env: Record<string, string | undefined> = { ...process.env, PATH: `${bin}:${process.env.PATH ?? ""}` };
  delete env.DATABASE_URL;
  env.RESTORE_DATABASE_URL = "postgres://cms:cms@example.com:5432/target?sslmode=disable";
  return { dir, state, log, dump, env, psql: join(bin, "psql") };
}

function runRestore(options: { heartbeats?: string; flags?: readonly string[] } = {}) {
  const fixture = makeRestoreFixture(options);
  const result = spawnSync("bash", [script, "--force", ...(options.flags ?? []), fixture.dump], { encoding: "utf8", env: fixture.env });
  return {
    dir: fixture.dir,
    status: result.status,
    output: result.stdout + result.stderr,
    calls: existsSync(fixture.log) ? readFileSync(fixture.log, "utf8") : "",
  };
}

test("refuses a target with a fresh API heartbeat even with force", () => {
  const r = runRestore({ heartbeats: "1" });
  expect(r.status).toBe(1);
  expect(r.output).toContain("API");
  expect(r.output).toContain("stop");
  expect(r.calls).not.toContain("pg_restore");
});

test("restores with a use-list file that leaves out the trash restore marker", () => {
  const r = runRestore();
  expect(r.status).toBe(0);
  expect(r.calls).toContain("--use-list=");
  const listCopy = join(r.dir, "list-copy");
  expect(existsSync(listCopy)).toBe(true);
  if (existsSync(listCopy)) {
    const list = readFileSync(listCopy, "utf8");
    expect(list).toContain("TABLE public entries");
    expect(list).not.toContain("trash_restore_marker");
  }
});

test.each([
  { flags: [], signsOut: true, revokes: true },
  { flags: ["--keep-tokens"], signsOut: true, revokes: false },
  { flags: ["--exact"], signsOut: false, revokes: false },
])("ends sign-ins and tokens with flags $flags", ({ flags, signsOut, revokes }) => {
  const r = runRestore({ flags });
  expect(r.status).toBe(0);
  expect(r.calls.includes("sign_out.sql")).toBe(signsOut);
  expect(r.calls.includes("pg_temp.revoke_tokens()")).toBe(revokes);
});

test("holds the API membership lock while pg_restore runs", async () => {
  const fixture = makeRestoreFixture({ blockRestore: true });
  const restore = spawn("bash", [script, "--force", fixture.dump], { env: fixture.env });
  const restoreExited = new Promise<number | null>((resolve, reject) => {
    restore.once("error", reject);
    restore.once("close", resolve);
  });

  let registration: ReturnType<typeof spawn> | undefined;
  let registrationExited: Promise<number | null> | undefined;

  try {
    await waitFor(() => existsSync(join(fixture.state, "pg-restore-started")), "pg_restore did not start");
    const registrationProcess = spawn(fixture.psql, [
      "-c",
      `SELECT pg_advisory_xact_lock(${membershipLockKey}); INSERT INTO server_heartbeats VALUES (gen_random_uuid(), 'api');`,
    ]);
    registration = registrationProcess;
    registrationExited = new Promise<number | null>((resolve, reject) => {
      registrationProcess.once("error", reject);
      registrationProcess.once("close", resolve);
    });
    await waitFor(
      () => existsSync(join(fixture.state, "registration-attempted")),
      "the registration did not attempt the membership lock",
    );
    await sleep(50);
    expect(existsSync(join(fixture.state, "registration-acquired"))).toBe(false);

    writeFileSync(join(fixture.state, "allow-restore"), "");
    expect(await restoreExited).toBe(0);
    expect(await registrationExited).toBe(0);
    expect(existsSync(join(fixture.state, "registration-acquired"))).toBe(true);
  } finally {
    writeFileSync(join(fixture.state, "allow-restore"), "");
    if (restore.exitCode === null) restore.kill();
    if (registration?.exitCode === null) registration.kill();
  }
});

test("fails when the API membership lock holder dies during pg_restore", async () => {
  const fixture = makeRestoreFixture({ blockRestore: true });
  const restore = spawn("bash", [script, "--force", fixture.dump], { env: fixture.env });
  let output = "";
  restore.stdout.on("data", (chunk) => {
    output += chunk;
  });
  restore.stderr.on("data", (chunk) => {
    output += chunk;
  });

  try {
    await waitFor(() => existsSync(join(fixture.state, "pg-restore-started")), "pg_restore did not start");
    await waitFor(() => existsSync(join(fixture.state, "lock-holder-pid")), "the lock holder did not report its pid");
    await waitFor(() => existsSync(join(fixture.state, "pg-restore-pid")), "pg_restore did not report its pid");
    const holderPid = Number(readFileSync(join(fixture.state, "lock-holder-pid"), "utf8"));
    const restorePid = Number(readFileSync(join(fixture.state, "pg-restore-pid"), "utf8"));

    process.kill(holderPid, "SIGKILL");

    await waitFor(() => restore.exitCode !== null, "restore did not exit after the lock holder died");
    expect(restore.exitCode).not.toBe(0);
    expect(output).toContain("API membership lock");
    expect(output).toContain("writes made during the restore may be missing");
    await waitFor(() => !processExists(restorePid), "pg_restore is still running after the lock holder died");
    expect(existsSync(join(fixture.state, "allow-restore"))).toBe(false);
  } finally {
    writeFileSync(join(fixture.state, "allow-restore"), "");
    if (restore.exitCode === null) restore.kill();
  }
});

test("exits when the API membership lock holder stops answering during pg_restore", async () => {
  const fixture = makeRestoreFixture({ blockRestore: true, stallAfterRestore: true });
  const restore = spawn("bash", [script, "--force", fixture.dump], { env: fixture.env });
  let output = "";
  restore.stdout.on("data", (chunk) => {
    output += chunk;
  });
  restore.stderr.on("data", (chunk) => {
    output += chunk;
  });

  try {
    await waitFor(() => existsSync(join(fixture.state, "pg-restore-started")), "pg_restore did not start");
    await waitFor(() => existsSync(join(fixture.state, "lock-holder-pid")), "the lock holder did not report its pid");
    await waitFor(() => existsSync(join(fixture.state, "pg-restore-pid")), "pg_restore did not report its pid");
    const holderPid = Number(readFileSync(join(fixture.state, "lock-holder-pid"), "utf8"));
    const restorePid = Number(readFileSync(join(fixture.state, "pg-restore-pid"), "utf8"));

    await waitFor(() => restore.exitCode !== null, "restore did not exit after the lock holder stopped answering", 6000);
    expect(restore.exitCode).not.toBe(0);
    expect(output).toContain("could not confirm the API membership lock");
    expect(output).toContain("writes made during the restore may be missing");
    await waitFor(() => !processExists(holderPid), "the lock holder is still running after the restore exited");
    await waitFor(() => !processExists(restorePid), "pg_restore is still running after the lock holder stopped answering");
    expect(existsSync(join(fixture.state, "allow-restore"))).toBe(false);
  } finally {
    writeFileSync(join(fixture.state, "allow-restore"), "");
    if (restore.exitCode === null) restore.kill();
  }
}, 10000);

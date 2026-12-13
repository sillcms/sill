import { afterEach, expect, test } from "bun:test";
import { chmodSync, existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { spawnSync } from "node:child_process";
import { fileURLToPath } from "node:url";

const script = fileURLToPath(new URL("./restore.sh", import.meta.url));
const dirs: string[] = [];

afterEach(() => {
  for (const dir of dirs.splice(0)) rmSync(dir, { recursive: true, force: true });
});

function shellQuote(value: string) {
  return `'${value.replaceAll("'", "'\\''")}'`;
}

function runRestore(options: { heartbeats?: string } = {}) {
  const dir = mkdtempSync(join(tmpdir(), "restore-script-test-"));
  dirs.push(dir);
  const bin = join(dir, "bin");
  mkdirSync(bin);
  const log = join(dir, "calls.log");
  const dump = join(dir, "site.dump");
  writeFileSync(dump, "dump");

  writeFileSync(
    join(bin, "psql"),
    `#!/usr/bin/env bash
printf 'psql %s\\n' "$*" >> ${shellQuote(log)}
case "$*" in
  *"pg_class"*) printf '0\\n' ;;
  *"to_regclass"*) printf 'server_heartbeats\\n' ;;
  *"server_heartbeats"*) printf '${options.heartbeats ?? "0"}\\n' ;;
esac
`,
  );
  writeFileSync(
    join(bin, "pg_restore"),
    `#!/usr/bin/env bash
printf 'pg_restore %s\\n' "$*" >> ${shellQuote(log)}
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
`,
  );
  chmodSync(join(bin, "psql"), 0o755);
  chmodSync(join(bin, "pg_restore"), 0o755);

  const env = { ...process.env, PATH: `${bin}:${process.env.PATH ?? ""}` };
  delete env.DATABASE_URL;
  env.RESTORE_DATABASE_URL = "postgres://cms:cms@example.com:5432/target?sslmode=disable";
  const result = spawnSync("bash", [script, "--force", dump], { encoding: "utf8", env });
  return {
    dir,
    status: result.status,
    output: result.stdout + result.stderr,
    calls: existsSync(log) ? readFileSync(log, "utf8") : "",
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

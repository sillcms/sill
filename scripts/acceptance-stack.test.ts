import { afterEach, describe, expect, test } from "bun:test";
import { copyFileSync, mkdirSync, mkdtempSync, readFileSync, rmSync, statSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { spawnSync } from "node:child_process";
import { fileURLToPath } from "node:url";

const script = fileURLToPath(new URL("./acceptance-stack.sh", import.meta.url));
const dirs: string[] = [];

afterEach(() => {
  for (const dir of dirs.splice(0)) rmSync(dir, { recursive: true, force: true });
});

function fixture() {
  const dir = mkdtempSync(join(tmpdir(), "acceptance-stack-test-"));
  dirs.push(dir);
  const repo = join(dir, "repo");
  mkdirSync(join(repo, "scripts"), { recursive: true });
  mkdirSync(join(repo, "admin"), { recursive: true });
  copyFileSync(script, join(repo, "scripts/acceptance-stack.sh"));
  const bin = join(dir, "bin");
  mkdirSync(bin);
  writeFileSync(join(bin, "docker"), `#!/usr/bin/env bash
if [ -z "\${POSTGRES_PASSWORD:-}" ]; then
  echo 'missing POSTGRES_PASSWORD' >&2
  exit 1
fi
printf '%s\\n' "$*" >> '${dir}/docker.log'
`, { mode: 0o755 });
  writeFileSync(join(bin, "curl"), "#!/usr/bin/env bash\nexit 0\n", { mode: 0o755 });
  writeFileSync(join(bin, "bun"), `#!/usr/bin/env bash
case "\${1:-}" in
  -e)
    echo '25001 25002 25003 25004 25005'
    ;;
  install)
    exit 0
    ;;
  run)
    sleep 2
    ;;
esac
`, { mode: 0o755 });
  return { repo, bin, dir };
}

function run(repo: string, bin: string, args: string[]) {
  const result = spawnSync(join(repo, "scripts/acceptance-stack.sh"), args, {
    cwd: repo,
    encoding: "utf8",
    env: { ...process.env, PATH: `${bin}:${process.env.PATH}` },
  });
  return { status: result.status, output: `${result.stdout}${result.stderr}` };
}

describe("acceptance-stack.sh", () => {
  test("rejects a bad run id as a usage error", () => {
    const result = spawnSync(script, ["up", "Bad_Id"], { encoding: "utf8" });
    expect(result.status).toBe(2);
    expect(`${result.stdout}${result.stderr}`).toContain("usage: scripts/acceptance-stack.sh up|down <run-id>");
  });

  test("writes run data and starts and stops the project", () => {
    const { repo, bin, dir } = fixture();
    let result = run(repo, bin, ["up", "test-run"]);
    expect(result.status).toBe(0);
    expect(result.output).toContain("acceptance-stack: start-url=http://127.0.0.1:25005/login");

    const runJson = join(repo, "acceptance/runs/test-run/run.json");
    expect(statSync(runJson).mode & 0o777).toBe(0o600);
    const data = JSON.parse(readFileSync(runJson, "utf8"));
    expect(data).toMatchObject({
      run_id: "test-run",
      project: "ux-test-run",
      api_url: "http://127.0.0.1:25002",
      site_url: "http://127.0.0.1:25003",
      renderer_url: "http://127.0.0.1:25004",
      admin_url: "http://127.0.0.1:25005",
      start_url: "http://127.0.0.1:25005/login",
      database: { host: "127.0.0.1", port: 25001, name: "ux_test_run", user: "cms" },
      database_url: "postgres://cms:cms@127.0.0.1:25001/ux_test_run?sslmode=disable",
    });

    result = run(repo, bin, ["down", "test-run"]);
    expect(result.status).toBe(0);
    expect(result.output).toContain("acceptance-stack: down project=ux-test-run");
    const dockerLog = readFileSync(join(dir, "docker.log"), "utf8");
    expect(dockerLog).toContain("compose -p ux-test-run --profile app up -d --build");
    expect(dockerLog).toContain("compose -p ux-test-run --profile app down -v");
  });
});

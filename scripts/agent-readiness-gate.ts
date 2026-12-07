export type Check = {
  id: string;
  status: "pass" | "fail" | "warn" | "skip";
  scored?: boolean;
};

function checks(report: unknown): Check[] {
  if (!report || typeof report !== "object") return [];
  const value = report as Record<string, unknown>;
  if (Array.isArray(value.checks)) return value.checks as Check[];
  return [];
}

function passed(check: Check): boolean {
  return check.status === "pass";
}

function scored(check: Check): boolean {
  return check.scored !== false;
}

export function regressions(baseline: unknown, latest: unknown): string[] {
  const latestByKey = new Map(checks(latest).map((check) => [check.id, check]));
  return checks(baseline)
    .filter((check) => scored(check) && passed(check))
    .filter((check) => latestByKey.get(check.id)?.status !== "pass")
    .map((check) => check.id);
}

async function read(path: string): Promise<unknown> {
  return Bun.file(path).json();
}

if (import.meta.main) {
  const [command, ...paths] = Bun.argv.slice(2);
  if (command === "score" && paths.length === 1) {
    const report = (await read(paths[0])) as { score?: { value?: number } };
    console.log(`agent readiness score: ${report.score?.value ?? "unavailable"}`);
  } else if (command === "gate" && paths.length === 2) {
    const baseline = await read(paths[0]);
    if (checks(baseline).length === 0) {
      console.error(`agent readiness gate: ${paths[0]} has no checks`);
      process.exit(1);
    }
    const failures = regressions(baseline, await read(paths[1]));
    if (failures.length) {
      console.error(`agent readiness regressions: ${failures.join(", ")}`);
      process.exit(1);
    }
    console.log("agent readiness gate: ok");
  } else {
    console.error("usage: bun scripts/agent-readiness-gate.ts score <report> | gate <baseline> <latest>");
    process.exit(2);
  }
}

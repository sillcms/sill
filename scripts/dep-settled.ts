// Checks a Dependabot pull request against the dependency rule in CONTRIBUTING.md:
// take a version only after two newer releases followed it, unless it fixes an open advisory.
import { execFileSync } from "node:child_process";

export type Ecosystem = "bun" | "go_modules" | "github_actions" | "docker";

export interface Bump {
  name: string;
  from: string;
  to: string;
}

export interface Alert {
  name: string;
  patched: string | null;
  // Where the vulnerable dependency is declared, e.g. `web/package.json`.
  manifest: string;
}

export interface Verdict {
  bump: Bump;
  newer: string[];
  settled: string | null;
  ok: boolean;
  reason: string;
}

const REQUIRED_NEWER = 2;

function numbers(version: string): number[] {
  return (version.replace(/^v/, "").match(/^\d+(\.\d+)*/)?.[0] ?? "")
    .split(".")
    .filter((part) => part !== "")
    .map(Number);
}

export function compareVersions(a: string, b: string): number {
  const x = numbers(a);
  const y = numbers(b);
  for (let i = 0; i < Math.max(x.length, y.length); i++) {
    const diff = (x[i] ?? 0) - (y[i] ?? 0);
    if (diff !== 0) return diff;
  }
  return 0;
}

// Docker tags carry a variant (`1.27.0-alpine3.22`); only tags with exactly the same variant compare.
function variant(version: string): string {
  return version.replace(/^v?\d+(\.\d+)*/, "");
}

// Calendar tags (Alpine edge snapshots such as `20260127`) are a separate stream from `3.24`-style releases.
function calendar(version: string): boolean {
  return (numbers(version)[0] ?? 0) >= 1000;
}

// Floating tags (`26-alpine`, `26.0-alpine`, `26.0.0-alpine`) name the same release; keep one of each.
function distinct(versions: string[]): string[] {
  const out: string[] = [];
  for (const v of versions) if (!out.some((seen) => compareVersions(seen, v) === 0)) out.push(v);
  return out;
}

export function isStable(version: string, ecosystem: Ecosystem): boolean {
  if (ecosystem === "docker") return /^\d+(\.\d+)*(-[a-z]+[\d.]*)?$/.test(version);
  return /^v?\d+(\.\d+)*$/.test(version);
}

export function parseBumps(title: string, body: string): Bump[] {
  // Dependabot shortens the body of a large group: the table lists every update,
  // the "Updates" lines only the first ones. A small group has no table.
  const grouped: Bump[] = [];
  for (const pattern of [/^Updates `([^`]+)` from (\S+) to (\S+?)\.?$/gm, /^\| \[([^\]]+)\]\([^)]*\) \| `([^`]+)` \| `([^`]+)` \|\s*$/gm]) {
    for (const [, name = "", from = "", to = ""] of body.matchAll(pattern)) {
      if (!grouped.some((b) => b.name === name && b.from === from && b.to === to)) grouped.push({ name, from, to });
    }
  }
  if (grouped.length > 0) return grouped;
  const single = title.match(/^Bump (\S+) from (\S+) to (\S+?)(?: in \S+)?$/);
  if (!single) return [];
  const [, name = "", from = "", to = ""] = single;
  return [{ name, from, to }];
}

export function updateCount(title: string): number {
  return Number(title.match(/ with (\d+) updates?\b/)?.[1] ?? 1);
}

export function ecosystemFromBranch(branch: string): Ecosystem | null {
  const eco = branch.split("/")[1];
  if (eco === "npm_and_yarn") return "bun";
  if (eco === "bun" || eco === "go_modules" || eco === "github_actions" || eco === "docker") return eco;
  return null;
}

function directory(path: string): string {
  const slash = path.lastIndexOf("/");
  return slash < 0 ? "" : path.slice(0, slash);
}

// dirs: the directories of the files the pull request changes; an alert counts only when its manifest is among them.
export function judge(bump: Bump, releases: string[], ecosystem: Ecosystem, alerts: Alert[], dirs: string[]): Verdict {
  const target = bump.to.replace(/^v/, "");
  const same = distinct(
    releases
      .filter(
        (v) =>
          isStable(v, ecosystem) &&
          variant(v) === variant(bump.to) &&
          (ecosystem !== "docker" || calendar(v) === calendar(bump.to)),
      )
      .sort(compareVersions),
  );
  const newer = same.filter((v) => compareVersions(v, target) > 0);
  const settled = same.length > REQUIRED_NEWER ? (same[same.length - 1 - REQUIRED_NEWER] ?? null) : null;
  const fix = alerts.find(
    (a) =>
      a.name === bump.name &&
      a.patched !== null &&
      dirs.includes(directory(a.manifest)) &&
      compareVersions(bump.from, a.patched) < 0 &&
      compareVersions(target, a.patched) >= 0,
  );
  // A prerelease sorts below its release, so it cannot be trusted to carry the fix.
  const stable = isStable(bump.to, ecosystem);
  if (fix && stable) return { bump, newer, settled, ok: true, reason: "fixes an open security advisory" };
  if (newer.length >= REQUIRED_NEWER) return { bump, newer, settled, ok: true, reason: "settled" };
  return {
    bump,
    newer,
    settled,
    ok: false,
    reason: `${newer.length} newer release(s), needs ${REQUIRED_NEWER}`,
  };
}

function run(cmd: string, args: string[]): string {
  return execFileSync(cmd, args, { encoding: "utf8", stdio: ["ignore", "pipe", "pipe"] });
}

async function releases(ecosystem: Ecosystem, name: string, target: string): Promise<string[]> {
  switch (ecosystem) {
    case "bun": {
      const times = JSON.parse(run("npm", ["view", name, "time", "--json"])) as Record<string, string>;
      return Object.keys(times).filter((k) => k !== "created" && k !== "modified");
    }
    case "go_modules": {
      const escaped = name.replace(/[A-Z]/g, (c) => `!${c.toLowerCase()}`);
      const res = await fetch(`https://proxy.golang.org/${escaped}/@v/list`);
      if (!res.ok) throw new Error(`proxy.golang.org ${name}: ${res.status}`);
      return (await res.text()).split("\n").filter((v) => v !== "");
    }
    case "github_actions": {
      const repo = name.split("/").slice(0, 2).join("/");
      const out = run("gh", ["api", "--paginate", `repos/${repo}/releases?per_page=100`, "--jq", ".[] | select(.prerelease | not) | .tag_name"]);
      // Workflows pin tags, and some tags have no GitHub release; prereleases are only known from releases.
      const released = new Set(out.split("\n").filter((v) => v !== ""));
      const pre = new Set(
        run("gh", ["api", "--paginate", `repos/${repo}/releases?per_page=100`, "--jq", ".[] | select(.prerelease) | .tag_name"])
          .split("\n")
          .filter((v) => v !== ""),
      );
      const tags = run("gh", ["api", "--paginate", `repos/${repo}/tags?per_page=100`, "--jq", ".[].name"])
        .split("\n")
        .filter((v) => v !== "" && !pre.has(v));
      return [...new Set([...released, ...tags])];
    }
    case "docker": {
      const repo = name.includes("/") ? name : `library/${name}`;
      const tags: string[] = [];
      // golang and node have thousands of tags; the variant filter keeps the walk short.
      const variant = target.match(/-[a-z]+[\d.]*$/)?.[0];
      const filter = variant ? `&name=${encodeURIComponent(variant)}` : "";
      let url: string | null = `https://hub.docker.com/v2/repositories/${repo}/tags?page_size=100&ordering=last_updated${filter}`;
      for (let page = 0; url !== null && page < 10; page++) {
        const res = await fetch(url);
        if (!res.ok) throw new Error(`hub.docker.com ${name}: ${res.status}`);
        const data = (await res.json()) as { next: string | null; results: { name: string }[] };
        tags.push(...data.results.map((r) => r.name));
        url = data.next;
      }
      if (url !== null) console.error(`dep-settled: ${name} has more than 1000 matching tags; only the newest 1000 were read`);
      return tags;
    }
  }
}

export function alertsAreOff(error: unknown): boolean {
  return (
    typeof error === "object" &&
    error !== null &&
    "stderr" in error &&
    String(error.stderr).includes("Dependabot alerts are disabled for this repository")
  );
}

function openAlerts(repo: string): Alert[] {
  let out: string;
  try {
    out = run("gh", [
      "api",
      "--paginate",
      `repos/${repo}/dependabot/alerts?state=open&per_page=100`,
      "--jq",
      ".[] | {name: .dependency.package.name, patched: .security_vulnerability.first_patched_version.identifier, manifest: .dependency.manifest_path}",
    ]);
  } catch (error) {
    if (!alertsAreOff(error)) throw error;
    console.error("dep-settled: Dependabot alerts are off for this repository, so a version that fixes an advisory is not recognized");
    return [];
  }
  return out
    .split("\n")
    .filter((line) => line !== "")
    .map((line) => JSON.parse(line) as Alert);
}

async function main(argv: string[]): Promise<number> {
  const [pr, repoArg] = argv;
  if (!pr || !/^\d+$/.test(pr)) {
    console.error("usage: scripts/dep-settled.sh <pr-number> [owner/repo]");
    return 2;
  }
  const repo = repoArg ?? run("gh", ["repo", "view", "--json", "nameWithOwner", "--jq", ".nameWithOwner"]).trim();
  const meta = JSON.parse(run("gh", ["pr", "view", pr, "--repo", repo, "--json", "title,body,headRefName,files"])) as {
    title: string;
    body: string;
    headRefName: string;
    files: { path: string }[];
  };
  const dirs = [...new Set(meta.files.map((f) => directory(f.path)))];
  const ecosystem = ecosystemFromBranch(meta.headRefName);
  const bumps = parseBumps(meta.title, meta.body);
  if (!ecosystem || bumps.length === 0) {
    console.error(`dep-settled: #${pr} is not a Dependabot version update this script can read`);
    return 1;
  }
  const alerts = openAlerts(repo);
  const announced = updateCount(meta.title);
  let ok = bumps.length >= announced;
  if (!ok) console.log(`HOLD the title announces ${announced} updates, but only ${bumps.length} could be read`);
  for (const bump of bumps) {
    const verdict = judge(bump, await releases(ecosystem, bump.name, bump.to), ecosystem, alerts, dirs);
    ok &&= verdict.ok;
    console.log(
      `${verdict.ok ? "OK  " : "HOLD"} ${bump.name} ${bump.from} -> ${bump.to}: ${verdict.reason}` +
        `; newest settled: ${verdict.settled ?? "none"}`,
    );
  }
  return ok ? 0 : 1;
}

if (import.meta.main) process.exit(await main(process.argv.slice(2)));

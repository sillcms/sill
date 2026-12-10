// Trigger evals for the agent skills in skills/: does a prompt load the skill it should, and leave alone
// the ones it should not? Each skill's cases live in skills/<name>/evals/triggers.json.
import { type ChildProcess, execFileSync, spawn, spawnSync } from "node:child_process";
import { appendFileSync, existsSync, mkdtempSync, readdirSync, readFileSync, rmSync, statSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";

export type Kind = "should-trigger" | "should-ignore" | "edge";

export interface Case {
  kind: Kind;
  prompt: string;
  // Edge cases state the expected outcome; the other kinds imply it.
  trigger?: boolean;
  // The neighbouring skill that should take the prompt instead. Not graded: the report shows how
  // often it loaded.
  instead?: string;
  // Required on edge cases: why the outcome is what it is.
  why?: string;
}

export interface EvalFile {
  skill: string;
  cases: Case[];
}

export interface RunStats {
  loaded: string[];
  // The assistant turn, counted from 1, in which each loaded skill first loaded. A late first load
  // next to a low --max-turns means the cap may be hiding loads.
  loadTurn: Record<string, number>;
  // The run stopped at --max-turns.
  capped: boolean;
  model: string;
  turns: number;
  inputTokens: number;
  outputTokens: number;
  costUsd: number;
  error: boolean;
}

export interface RunResult extends RunStats {
  skill: string;
  kind: Kind;
  prompt: string;
  instead?: string;
  expected: boolean;
  pass: boolean;
  // A capped should-ignore run that did not load the skill proves only that the cap came first.
  inconclusive: boolean;
  // Why an errored run errored, when the transcript does not say: a timeout or the end of stderr.
  detail?: string;
}

const MIN_CASES = 10;
const MAX_CASES = 20;
const KINDS: Kind[] = ["should-trigger", "should-ignore", "edge"];

export function expected(c: Case): boolean {
  if (c.kind === "should-trigger") return true;
  if (c.kind === "should-ignore") return false;
  return c.trigger === true;
}

// Returns every problem with one eval file; an empty list means it is usable.
export function validate(file: EvalFile, dirName: string, skills: string[]): string[] {
  if (typeof file !== "object" || file === null || Array.isArray(file)) return ["not a JSON object"];
  const problems: string[] = [];
  if (file.skill !== dirName) problems.push(`skill is "${file.skill}", folder is "${dirName}"`);
  const cases = Array.isArray(file.cases) ? file.cases : [];
  if (cases.length < MIN_CASES || cases.length > MAX_CASES) {
    problems.push(`${cases.length} cases, want ${MIN_CASES} to ${MAX_CASES}`);
  }
  for (const kind of KINDS) {
    if (!cases.some((c) => c?.kind === kind)) problems.push(`no ${kind} case`);
  }
  const seen = new Set<string>();
  cases.forEach((c, i) => {
    const at = `case ${i + 1}`;
    if (typeof c !== "object" || c === null || Array.isArray(c)) {
      problems.push(`${at}: not an object`);
      return;
    }
    if (!KINDS.includes(c.kind)) problems.push(`${at}: unknown kind "${c.kind}"`);
    if (typeof c.prompt !== "string" || c.prompt.trim() === "") problems.push(`${at}: empty prompt`);
    else if (seen.has(c.prompt)) problems.push(`${at}: duplicate prompt`);
    else seen.add(c.prompt);
    if (c.kind === "edge" && typeof c.trigger !== "boolean") problems.push(`${at}: edge case needs trigger true or false`);
    if (c.kind === "edge" && (typeof c.why !== "string" || c.why.trim() === "")) problems.push(`${at}: edge case needs a why`);
    if (c.kind !== "edge" && c.trigger !== undefined) problems.push(`${at}: only edge cases set trigger`);
    if (c.instead !== undefined && (c.instead === file.skill || !skills.includes(c.instead))) {
      problems.push(`${at}: instead "${c.instead}" is not another skill`);
    }
    if (c.instead !== undefined && expected(c)) problems.push(`${at}: instead set on a case that should trigger`);
  });
  return problems;
}

interface ContentBlock {
  type?: string;
  name?: string;
  input?: { skill?: unknown; file_path?: unknown };
}

interface StreamEvent {
  type?: string;
  subtype?: string;
  model?: string;
  message?: { id?: string; content?: ContentBlock[] };
  num_turns?: number;
  total_cost_usd?: number;
  is_error?: boolean;
  usage?: {
    input_tokens?: number;
    output_tokens?: number;
    cache_creation_input_tokens?: number;
    cache_read_input_tokens?: number;
  };
}

// A skill counts as loaded when the agent calls the Skill tool for it or reads its SKILL.md: the
// outcome is that its instructions reached the model, whichever way they got there.
function loadedBy(block: ContentBlock, skills: string[]): string | null {
  if (block.type !== "tool_use") return null;
  // Repository skills load by bare name; "plugin:go-expert" is a different skill.
  if (block.name === "Skill" && typeof block.input?.skill === "string") {
    return skills.includes(block.input.skill) ? block.input.skill : null;
  }
  if (block.name === "Read" && typeof block.input?.file_path === "string") {
    const m = block.input.file_path.match(/(?:^|\/)skills\/([^/]+)\/SKILL\.md$/);
    return m && skills.includes(m[1]) ? m[1] : null;
  }
  return null;
}

// Reads the `claude -p --output-format stream-json` transcript of one run.
export function parseRun(stream: string, skills: string[]): RunStats {
  const loaded: string[] = [];
  const stats: RunStats = {
    loaded,
    loadTurn: {},
    capped: false,
    model: "",
    turns: 0,
    inputTokens: 0,
    outputTokens: 0,
    costUsd: 0,
    error: true,
  };
  // One assistant message arrives as several events, one per content block, sharing a message id.
  let turn = 0;
  let lastId: string | undefined;
  for (const line of stream.split("\n")) {
    if (line.trim() === "") continue;
    let event: StreamEvent;
    try {
      event = JSON.parse(line);
    } catch {
      continue;
    }
    if (event.type === "system" && event.subtype === "init" && typeof event.model === "string") stats.model = event.model;
    if (event.type === "assistant") {
      const id = event.message?.id;
      if (id === undefined || id !== lastId) turn++;
      lastId = id;
      for (const block of event.message?.content ?? []) {
        const name = loadedBy(block, skills);
        if (name && !loaded.includes(name)) {
          loaded.push(name);
          stats.loadTurn[name] = turn;
        }
      }
    }
    if (event.type === "result") {
      const u = event.usage ?? {};
      stats.turns = event.num_turns ?? 0;
      stats.inputTokens = (u.input_tokens ?? 0) + (u.cache_creation_input_tokens ?? 0) + (u.cache_read_input_tokens ?? 0);
      stats.outputTokens = u.output_tokens ?? 0;
      stats.costUsd = event.total_cost_usd ?? 0;
      // Hitting the turn cap is the normal end of a run, not an error. loadTurn shows whether the cap
      // came too early.
      stats.capped = event.subtype === "error_max_turns";
      stats.error = event.is_error === true && !stats.capped;
    }
  }
  return stats;
}

export function grade(skill: string, c: Case, stats: RunStats): RunResult {
  const want = expected(c);
  const pass = !stats.error && stats.loaded.includes(skill) === want;
  return {
    skill,
    kind: c.kind,
    prompt: c.prompt,
    ...(c.instead === undefined ? {} : { instead: c.instead }),
    expected: want,
    ...stats,
    pass,
    inconclusive: pass && c.kind === "should-ignore" && stats.capped,
  };
}

function mean(xs: number[]): number {
  return xs.length === 0 ? 0 : xs.reduce((a, b) => a + b, 0) / xs.length;
}

// One line per skill: pass rate by kind over the conclusive runs that finished, errored and
// inconclusive runs apart, how often the named neighbour took a should-not-trigger prompt (not graded),
// then the mean cost of a run, so a skill that keeps its score while costing twice as much shows up.
// Failures are grouped by prompt, so a flaky prompt (1/3) reads differently from one that always
// misroutes (3/3).
export function summarize(results: RunResult[]): string {
  const lines = [
    "skill | trigger | ignore | edge | total | errored | inconclusive | neighbour | turns | tokens in/out | cost/run",
    "--- | --- | --- | --- | --- | --- | --- | --- | --- | --- | ---",
  ];
  const done = results.filter((r) => !r.error);
  const rate = (rs: RunResult[]) => {
    const conclusive = rs.filter((r) => !r.inconclusive);
    return conclusive.length === 0 ? "-" : `${conclusive.filter((r) => r.pass).length}/${conclusive.length}`;
  };
  for (const skill of [...new Set(results.map((r) => r.skill))]) {
    const all = results.filter((r) => r.skill === skill);
    const rs = done.filter((r) => r.skill === skill);
    const by = (k: Kind) => rate(rs.filter((r) => r.kind === k));
    const withNeighbour = rs.filter((r) => r.instead !== undefined);
    const neighbour =
      withNeighbour.length === 0 ? "-" : `${withNeighbour.filter((r) => r.loaded.includes(r.instead as string)).length}/${withNeighbour.length}`;
    lines.push(
      [
        skill,
        by("should-trigger"),
        by("should-ignore"),
        by("edge"),
        rate(rs),
        String(all.length - rs.length),
        String(rs.filter((r) => r.inconclusive).length),
        neighbour,
        mean(rs.map((r) => r.turns)).toFixed(1),
        `${Math.round(mean(rs.map((r) => r.inputTokens)))}/${Math.round(mean(rs.map((r) => r.outputTokens)))}`,
        `$${mean(rs.map((r) => r.costUsd)).toFixed(4)}`,
      ].join(" | "),
    );
  }
  if (results.some((r) => r.inconclusive)) {
    lines.push("", "inconclusive runs hit the turn cap on a should-ignore prompt; rerun them with a higher --max-turns before trusting the ignore rate");
  }
  const groups = new Map<string, RunResult[]>();
  for (const r of done.filter((x) => !x.inconclusive)) {
    const key = `${r.skill}\n${r.prompt}`;
    groups.set(key, [...(groups.get(key) ?? []), r]);
  }
  const failing = [...groups.values()].filter((rs) => rs.some((r) => !r.pass));
  if (failing.length > 0) {
    lines.push("", "failed prompts:");
    for (const rs of failing) {
      const r = rs[0];
      const bad = rs.filter((x) => !x.pass);
      const loads = [...new Set(bad.flatMap((x) => x.loaded))];
      let why = `${r.expected ? "expected" : "did not expect"} ${r.skill}, loaded [${loads.join(", ")}]`;
      if (r.instead !== undefined) why += `, should go to ${r.instead}`;
      const capped = bad.filter((x) => x.capped && x.loaded.length === 0).length;
      if (r.expected && capped > 0) why += `, ${capped} hit the turn cap with nothing loaded`;
      lines.push(`- ${r.skill} ${r.kind} ${bad.length}/${rs.length} failed: ${r.prompt.slice(0, 80)} (${why})`);
    }
  }
  const errored = results.filter((r) => r.error);
  if (errored.length > 0) {
    lines.push("", "errored runs:");
    for (const r of errored) lines.push(`- ${r.skill} ${r.kind}: ${r.prompt.slice(0, 80)} (${r.detail ?? "no result in the transcript"})`);
  }
  return lines.join("\n");
}

export function skillNames(skillsDir: string): string[] {
  return readdirSync(skillsDir, { withFileTypes: true })
    .filter((d) => d.isDirectory() && existsSync(join(skillsDir, d.name, "SKILL.md")))
    .map((d) => d.name)
    .sort();
}

export function loadEvals(skillsDir: string): { files: EvalFile[]; problems: string[] } {
  const skills = skillNames(skillsDir);
  const files: EvalFile[] = [];
  const problems: string[] = [];
  for (const name of skills) {
    const path = join(skillsDir, name, "evals", "triggers.json");
    if (!existsSync(path)) continue;
    let file: EvalFile;
    try {
      file = JSON.parse(readFileSync(path, "utf8"));
    } catch (e) {
      problems.push(`${path}: ${e instanceof Error ? e.message : String(e)}`);
      continue;
    }
    for (const p of validate(file, name, skills)) problems.push(`${path}: ${p}`);
    files.push(file);
  }
  return { files, problems };
}

interface Options {
  runs: number;
  only: string[];
  model: string | null;
  maxTurns: number;
  maxBudgetUsd: number;
  timeoutSec: number;
  out: string | null;
  overwrite: boolean;
  check: boolean;
  yes: boolean;
}

export function parseArgs(argv: string[]): Options {
  const o: Options = {
    runs: 3,
    only: [],
    model: null,
    maxTurns: 2,
    maxBudgetUsd: 0.5,
    timeoutSec: 300,
    out: null,
    overwrite: false,
    check: false,
    yes: false,
  };
  for (let i = 0; i < argv.length; i++) {
    const a = argv[i];
    const next = () => {
      const v = argv[++i];
      if (v === undefined) throw new Error(`${a} needs a value`);
      return v;
    };
    if (a === "--runs") o.runs = Number(next());
    else if (a === "--skill") o.only.push(next());
    else if (a === "--model") o.model = next();
    else if (a === "--max-turns") o.maxTurns = Number(next());
    else if (a === "--max-budget-usd") o.maxBudgetUsd = Number(next());
    else if (a === "--timeout") o.timeoutSec = Number(next());
    else if (a === "--out") o.out = next();
    else if (a === "--overwrite") o.overwrite = true;
    else if (a === "--check") o.check = true;
    else if (a === "--yes") o.yes = true;
    else throw new Error(`unknown argument ${a}`);
  }
  if (!Number.isInteger(o.runs) || o.runs < 1) throw new Error("--runs must be a positive whole number");
  if (!Number.isInteger(o.maxTurns) || o.maxTurns < 1) throw new Error("--max-turns must be a positive whole number");
  if (!Number.isFinite(o.maxBudgetUsd) || o.maxBudgetUsd <= 0) throw new Error("--max-budget-usd must be a positive number");
  if (!Number.isInteger(o.timeoutSec) || o.timeoutSec < 1) throw new Error("--timeout must be a positive whole number");
  return o;
}

// Stop after this many errored runs in a row: claude is missing, logged out or rate limited, and every
// further run would fail the same way.
const MAX_ERRORS_IN_A_ROW = 5;

interface Finished {
  stdout: string;
  stderr: string;
  timedOut: boolean;
}

type Terminate = (force?: boolean) => void;

const KILL_GRACE_MS = 2000;

function signalGroup(child: ChildProcess, signal: NodeJS.Signals): void {
  const pid = child.pid;
  if (pid === undefined) return;
  try {
    process.kill(-pid, signal);
    return;
  } catch {
    // The group is gone after the leader exits; the direct child may still need the signal.
  }
  try {
    child.kill(signal);
  } catch {
    // The child already exited.
  }
}

function runClaude(args: string[], cwd: string, timeoutMs: number, onStart: (terminate: Terminate) => void): Promise<Finished> {
  return new Promise((done) => {
    const child = spawn("claude", args, { cwd, detached: true, stdio: ["ignore", "pipe", "pipe"] });
    let stdout = "";
    let stderr = "";
    let timedOut = false;
    let ended = false;
    let finished = false;
    let terminating = false;
    let escalated = false;
    let escalateTimer: NodeJS.Timeout | null = null;
    const finish = () => {
      if (finished || !ended || (terminating && !escalated)) return;
      finished = true;
      clearTimeout(timer);
      if (escalateTimer) clearTimeout(escalateTimer);
      done({ stdout, stderr, timedOut });
    };
    const escalate = () => {
      if (escalated) return;
      escalated = true;
      signalGroup(child, "SIGKILL");
      finish();
    };
    const terminate: Terminate = (force = false) => {
      if (finished) return;
      if (force) {
        if (escalateTimer) clearTimeout(escalateTimer);
        escalate();
        return;
      }
      if (terminating) return;
      terminating = true;
      signalGroup(child, "SIGTERM");
      escalateTimer = setTimeout(escalate, KILL_GRACE_MS);
    };
    child.stdout?.setEncoding("utf8").on("data", (d: string) => (stdout += d));
    child.stderr?.setEncoding("utf8").on("data", (d: string) => (stderr = (stderr + d).slice(-2000)));
    const timer = setTimeout(() => {
      timedOut = true;
      terminate();
    }, timeoutMs);
    child.on("error", (e) => {
      stderr += String(e);
      ended = true;
      finish();
    });
    child.on("close", () => {
      ended = true;
      finish();
    });
    onStart(terminate);
  });
}

function git(root: string, ...args: string[]): string {
  return execFileSync("git", ["-C", root, ...args], { encoding: "utf8" }).trim();
}

async function main(): Promise<void> {
  const root = resolve(import.meta.dir, "..");
  const skillsDir = join(root, "skills");
  const o = parseArgs(process.argv.slice(2));
  const { files, problems } = loadEvals(skillsDir);
  if (problems.length > 0) {
    console.error(problems.join("\n"));
    process.exit(1);
  }
  const chosen = o.only.length === 0 ? files : files.filter((f) => o.only.includes(f.skill));
  for (const name of o.only) if (!files.some((f) => f.skill === name)) throw new Error(`no evals for skill ${name}`);
  if (o.check) {
    console.log(`skill-evals: ${chosen.length} eval files ok`);
    return;
  }
  const total = chosen.reduce((n, f) => n + f.cases.length, 0) * o.runs;
  if (!o.yes) {
    console.error(
      `skill-evals: this would start ${total} paid claude -p runs (${chosen.length} skills, ${o.runs} per prompt), ` +
        `worst case $${(total * o.maxBudgetUsd).toFixed(2)} at the $${o.maxBudgetUsd} per-run budget cap, ` +
        "roughly $0.10 to $0.40 each on Opus. Nothing ran. Pass --yes to start, or --check to validate the files.",
    );
    process.exit(2);
  }

  // Fail on a bad --out path now, not after the paid runs.
  if (o.out) {
    if (!o.overwrite && existsSync(o.out) && statSync(o.out).size > 0) {
      throw new Error(`--out ${o.out} is not empty; pass --overwrite to replace it`);
    }
    writeFileSync(o.out, "");
  }

  const version = spawnSync("claude", ["--version"], { encoding: "utf8" });
  if (version.status !== 0) throw new Error(`claude --version failed: ${version.error ?? version.stderr}`);
  const claudeVersion = version.stdout.trim();
  const commit = git(root, "rev-parse", "HEAD");
  if (git(root, "status", "--porcelain", "--", "skills") !== "") {
    console.error("skill-evals: warning: skills/ has uncommitted changes; the evals run against HEAD and do not see them");
  }

  const skills = skillNames(skillsDir);
  // A detached worktree of HEAD is the clean environment: no uncommitted work, no session history.
  // Edits and shell are off, so one worktree serves every run.
  const work = mkdtempSync(join(tmpdir(), "skill-evals-"));
  const tree = join(work, "repo");
  const results: RunResult[] = [];
  let stopped = "";
  let current: Terminate | null = null;
  let interrupts = 0;
  const stop = (signal: string) => {
    stopped = `interrupted by ${signal}`;
    interrupts++;
    current?.(interrupts > 1);
  };
  process.on("SIGINT", () => stop("SIGINT"));
  process.on("SIGTERM", () => stop("SIGTERM"));
  let errorsInARow = 0;
  let worktreeAdded = false;
  try {
    execFileSync("git", ["-C", root, "worktree", "add", "--detach", tree, "HEAD"], { stdio: "ignore" });
    worktreeAdded = true;
    runs: for (const file of chosen) {
      for (const c of file.cases) {
        for (let n = 0; n < o.runs; n++) {
          if (stopped) break runs;
          const args = [
            "-p",
            c.prompt,
            "--output-format",
            "stream-json",
            "--verbose",
            "--no-session-persistence",
            // Project settings only: user-level skills and memory would compete with the skills
            // under test and make results differ between machines. Installed plugins still load.
            "--setting-sources",
            "project",
            "--strict-mcp-config",
            "--max-turns",
            String(o.maxTurns),
            "--max-budget-usd",
            String(o.maxBudgetUsd),
            // The subagent tool is Agent in current CLI versions and Task in older ones.
            "--disallowedTools",
            "Bash",
            "Edit",
            "Write",
            "NotebookEdit",
            "Agent",
            "Task",
            "WebFetch",
            "WebSearch",
          ];
          if (o.model) args.push("--model", o.model);
          const run = await runClaude(args, tree, o.timeoutSec * 1000, (terminate) => (current = terminate));
          current = null;
          if (stopped) break runs;
          const r = grade(file.skill, c, parseRun(run.stdout, skills));
          if (r.error) r.detail = run.timedOut ? `timed out after ${o.timeoutSec}s` : run.stderr.trim().split("\n").at(-1) || undefined;
          results.push(r);
          if (o.out) appendFileSync(o.out, `${JSON.stringify({ ...r, run: n + 1, commit, claudeVersion })}\n`);
          console.error(`${r.error ? "ERROR" : r.pass ? "pass" : "FAIL"} ${file.skill} ${c.kind} #${n + 1}: ${c.prompt.slice(0, 60)}`);
          errorsInARow = r.error ? errorsInARow + 1 : 0;
          if (errorsInARow >= MAX_ERRORS_IN_A_ROW) {
            stopped = `stopped after ${errorsInARow} errored runs in a row: ${r.detail ?? "no result in the transcript"}`;
            break runs;
          }
        }
      }
    }
  } finally {
    try {
      if (worktreeAdded) {
        execFileSync("git", ["-C", root, "worktree", "remove", "--force", tree], { stdio: "ignore" });
      } else {
        // A failed add can leave a partial registration; a failed remove then only means there was none.
        spawnSync("git", ["-C", root, "worktree", "remove", "--force", tree], { stdio: "ignore" });
      }
    } finally {
      rmSync(work, { recursive: true, force: true });
    }
  }
  const models = [...new Set(results.map((r) => r.model).filter((m) => m !== ""))].join(", ") || "unknown";
  console.log(`model ${models} · ${claudeVersion} · commit ${commit.slice(0, 12)} · ${results.length} of ${total} runs\n`);
  console.log(summarize(results));
  if (stopped) {
    console.error(`skill-evals: ${stopped}`);
    process.exit(stopped.startsWith("interrupted") ? 130 : 1);
  }
  process.exit(results.every((r) => r.pass) ? 0 : 1);
}

if (import.meta.main) await main();

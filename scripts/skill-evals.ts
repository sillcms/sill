// Trigger evals for the agent skills in skills/: does a prompt load the skill it should, and leave alone
// the ones it should not? Each skill's cases live in skills/<name>/evals/triggers.json.
import { execFileSync, spawnSync } from "node:child_process";
import { existsSync, mkdtempSync, readdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";

export type Kind = "should-trigger" | "should-ignore" | "edge";

export interface Case {
  kind: Kind;
  prompt: string;
  // Edge cases state the expected outcome; the other kinds imply it.
  trigger?: boolean;
  // The neighbouring skill that should take the prompt instead, for the report.
  instead?: string;
  why?: string;
}

export interface EvalFile {
  skill: string;
  cases: Case[];
}

export interface RunStats {
  loaded: string[];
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
  expected: boolean;
  pass: boolean;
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
  const problems: string[] = [];
  if (file.skill !== dirName) problems.push(`skill is "${file.skill}", folder is "${dirName}"`);
  const cases = Array.isArray(file.cases) ? file.cases : [];
  if (cases.length < MIN_CASES || cases.length > MAX_CASES) {
    problems.push(`${cases.length} cases, want ${MIN_CASES} to ${MAX_CASES}`);
  }
  for (const kind of KINDS) {
    if (!cases.some((c) => c.kind === kind)) problems.push(`no ${kind} case`);
  }
  const seen = new Set<string>();
  cases.forEach((c, i) => {
    const at = `case ${i + 1}`;
    if (!KINDS.includes(c.kind)) problems.push(`${at}: unknown kind "${c.kind}"`);
    if (typeof c.prompt !== "string" || c.prompt.trim() === "") problems.push(`${at}: empty prompt`);
    else if (seen.has(c.prompt)) problems.push(`${at}: duplicate prompt`);
    else seen.add(c.prompt);
    if (c.kind === "edge" && typeof c.trigger !== "boolean") problems.push(`${at}: edge case needs trigger true or false`);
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
  message?: { content?: ContentBlock[] };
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
  if (block.name === "Skill" && typeof block.input?.skill === "string") {
    const name = block.input.skill.replace(/^.*:/, "");
    return skills.includes(name) ? name : null;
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
  const stats: RunStats = { loaded, turns: 0, inputTokens: 0, outputTokens: 0, costUsd: 0, error: true };
  for (const line of stream.split("\n")) {
    if (line.trim() === "") continue;
    let event: StreamEvent;
    try {
      event = JSON.parse(line);
    } catch {
      continue;
    }
    if (event.type === "assistant") {
      for (const block of event.message?.content ?? []) {
        const name = loadedBy(block, skills);
        if (name && !loaded.includes(name)) loaded.push(name);
      }
    }
    if (event.type === "result") {
      const u = event.usage ?? {};
      stats.turns = event.num_turns ?? 0;
      stats.inputTokens = (u.input_tokens ?? 0) + (u.cache_creation_input_tokens ?? 0) + (u.cache_read_input_tokens ?? 0);
      stats.outputTokens = u.output_tokens ?? 0;
      stats.costUsd = event.total_cost_usd ?? 0;
      // The turn cap only stops the run after the agent has chosen its skills, so it is not a failure.
      stats.error = event.is_error === true && event.subtype !== "error_max_turns";
    }
  }
  return stats;
}

export function grade(skill: string, c: Case, stats: RunStats): RunResult {
  const want = expected(c);
  return {
    skill,
    kind: c.kind,
    prompt: c.prompt,
    expected: want,
    ...stats,
    pass: !stats.error && stats.loaded.includes(skill) === want,
  };
}

function mean(xs: number[]): number {
  return xs.length === 0 ? 0 : xs.reduce((a, b) => a + b, 0) / xs.length;
}

// One line per skill: pass rate by kind, then the mean cost of a run, so a skill that keeps its score
// while costing twice as much shows up.
export function summarize(results: RunResult[]): string {
  const lines = ["skill | trigger | ignore | edge | total | turns | tokens in/out | cost/run", "--- | --- | --- | --- | --- | --- | --- | ---"];
  const rate = (rs: RunResult[]) => (rs.length === 0 ? "-" : `${rs.filter((r) => r.pass).length}/${rs.length}`);
  for (const skill of [...new Set(results.map((r) => r.skill))]) {
    const rs = results.filter((r) => r.skill === skill);
    const by = (k: Kind) => rate(rs.filter((r) => r.kind === k));
    lines.push(
      [
        skill,
        by("should-trigger"),
        by("should-ignore"),
        by("edge"),
        rate(rs),
        mean(rs.map((r) => r.turns)).toFixed(1),
        `${Math.round(mean(rs.map((r) => r.inputTokens)))}/${Math.round(mean(rs.map((r) => r.outputTokens)))}`,
        `$${mean(rs.map((r) => r.costUsd)).toFixed(4)}`,
      ].join(" | "),
    );
  }
  const failed = results.filter((r) => !r.pass);
  if (failed.length > 0) {
    lines.push("", "failed runs:");
    for (const r of failed) {
      const why = r.error ? "run errored" : `${r.expected ? "expected" : "did not expect"} ${r.skill}, loaded [${r.loaded.join(", ")}]`;
      lines.push(`- ${r.skill} ${r.kind}: ${r.prompt.slice(0, 80)} (${why})`);
    }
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
  out: string | null;
  check: boolean;
}

function parseArgs(argv: string[]): Options {
  const o: Options = { runs: 3, only: [], model: null, maxTurns: 2, out: null, check: false };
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
    else if (a === "--out") o.out = next();
    else if (a === "--check") o.check = true;
    else throw new Error(`unknown argument ${a}`);
  }
  if (!Number.isInteger(o.runs) || o.runs < 1) throw new Error("--runs must be a positive whole number");
  if (!Number.isInteger(o.maxTurns) || o.maxTurns < 1) throw new Error("--max-turns must be a positive whole number");
  return o;
}

function main(): void {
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

  const skills = skillNames(skillsDir);
  // A detached worktree of HEAD is the clean environment: no uncommitted work, no session history.
  // Edits and shell are off, so one worktree serves every run.
  const work = mkdtempSync(join(tmpdir(), "skill-evals-"));
  const tree = join(work, "repo");
  execFileSync("git", ["-C", root, "worktree", "add", "--detach", tree, "HEAD"], { stdio: "ignore" });
  const results: RunResult[] = [];
  try {
    for (const file of chosen) {
      for (const c of file.cases) {
        for (let n = 0; n < o.runs; n++) {
          const args = [
            "-p",
            c.prompt,
            "--output-format",
            "stream-json",
            "--verbose",
            "--no-session-persistence",
            // Project settings only: user-level skills, plugins and memory would compete with the
            // skills under test and make results differ between machines.
            "--setting-sources",
            "project",
            "--max-turns",
            String(o.maxTurns),
            "--disallowedTools",
            "Bash",
            "Edit",
            "Write",
            "NotebookEdit",
            "Agent",
            "WebFetch",
            "WebSearch",
          ];
          if (o.model) args.push("--model", o.model);
          const run = spawnSync("claude", args, { cwd: tree, encoding: "utf8", maxBuffer: 64 * 1024 * 1024 });
          const stats = parseRun(run.stdout ?? "", skills);
          const r = grade(file.skill, c, stats);
          results.push(r);
          console.error(`${r.pass ? "pass" : "FAIL"} ${file.skill} ${c.kind} #${n + 1}: ${c.prompt.slice(0, 60)}`);
        }
      }
    }
  } finally {
    execFileSync("git", ["-C", root, "worktree", "remove", "--force", tree], { stdio: "ignore" });
    rmSync(work, { recursive: true, force: true });
  }
  if (o.out) writeFileSync(o.out, results.map((r) => JSON.stringify(r)).join("\n") + "\n");
  console.log(summarize(results));
  process.exit(results.every((r) => r.pass) ? 0 : 1);
}

if (import.meta.main) main();

import { describe, expect, test } from "bun:test";
import { join } from "node:path";
import { existsSync, readdirSync } from "node:fs";
import { type Case, type EvalFile, grade, loadEvals, parseArgs, parseRun, summarize, validate } from "./skill-evals";

const skills = ["go-expert", "go-performance", "writing-prs"];

function file(cases: Case[]): EvalFile {
  return { skill: "go-expert", cases };
}

function tenCases(): Case[] {
  return [
    ...Array.from({ length: 4 }, (_, i): Case => ({ kind: "should-trigger", prompt: `go ${i}` })),
    ...Array.from({ length: 4 }, (_, i): Case => ({ kind: "should-ignore", prompt: `not go ${i}` })),
    { kind: "edge", prompt: "edge a", trigger: true, why: "a" },
    { kind: "edge", prompt: "edge b", trigger: false, instead: "go-performance", why: "b" },
  ];
}

describe("validate", () => {
  test("accepts a file with every kind and 10 cases", () => {
    expect(validate(file(tenCases()), "go-expert", skills)).toEqual([]);
  });

  test("rejects too few cases, a missing kind and a folder mismatch", () => {
    const cases = tenCases().filter((c) => c.kind !== "edge");
    expect(validate(file(cases), "go-performance", skills)).toEqual([
      'skill is "go-expert", folder is "go-performance"',
      "8 cases, want 10 to 20",
      "no edge case",
    ]);
  });

  test("an edge case must state its outcome and only edge cases may", () => {
    const cases = tenCases();
    cases[8] = { kind: "edge", prompt: "edge a", why: "a" };
    cases[0] = { kind: "should-trigger", prompt: "go 0", trigger: false };
    expect(validate(file(cases), "go-expert", skills)).toEqual([
      "case 1: only edge cases set trigger",
      "case 9: edge case needs trigger true or false",
    ]);
  });

  test("an edge case needs a why", () => {
    const cases = tenCases();
    cases[9] = { kind: "edge", prompt: "edge b", trigger: false, why: " " };
    expect(validate(file(cases), "go-expert", skills)).toEqual(["case 10: edge case needs a why"]);
  });

  test("reports a file or case that is not an object instead of throwing", () => {
    expect(validate(null as unknown as EvalFile, "go-expert", skills)).toEqual(["not a JSON object"]);
    const cases: unknown[] = tenCases();
    cases[3] = null;
    expect(validate(file(cases as Case[]), "go-expert", skills)).toEqual(["case 4: not an object"]);
  });

  test("instead must name another existing skill, on a case that should not trigger", () => {
    const cases = tenCases();
    cases[4] = { kind: "should-ignore", prompt: "not go 0", instead: "no-such-skill" };
    cases[5] = { kind: "should-ignore", prompt: "not go 1", instead: "go-expert" };
    cases[0] = { kind: "should-trigger", prompt: "go 0", instead: "writing-prs" };
    cases[1] = { kind: "should-trigger", prompt: "go 2" };
    expect(validate(file(cases), "go-expert", skills)).toEqual([
      "case 1: instead set on a case that should trigger",
      "case 3: duplicate prompt",
      'case 5: instead "no-such-skill" is not another skill',
      'case 6: instead "go-expert" is not another skill',
    ]);
  });
});

const stream = [
  JSON.stringify({ type: "system", subtype: "init", model: "claude-opus-5-5" }),
  JSON.stringify({ type: "assistant", message: { id: "m1", content: [{ type: "text", text: "Loading the skill." }] } }),
  JSON.stringify({ type: "assistant", message: { id: "m1", content: [{ type: "tool_use", name: "Skill", input: { skill: "go-expert" } }] } }),
  JSON.stringify({
    type: "assistant",
    message: {
      id: "m2",
      content: [
        { type: "tool_use", name: "Read", input: { file_path: "/tmp/x/repo/skills/writing-prs/SKILL.md" } },
        { type: "tool_use", name: "Read", input: { file_path: "/tmp/x/repo/skills/go-performance/references/pgx.md" } },
        { type: "tool_use", name: "Skill", input: { skill: "superpowers:brainstorming" } },
        { type: "tool_use", name: "Skill", input: { skill: "plugin:go-performance" } },
        { type: "tool_use", name: "Skill", input: { skill: "go-expert" } },
      ],
    },
  }),
  "not json",
  JSON.stringify({
    type: "result",
    num_turns: 3,
    total_cost_usd: 0.0123,
    is_error: false,
    usage: { input_tokens: 10, cache_creation_input_tokens: 200, cache_read_input_tokens: 3000, output_tokens: 45 },
  }),
].join("\n");

describe("parseRun", () => {
  test("counts Skill calls and SKILL.md reads of repository skills once each, with their turn, and reads the cost", () => {
    expect(parseRun(stream, skills)).toEqual({
      loaded: ["go-expert", "writing-prs"],
      loadTurn: { "go-expert": 1, "writing-prs": 2 },
      capped: false,
      model: "claude-opus-5-5",
      turns: 3,
      inputTokens: 3210,
      outputTokens: 45,
      costUsd: 0.0123,
      error: false,
    });
  });

  test("a run with no result line is an error", () => {
    expect(parseRun("", skills).error).toBe(true);
  });

  test("hitting the turn cap is not an error, other failed results are", () => {
    const result = (subtype: string) => JSON.stringify({ type: "result", subtype, is_error: true, num_turns: 5 });
    expect(parseRun(result("error_max_turns"), skills)).toMatchObject({ error: false, capped: true });
    expect(parseRun(result("error_during_execution"), skills).error).toBe(true);
  });
});

describe("grade", () => {
  const stats = parseRun(stream, skills);

  test("passes when the loaded set matches the expectation", () => {
    expect(grade("go-expert", { kind: "should-trigger", prompt: "p" }, stats).pass).toBe(true);
    expect(grade("go-performance", { kind: "should-ignore", prompt: "p" }, stats).pass).toBe(true);
    expect(grade("writing-prs", { kind: "edge", prompt: "p", trigger: false }, stats).pass).toBe(false);
  });

  test("an errored run fails even when the skill loaded", () => {
    expect(grade("go-expert", { kind: "should-trigger", prompt: "p" }, { ...stats, error: true }).pass).toBe(false);
  });
});

test("summarize reports pass rate by kind, errors apart, next to the neighbour rate, turns, tokens and cost", () => {
  const stats = parseRun(stream, skills);
  const results = [
    grade("go-expert", { kind: "should-trigger", prompt: "add a handler" }, stats),
    grade("go-expert", { kind: "should-ignore", prompt: "write the PR", instead: "writing-prs" }, stats),
    grade("go-expert", { kind: "should-ignore", prompt: "write the PR", instead: "writing-prs" }, { ...stats, loaded: [] }),
    grade("go-expert", { kind: "edge", prompt: "vet report", trigger: true, why: "w" }, { ...stats, turns: 5, costUsd: 0.0277 }),
    { ...grade("go-expert", { kind: "should-trigger", prompt: "add a route" }, { ...stats, error: true }), detail: "timed out after 300s" },
  ];
  const out = summarize(results).split("\n");
  expect(out[2]).toBe("go-expert | 1/1 | 1/2 | 1/1 | 3/4 | 1 | 1/2 | 3.5 | 3210/45 | $0.0162");
  expect(out).toContain(
    "- go-expert should-ignore 1/2 failed: write the PR (did not expect go-expert, loaded [go-expert, writing-prs], should go to writing-prs)",
  );
  expect(out.at(-1)).toBe("- go-expert should-trigger: add a route (timed out after 300s)");
});

test("summarize notes runs that hit the turn cap before any skill loaded", () => {
  const capped = { ...parseRun(stream, skills), loaded: [], capped: true };
  const out = summarize([grade("go-expert", { kind: "should-trigger", prompt: "p" }, capped)]);
  expect(out).toContain("(expected go-expert, loaded [], 1 hit the turn cap with nothing loaded)");
});

test("paid runs need --yes, and bad numbers are refused", () => {
  expect(parseArgs([]).yes).toBe(false);
  expect(parseArgs(["--yes", "--timeout", "60"])).toMatchObject({ yes: true, timeoutSec: 60 });
  expect(() => parseArgs(["--timeout", "0"])).toThrow();
  expect(() => parseArgs(["--help"])).toThrow();
});

test("the checked-in eval files are valid", () => {
  const { files, problems } = loadEvals(join(import.meta.dir, "..", "skills"));
  expect(problems).toEqual([]);
  const dir = join(import.meta.dir, "..", "skills");
  const withEvals = readdirSync(dir).filter((d) => existsSync(join(dir, d, "evals", "triggers.json")));
  expect(files.map((f) => f.skill).sort()).toEqual(withEvals.sort());
  expect(files.length).toBeGreaterThanOrEqual(9);
});

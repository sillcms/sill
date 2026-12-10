import { describe, expect, test } from "bun:test";
import { join } from "node:path";
import { type Case, type EvalFile, grade, loadEvals, parseRun, summarize, validate } from "./skill-evals";

const skills = ["go-expert", "go-performance", "writing-prs"];

function file(cases: Case[]): EvalFile {
  return { skill: "go-expert", cases };
}

function tenCases(): Case[] {
  return [
    ...Array.from({ length: 4 }, (_, i): Case => ({ kind: "should-trigger", prompt: `go ${i}` })),
    ...Array.from({ length: 4 }, (_, i): Case => ({ kind: "should-ignore", prompt: `not go ${i}` })),
    { kind: "edge", prompt: "edge a", trigger: true },
    { kind: "edge", prompt: "edge b", trigger: false, instead: "go-performance" },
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
    cases[8] = { kind: "edge", prompt: "edge a" };
    cases[0] = { kind: "should-trigger", prompt: "go 0", trigger: false };
    expect(validate(file(cases), "go-expert", skills)).toEqual([
      "case 1: only edge cases set trigger",
      "case 9: edge case needs trigger true or false",
    ]);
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
  JSON.stringify({ type: "system", subtype: "init" }),
  JSON.stringify({
    type: "assistant",
    message: {
      content: [
        { type: "text", text: "Loading the skill." },
        { type: "tool_use", name: "Skill", input: { skill: "go-expert" } },
      ],
    },
  }),
  JSON.stringify({
    type: "assistant",
    message: {
      content: [
        { type: "tool_use", name: "Read", input: { file_path: "/tmp/x/repo/skills/writing-prs/SKILL.md" } },
        { type: "tool_use", name: "Read", input: { file_path: "/tmp/x/repo/skills/go-performance/references/pgx.md" } },
        { type: "tool_use", name: "Skill", input: { skill: "superpowers:brainstorming" } },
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
  test("counts Skill calls and SKILL.md reads of repository skills once each, and reads the cost", () => {
    expect(parseRun(stream, skills)).toEqual({
      loaded: ["go-expert", "writing-prs"],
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
    expect(parseRun(result("error_max_turns"), skills).error).toBe(false);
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

test("summarize reports pass rate by kind next to turns, tokens and cost", () => {
  const stats = parseRun(stream, skills);
  const results = [
    grade("go-expert", { kind: "should-trigger", prompt: "add a handler" }, stats),
    grade("go-expert", { kind: "should-ignore", prompt: "write the PR" }, stats),
    grade("go-expert", { kind: "edge", prompt: "vet report", trigger: true }, { ...stats, turns: 5, costUsd: 0.0277 }),
  ];
  const out = summarize(results).split("\n");
  expect(out[2]).toBe("go-expert | 1/1 | 0/1 | 1/1 | 2/3 | 3.7 | 3210/45 | $0.0174");
  expect(out.at(-1)).toBe("- go-expert should-ignore: write the PR (did not expect go-expert, loaded [go-expert, writing-prs])");
});

test("the checked-in eval files are valid", () => {
  const { files, problems } = loadEvals(join(import.meta.dir, "..", "skills"));
  expect(problems).toEqual([]);
  expect(files.map((f) => f.skill)).toEqual([
    "adversarial-reviewer",
    "go-expert",
    "go-performance",
    "judging-alternatives",
    "modern-go",
    "reviewing-changes",
    "writing-cms-docs",
    "writing-comments",
    "writing-prs",
  ]);
});

import { afterAll, beforeAll, describe, expect, test } from "bun:test";
import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { spawnSync } from "node:child_process";
import { fileURLToPath } from "node:url";

const brief = fileURLToPath(new URL("../skills/writing-briefs/scripts/brief.sh", import.meta.url));

// A fake gh answers `gh <issue|pr> view N --json FIELD --jq .FIELD` from the file <issue|pr>-FIELD.
let dir = "";
const gh: Record<string, string> = {};
function fake(answers: Record<string, string>) {
  for (const [name, value] of Object.entries({ ...gh, ...answers })) writeFileSync(join(dir, name), value);
}

beforeAll(() => {
  dir = mkdtempSync(join(tmpdir(), "brief-test-"));
  // An answer of FAIL makes that gh call exit 1.
  writeFileSync(join(dir, "gh"), '#!/bin/sh\nf="$(dirname "$0")/$1-$5"\n[ "$(cat "$f")" = FAIL ] && exit 1\ncat "$f"\n', { mode: 0o755 });
  Object.assign(gh, {
    "issue-state": "OPEN\n",
    "issue-title": "Add a widget\n",
    "issue-body": "Some text.\r\n\r\n## Acceptance checks\r\n- The widget shows.\r\n- It hides on close.\r\n\r\n## Notes\r\nnot a check\n",
    "pr-title": "Widget (#12)\n",
    "pr-headRefOid": "abc123\n",
    "pr-headRefName": "feat/widget\n",
  });
});
afterAll(() => rmSync(dir, { recursive: true, force: true }));

function run(answers: Record<string, string>, ...args: string[]) {
  fake(answers);
  const r = spawnSync(brief, args, { encoding: "utf8", env: { ...process.env, PATH: `${dir}:${process.env.PATH}` } });
  return { code: r.status, out: r.stdout, err: r.stderr };
}

const build = ["build", "--issue", "12", "--set", "GOAL=Show a widget", "--set", "BASE_SHA=def456", "--set", "BRANCH=feat/widget", "--set", "WORKTREE=/tmp/w", "--set", "SHARED_RULES=skip: no wave", "--set", "SKILLS=tanstack-admin", "--set", "MIGRATION_NUMBER=skip: no migration"];
const merge = ["merge-request", "--issue", "12", "--pr", "34", "--set", "TIER=medium", "--set", "REVIEW_URL=https://example.com/review", "--set", "VERDICT=PASS", "--set", "REVIEWED_SHA=abc123", "--set", "REVIEWER_FAMILY=other", "--set", "PROCESS_REVIEW=skip: no process text", "--set", "SECURITY_CHECK=skip: not sensitive", "--set", "QA_REPORT=skip: no admin change", "--set", "REPLIES_PATH=skip: no findings", "--set", "ROUND=1", "--set", "CHAIN_NOTE=skip: head did not move"];

describe("brief.sh renders", () => {
  test("a build brief with the issue, title and acceptance checks from gh", () => {
    const r = run({}, ...build);
    expect(r.err).toMatch(/^brief sha256: [0-9a-f]{64}$/m);
    expect(r.code).toBe(0);
    expect(r.out).toStartWith("# Build #12: Add a widget\n");
    expect(r.out).toContain("Acceptance checks:\n- The widget shows.\n- It hides on close.\n\n## Steps");
    expect(r.out).not.toContain("not a check");
  });

  test("acceptance checks under an Acceptance criteria heading", () => {
    const r = run({ "issue-body": "## Acceptance criteria\n1. The widget shows.\n\n## Notes\nnot a check\n" }, ...build);
    expect(r.code).toBe(0);
    expect(r.out).toContain("Acceptance checks:\n1. The widget shows.\n\n## Steps");
    expect(r.out).not.toContain("not a check");
  });

  test("a merge request with the pull request's head, and stated skips", () => {
    const r = run({}, ...merge);
    expect(r.code).toBe(0);
    expect(r.out).toContain("Head when this brief was rendered: abc123 (");
    expect(r.out).toContain("Security check: skip: not sensitive");
  });
});

describe("brief.sh treats gh text as data", () => {
  test("a {{SLOT}} in the issue title is printed as is, not filled", () => {
    const r = run({ "issue-title": "Explain {{GOAL}} and {{NOPE}}\n" }, ...build);
    expect(r.code).toBe(0);
    expect(r.out).toStartWith("# Build #12: Explain {{GOAL}} and {{NOPE}}\n");
    expect(r.out).toContain("Goal: Show a widget\n");
  });
});

describe("brief.sh refuses", () => {
  test("a slot left unfilled", () => {
    const r = run({}, "build", "--issue", "12", "--set", "BASE_SHA=x");
    expect(r.code).toBe(1);
    expect(r.err).toContain("unfilled slots: {{BRANCH}} {{GOAL}}");
    expect(r.out).toBe("");
  });

  test("an empty slot", () => {
    const empty = run({}, ...build.map((a) => (a.startsWith("GOAL=") ? "GOAL=" : a)));
    expect(empty.code).toBe(1);
    expect(empty.err).toContain("{{GOAL}} is empty");
    expect(empty.out).toBe("");
  });

  test("an issue with no acceptance heading", () => {
    const r = run({ "issue-body": "## Checks\n1. The widget shows.\n" }, ...build);
    expect(r.code).toBe(1);
    expect(r.err).toContain("{{ACCEPTANCE_CHECKS}} is empty; give a value, or skip: <reason>");
    expect(r.out).toBe("");
  });

  test("a #N other than the issue, the pull request or an allowed reference", () => {
    const stray = build.map((a) => (a.startsWith("GOAL=") ? "GOAL=Show a widget, as in #99" : a));
    const r = run({}, ...stray);
    expect(r.code).toBe(1);
    expect(r.err).toContain("references other than #12: #99");
    expect(r.out).toBe("");
    expect(run({}, ...stray, "--allow-ref", "99").code).toBe(0);
  });

  test("a stray #N inside a code span or a URL, and one that only resembles an allowed reference", () => {
    for (const goal of ["GOAL=Run `gh issue view #99`", "GOAL=See https://example.com/a#99", "GOAL=Fix #9 not #99"]) {
      const r = run({}, ...build.map((a) => (a.startsWith("GOAL=") ? goal : a)), "--allow-ref", "9");
      expect(r.code).toBe(1);
      expect(r.err).toContain("references other than #12: #99");
      expect(r.out).toBe("");
    }
    expect(run({}, ...build.map((a) => (a.startsWith("GOAL=") ? "GOAL=Fix #99, not #9" : a)), "--allow-ref", "99").err).toContain(": #9 ");
  });

  test("a failed gh call for the pull request's head or branch", () => {
    for (const field of ["pr-headRefOid", "pr-headRefName"]) {
      const r = run({ [field]: "FAIL" }, ...build, "--pr", "34");
      expect(r.code).not.toBe(0);
      expect(r.out).toBe("");
    }
  });

  test("a closed issue", () => {
    const r = run({ "issue-state": "CLOSED\n" }, ...build);
    expect(r.code).toBe(1);
    expect(r.err).toContain("issue #12 is CLOSED");
    expect(r.out).toBe("");
  });

  test("a pull request title that does not end with the issue number", () => {
    for (const title of ["Widget\n", "Widget (#13)\n", "Widget (#12) and more\n"]) {
      const r = run({ "pr-title": title }, ...merge);
      expect(r.code).toBe(1);
      expect(r.err).toContain("title does not end with (#12)");
      expect(r.out).toBe("");
    }
    expect(run({ "pr-title": "Widgets (#11, #12)\n" }, ...merge).code).toBe(0);
  });
});

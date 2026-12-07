import { describe, expect, test } from "bun:test";
import { regressions } from "./agent-readiness-gate";

describe("agent readiness gate", () => {
  test("reports a scored baseline pass that stops passing", () => {
    const baseline = { checks: [{ id: "title", status: "pass", scored: true }] };
    const latest = { checks: [{ id: "title", status: "fail", scored: true }] };
    expect(regressions(baseline, latest)).toEqual(["title"]);
  });

  test("ignores informational checks and baseline failures", () => {
    const baseline = {
      checks: [
        { id: "info", status: "pass", scored: false },
        { id: "existing-failure", status: "fail", scored: true },
      ],
    };
    expect(regressions(baseline, { checks: [] })).toEqual([]);
  });

  test("treats a missing latest check as a regression", () => {
    const baseline = { checks: [{ id: "robots-txt", status: "pass", scored: true }] };
    expect(regressions(baseline, { checks: [] })).toEqual(["robots-txt"]);
  });
});

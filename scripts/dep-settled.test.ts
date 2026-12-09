import { describe, expect, test } from "bun:test";
import { compareVersions, ecosystemFromBranch, judge, parseBumps } from "./dep-settled";

describe("parseBumps", () => {
  test("reads a single bump from the title", () => {
    expect(parseBumps("Bump actions/checkout from 4.4.0 to 7.0.1", "")).toEqual([
      { name: "actions/checkout", from: "4.4.0", to: "7.0.1" },
    ]);
    expect(parseBumps("Bump golang from 1.26.11-alpine to 1.27.0-alpine in /api", "")).toEqual([
      { name: "golang", from: "1.26.11-alpine", to: "1.27.0-alpine" },
    ]);
  });

  test("reads every bump of a grouped update from the body", () => {
    const body = "Bumps the go-minor group.\nUpdates `golang.org/x/crypto` from 0.58.0 to 0.59.0\n- [Commits](x)\nUpdates `github.com/pressly/goose/v3` from 3.30.1 to 3.30.2\n";
    expect(parseBumps("Bump the go-minor group across 1 directory with 2 updates", body)).toEqual([
      { name: "golang.org/x/crypto", from: "0.58.0", to: "0.59.0" },
      { name: "github.com/pressly/goose/v3", from: "3.30.1", to: "3.30.2" },
    ]);
  });
});

test("ecosystemFromBranch", () => {
  expect(ecosystemFromBranch("dependabot/bun/web/typescript-7.0.2")).toBe("bun");
  expect(ecosystemFromBranch("dependabot/go_modules/api/go-minor-fd1ef263c4")).toBe("go_modules");
  expect(ecosystemFromBranch("feature/x")).toBeNull();
});

test("compareVersions orders by number, not text", () => {
  expect(compareVersions("v1.10.0", "v1.9.0")).toBeGreaterThan(0);
  expect(compareVersions("7.0.1", "v7.0.1")).toBe(0);
});

describe("judge", () => {
  const bump = { name: "pkg", from: "1.0.0", to: "1.2.0" };

  test("holds a version with fewer than two newer releases", () => {
    const v = judge(bump, ["1.0.0", "1.1.0", "1.2.0", "1.3.0", "2.0.0-rc.1"], "bun", []);
    expect(v.ok).toBe(false);
    expect(v.newer).toEqual(["1.3.0"]);
    expect(v.settled).toBe("1.1.0");
  });

  test("passes a version two releases behind the newest", () => {
    const v = judge(bump, ["1.0.0", "1.2.0", "1.2.1", "1.3.0"], "bun", []);
    expect(v.ok).toBe(true);
  });

  test("passes an unsettled version that fixes an open advisory", () => {
    const v = judge(bump, ["1.0.0", "1.2.0"], "bun", [{ name: "pkg", patched: "1.1.5" }]);
    expect(v.ok).toBe(true);
    expect(v.reason).toBe("fixes an open security advisory");
  });

  test("an advisory patched only in a later version does not pass the bump", () => {
    expect(judge(bump, ["1.0.0", "1.2.0"], "bun", [{ name: "pkg", patched: "1.3.0" }]).ok).toBe(false);
  });

  test("a prerelease of the patched version does not pass as the fix", () => {
    const rc = { name: "pkg", from: "1.0.0", to: "1.2.0-rc.1" };
    expect(judge(rc, ["1.0.0", "1.2.0-rc.1"], "bun", [{ name: "pkg", patched: "1.2.0" }]).ok).toBe(false);
  });

  test("an advisory with no patched version does not pass the bump", () => {
    expect(judge(bump, ["1.0.0", "1.2.0"], "bun", [{ name: "pkg", patched: null }]).ok).toBe(false);
  });

  test("docker compares tags of the same variant only", () => {
    const tags = ["24-alpine", "25-alpine", "25", "26", "26-slim", "26-alpine3.22"];
    const v = judge({ name: "node", from: "24-alpine", to: "25-alpine" }, tags, "docker", []);
    expect(v.newer).toEqual([]);
    expect(v.ok).toBe(false);
  });

  test("docker counts patch releases of a floating tag's line, once each", () => {
    const tags = ["25-alpine", "25.0-alpine", "25.0.0-alpine", "25.1.0-alpine", "25.2-alpine", "25.2.1-alpine"];
    const v = judge({ name: "node", from: "24-alpine", to: "25-alpine" }, tags, "docker", []);
    expect(v.newer).toEqual(["25.1.0-alpine", "25.2-alpine", "25.2.1-alpine"]);
    expect(v.ok).toBe(true);
  });

  test("docker keeps calendar snapshot tags apart from version tags", () => {
    const v = judge({ name: "alpine", from: "3.21", to: "3.24" }, ["3.23", "3.24", "20260127", "20261128"], "docker", []);
    expect(v.newer).toEqual([]);
    expect(v.ok).toBe(false);
    expect(v.settled).toBe(null);
  });

  test("docker does not mix Alpine versions", () => {
    const tags = ["1.27.0-alpine3.22", "1.27.1-alpine3.25", "1.27.2-alpine3.25"];
    const v = judge({ name: "golang", from: "1.26.0-alpine3.22", to: "1.27.0-alpine3.22" }, tags, "docker", []);
    expect(v.newer).toEqual([]);
    expect(v.ok).toBe(false);
  });
});

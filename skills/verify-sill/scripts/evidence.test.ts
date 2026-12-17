import { describe, expect, test } from "bun:test";
import { chmodSync, mkdirSync, mkdtempSync, readFileSync, rmSync, statSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { evidenceFile, privateDir, redactArgs, redactValue, writePrivate } from "./evidence.ts";

describe("redactArgs", () => {
  test("hides secret fields in --body and keeps the rest", () => {
    const args = ["api", "POST", "/api/v1/admin/tokens", "--body", JSON.stringify({ name: "ci", password: "hunter2", token: "t0k" })];
    const out = redactArgs(args);
    expect(out.slice(0, 4)).toEqual(args.slice(0, 4));
    expect(JSON.parse(out[4])).toEqual({ name: "ci", password: "[redacted]", token: "[redacted]" });
    expect(out.join(" ")).not.toContain("hunter2");
  });

  test("hides a --body that is not JSON", () => {
    expect(redactArgs(["api", "POST", "/x", "--body", "password=hunter2"])).toEqual(["api", "POST", "/x", "--body", "[redacted]"]);
  });

  test("hides fill --value for a password-like field only", () => {
    expect(redactArgs(["fill", "--role", "textbox", "--name", "New password", "--value", "hunter2"])[6]).toBe("[redacted]");
    expect(redactArgs(["fill", "--role", "textbox", "--name", "Title", "--value", "Hello"])[6]).toBe("Hello");
  });

  test("hides any flag named like a secret and tokens in URLs", () => {
    expect(redactArgs(["x", "--api-key", "abc"])[2]).toBe("[redacted]");
    expect(redactArgs(["open", "/reset-password?token=abc123&next=/"])[1]).toBe("/reset-password?token=[redacted]&next=/");
  });

  test("handles --name=value the same as --name value, and redacts only that argument", () => {
    const body = ["api", "POST", "/x", `--body=${JSON.stringify({ name: "ci", password: "hunter2" })}`, "keep-me"];
    const out = redactArgs(body);
    expect(out[3].startsWith("--body=")).toBe(true);
    expect(JSON.parse(out[3].slice("--body=".length))).toEqual({ name: "ci", password: "[redacted]" });
    expect(out[4]).toBe("keep-me");
    expect(redactArgs(["api", "POST", "/x", "--body=password=hunter2"])[3]).toBe("--body=[redacted]");
    expect(redactArgs(["x", "--api-key=abc", "keep-me"])).toEqual(["x", "--api-key=[redacted]", "keep-me"]);
    expect(redactArgs(["fill", "--name=New password", "--value=hunter2"])[2]).toBe("--value=[redacted]");
    expect(redactArgs(["fill", "--name=Title", "--value", "Hello"])[3]).toBe("Hello");
    expect(redactArgs(["fill", "--name", "Password", "--value=hunter2"])[3]).toBe("--value=[redacted]");
  });

  test("a sensitive flag with no value hides nothing else", () => {
    expect(redactArgs(["x", "keep-me", "--token"])).toEqual(["x", "keep-me", "--token"]);
    expect(redactArgs(["x", "--token", "--title", "keep-me"])).toEqual(["x", "--token", "--title", "keep-me"]);
  });

  test("an invalid command is redacted before it is logged", () => {
    const out = redactArgs(["no-such-command", "--password=hunter2", "--secret", "s3cret", "--body={not json"]);
    expect(out).toEqual(["no-such-command", "--password=[redacted]", "--secret", "[redacted]", "--body=[redacted]"]);
    expect(out.join(" ")).not.toMatch(/hunter2|s3cret|not json/);
  });
});

describe("redactValue", () => {
  test("hides token-like fields and URL tokens at any depth", () => {
    const out = redactValue({
      status: 201,
      body: { data: { id: "1", token: "sill_abc", secret: "s", items: [{ api_key: "k", name: "n" }] } },
      url: "http://127.0.0.1:1/reset?token=abc",
    });
    expect(out).toEqual({
      status: 201,
      body: { data: { id: "1", token: "[redacted]", secret: "[redacted]", items: [{ api_key: "[redacted]", name: "n" }] } },
      url: "http://127.0.0.1:1/reset?token=[redacted]",
    });
  });

  test("leaves portable text keys alone", () => {
    expect(redactValue({ _key: "s1", text: "hi" })).toEqual({ _key: "s1", text: "hi" });
  });

  test("a single recovery code sent to sign in is redacted", () => {
    expect(redactValue({ recovery_code: "abcd-efgh" })).toEqual({ recovery_code: "[redacted]" });
  });

  test("a field that only ends in recovery_code is kept", () => {
    expect(redactValue({ disaster_recovery_code: "tier-2" })).toEqual({ disaster_recovery_code: "tier-2" });
  });

  test("an evidence file from the recovery-codes call holds no code", () => {
    const codes = ["abcdefghijkl", "mnopqrstuvwx"];
    const result = { status: 200, body: { data: { recovery_codes: codes } } };
    const dir = mkdtempSync(join(tmpdir(), "vs-evidence-"));
    try {
      const file = join(dir, "recovery-codes.json");
      writeFileSync(file, JSON.stringify(redactValue(result), null, 2));
      const evidence = readFileSync(file, "utf8");
      expect(JSON.parse(evidence)).toEqual({ status: 200, body: { data: { recovery_codes: "[redacted]" } } });
      expect(evidence).not.toContain(codes[0]);
      expect(evidence).not.toContain(codes[1]);
    } finally {
      rmSync(dir, { recursive: true, force: true });
    }
  });
});

describe("evidenceFile", () => {
  const evidence = "/tmp/sill-verify/k/evidence";
  test("resolves a relative path under the evidence folder", () => {
    expect(evidenceFile(evidence, "media/list.png")).toBe(join(evidence, "media", "list.png"));
  });
  test("refuses absolute paths and ..", () => {
    expect(() => evidenceFile(evidence, "/etc/passwd")).toThrow();
    expect(() => evidenceFile(evidence, "../stack/run.json")).toThrow();
    expect(() => evidenceFile(evidence, "media/../../x")).toThrow();
    expect(() => evidenceFile(evidence, "")).toThrow();
  });
});

describe("private evidence", () => {
  test("writePrivate writes the data and makes an existing readable file owner-only", () => {
    const dir = mkdtempSync(join(tmpdir(), "vs-private-"));
    try {
      const file = join(dir, "enrollment.aria.yml");
      writeFileSync(file, "old");
      chmodSync(file, 0o644);
      writePrivate(file, "setup key");
      expect(readFileSync(file, "utf8")).toBe("setup key");
      expect(statSync(file).mode & 0o777).toBe(0o600);
    } finally {
      rmSync(dir, { recursive: true, force: true });
    }
  });

  test("privateDir makes an existing readable folder owner-only", () => {
    const dir = mkdtempSync(join(tmpdir(), "vs-private-"));
    try {
      const evidence = join(dir, "evidence");
      mkdirSync(evidence, { mode: 0o755 });
      chmodSync(evidence, 0o755);
      privateDir(evidence);
      expect(statSync(evidence).mode & 0o777).toBe(0o700);
    } finally {
      rmSync(dir, { recursive: true, force: true });
    }
  });
});

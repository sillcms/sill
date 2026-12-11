import { describe, expect, test } from "bun:test";
import { join } from "node:path";
import { evidenceFile, redactArgs, redactValue } from "./evidence.ts";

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

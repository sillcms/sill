import { expect, test } from "bun:test";
import type { Redirect } from "../lib/cms";
import { commentLine, redirectLine } from "./_redirects";

const redirect = (source_path: string, target: string, status: Redirect["status"] = 301): Redirect => ({
  id: "id",
  source_path,
  target,
  status,
  created_at: "",
  updated_at: "",
});

test("redirectLine writes safe redirects", () => {
  expect(redirectLine(redirect("/old/", "/new/"))).toBe("/old/ /new/ 301");
  expect(redirectLine(redirect("/old/", "https://example.test/x", 302))).toBe("/old/ https://example.test/x 302");
  expect(redirectLine(redirect("/wiki/Special:Random", "/"))).toBe("/wiki/Special:Random / 301");
});

test("redirectLine drops sources the host would read as wildcards, placeholders or force flags", () => {
  for (const source of ["/*", "/old/*/x", "/blog/:slug", "/old!"]) {
    expect(redirectLine(redirect(source, "/"))).toBeNull();
  }
});

test("redirectLine drops sources and targets that are not site paths", () => {
  for (const [source, target] of [
    ["//evil.example/x", "/"],
    ["/\\evil.example", "/"],
    ["old", "/"],
    ["/old/", "//evil.example/"],
    ["/old/", "/\\evil.example"],
    ["/old/", "javascript:alert(1)"],
    ["/old\u0000/", "/"],
    ["/old/", "/new\u0085/"],
  ]) {
    expect(redirectLine(redirect(source, target))).toBeNull();
  }
});

test("commentLine keeps unavailable redirects inside one comment line", () => {
  expect(commentLine(redirect("/gone/", "/", 410))).toBe("# 410 /gone/ -> /");
  expect(commentLine(redirect("/gone/\n/* /evil 200", "/", 451))).toBeNull();
});

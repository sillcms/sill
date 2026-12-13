import { afterEach, expect, test } from "bun:test";
import { copyFileSync, mkdirSync, mkdtempSync, rmSync, symlinkSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { execFileSync, spawnSync } from "node:child_process";
import { fileURLToPath } from "node:url";
import { isSourceFile, newFindings, parseBaseline, scanSource } from "./ts-casts.ts";

const root = fileURLToPath(new URL("..", import.meta.url));
const dirs: string[] = [];

afterEach(() => {
  for (const dir of dirs.splice(0)) rmSync(dir, { recursive: true, force: true });
});

test("flags the object-literal cast from sill#432", () => {
  const findings = scanSource("admin/src/terms.test.ts", "const terms = [{ id: 't1', taxonomy: 'tag' }] as Term[];\n");
  expect(findings.map((finding) => finding.text)).toContain("[{ id: 't1', taxonomy: 'tag' }] as Term[]");
});

test("flags the double casts from sill#429", () => {
  const findings = scanSource(
    "admin/src/editor/review-fixes.test.tsx",
    "const entry = { id: 'e1' } as unknown as Entry;\nconst thread = { id: 't1' } as unknown as ReviewThread;\n",
  );
  const texts = findings.map((finding) => finding.text);
  expect(texts).toContain("{ id: 'e1' } as unknown as Entry");
  expect(texts).toContain("{ id: 't1' } as unknown as ReviewThread");
});

test("allows as const", () => {
  expect(scanSource("admin/src/entries.ts", "export const keys = ['entries'] as const;\n")).toEqual([]);
});

test("flags a postfix non-null assertion", () => {
  const findings = scanSource("web/src/lib/cms.ts", "const id = entry!.id;\n");
  expect(findings.map((finding) => finding.kind)).toEqual(["non-null"]);
  expect(findings.map((finding) => finding.text)).toEqual(["entry!"]);
});

test("allows logical negation", () => {
  expect(scanSource("web/src/lib/cms.ts", "if (!entry) throw new Error('missing');\n")).toEqual([]);
});

test("the baseline hides only the occurrences it lists", () => {
  const source = "const a = value as Type;\nconst b = value as Type;\nconst after = other!.id;\n";
  const findings = scanSource("web/src/x.ts", source);
  const first = findings[0];
  if (!first) throw new Error("scan missed the fixture cast");
  const fresh = newFindings(findings, [{ file: first.file, kind: first.kind, text: first.text }]);
  expect(fresh.map((finding) => [finding.line, finding.kind])).toEqual([
    [2, "as"],
    [3, "non-null"],
  ]);
});

test("the baseline parser reads entries and rejects malformed lines", () => {
  expect(parseBaseline("web/src/x.ts\tas\tvalue as Type\n")).toEqual([
    { file: "web/src/x.ts", kind: "as", text: "value as Type" },
  ]);
  expect(() => parseBaseline("bad line\n")).toThrow("bad baseline line");
});

test("generated route files stay outside the TypeScript scan and Astro components stay inside it", () => {
  expect(isSourceFile("admin/src/x.ts")).toBe(true);
  expect(isSourceFile("admin/src/x.tsx")).toBe(true);
  expect(isSourceFile("admin/src/routeTree.gen.ts")).toBe(false);
  expect(isSourceFile("web/src/pages/index.astro")).toBe(true);
});

test("scans assertions in Astro frontmatter and template at their source positions", () => {
  const findings = scanSource(
    "web/src/pages/index.astro",
    "---\nconst props = Astro.props as Props;\n---\n<h1>{props.title!.toUpperCase()}</h1>\n",
  );
  expect(findings.map((finding) => [finding.kind, finding.line])).toEqual([
    ["as", 2],
    ["non-null", 4],
  ]);
});

function runInRepo(files: Record<string, string>, baseline = "") {
  const dir = mkdtempSync(join(tmpdir(), "ts-casts-test-"));
  dirs.push(dir);
  mkdirSync(join(dir, "scripts"), { recursive: true });
  mkdirSync(join(dir, "web"), { recursive: true });
  for (const file of ["ts-casts.sh", "ts-casts.ts"]) copyFileSync(join(root, "scripts", file), join(dir, "scripts", file));
  writeFileSync(join(dir, "scripts/ts-casts-baseline.txt"), baseline);
  writeFileSync(join(dir, "web/package.json"), '{"type":"module"}\n');
  symlinkSync(join(root, "web/node_modules"), join(dir, "web/node_modules"), "dir");
  for (const [file, text] of Object.entries(files)) {
    mkdirSync(dirname(join(dir, file)), { recursive: true });
    writeFileSync(join(dir, file), text);
  }
  execFileSync("git", ["init", "-q"], { cwd: dir });
  const result = spawnSync("bash", ["scripts/ts-casts.sh"], { cwd: dir, encoding: "utf8" });
  return { status: result.status, output: result.stderr };
}

test("the script fails on the two past mistakes with the right fix in its message", () => {
  const r = runInRepo({
    "admin/src/terms.test.ts": "const terms = [{ id: 't1', taxonomy: 'tag' }] as Term[];\n",
    "admin/src/editor/review-fixes.test.tsx":
      "const entry = { id: 'e1' } as unknown as Entry;\nconst thread = { id: 't1' } as unknown as ReviewThread;\n",
  });
  expect(r.status).toBe(1);
  expect(r.output).toContain("[{ id: 't1', taxonomy: 'tag' }] as Term[]");
  expect(r.output).toContain("{ id: 'e1' } as unknown as Entry");
  expect(r.output).toContain("{ id: 't1' } as unknown as ReviewThread");
  expect(r.output).toContain("complete typed fixture (a factory) or a type guard");
});

test("the script fails on a new assertion in scripts", () => {
  const file = "scripts/new-cast.ts";
  const r = runInRepo({ [file]: "const parsed = input as Type;\n" });
  expect(r.status).toBe(1);
  expect(r.output).toContain(file);
  expect(r.output).toContain("input as Type");
});

test("the script passes when the baseline lists the assertion", () => {
  const file = "admin/src/terms.test.ts";
  const cast = "[{ id: 't1', taxonomy: 'tag' }] as Term[]";
  const r = runInRepo({ [file]: `const terms = ${cast};\n` }, `${file}\tas\t${cast}\n`);
  expect(r.status).toBe(0);
  expect(r.output).toBe("");
});

test("the script passes as const without a baseline entry", () => {
  const r = runInRepo({ "admin/src/entries.ts": "export const keys = ['entries'] as const;\n" });
  expect(r.status).toBe(0);
  expect(r.output).toBe("");
});

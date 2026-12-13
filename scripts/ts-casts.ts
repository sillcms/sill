// Finds TypeScript assertions the type rule bans, apart from assertions already in the baseline.
import { execFileSync } from "node:child_process";
import { existsSync, readFileSync } from "node:fs";
import { createRequire } from "node:module";

const require = createRequire(new URL("../web/package.json", import.meta.url));
const ts: typeof import("typescript") = require("typescript");

type Mapping = [number, number, number, number, number, number?];
type ConvertToTsx = (
  source: string,
  options: { filename: string },
) => { code: string; mappings: Mapping[] };

export interface Finding {
  file: string;
  kind: "as" | "non-null";
  text: string;
  line: number;
  column: number;
}

export interface BaselineEntry {
  file: string;
  kind: "as" | "non-null";
  text: string;
}

function normalize(text: string): string {
  return text.replace(/\s+/g, " ").trim();
}

function scanTypeScriptSource(file: string, source: string): Finding[] {
  const kind = file.endsWith(".tsx") ? ts.ScriptKind.TSX : ts.ScriptKind.TS;
  const sourceFile = ts.createSourceFile(file, source, ts.ScriptTarget.Latest, true, kind);
  const findings: Finding[] = [];

  function visit(node: import("typescript").Node): void {
    let assertion: Finding["kind"] | null = null;
    if (ts.isAsExpression(node) && node.type.getText(sourceFile) !== "const") assertion = "as";
    if (ts.isNonNullExpression(node)) assertion = "non-null";
    if (assertion !== null) {
      const position = sourceFile.getLineAndCharacterOfPosition(node.getStart(sourceFile));
      findings.push({
        file,
        kind: assertion,
        text: normalize(node.getText(sourceFile)),
        line: position.line + 1,
        column: position.character + 1,
      });
    }
    ts.forEachChild(node, visit);
  }

  visit(sourceFile);
  return findings;
}

function offsetAtLineColumn(text: string, line: number, column: number): number {
  let offset = 0;
  for (let current = 1; current < line; current++) {
    const next = text.indexOf("\n", offset);
    if (next < 0) return text.length;
    offset = next + 1;
  }
  return Math.min(text.length, offset + column - 1);
}

function lineColumnAt(text: string, offset: number): { line: number; column: number } {
  const clamped = Math.max(0, Math.min(offset, text.length));
  let line = 1;
  let lineStart = 0;
  for (let index = 0; index < clamped; index++) {
    if (text[index] === "\n") {
      line++;
      lineStart = index + 1;
    }
  }
  return { line, column: clamped - lineStart + 1 };
}

function originalOffset(mappings: Mapping[], offset: number): number | null {
  for (const [virtualStart, virtualLength, originalStart, , kind] of mappings) {
    if (kind === 0 && offset >= virtualStart && offset < virtualStart + virtualLength) {
      return originalStart + offset - virtualStart;
    }
  }
  return null;
}

function scanAstroSource(file: string, source: string): Finding[] {
  const convertToTsx: ConvertToTsx = require("@astrojs/astro2tsx").convertToTsx;
  const tsx = convertToTsx(source, { filename: file });
  return scanTypeScriptSource(`${file}.tsx`, tsx.code).flatMap((finding) => {
    const offset = offsetAtLineColumn(tsx.code, finding.line, finding.column);
    const original = originalOffset(tsx.mappings, offset);
    if (original === null) return [];
    const position = lineColumnAt(source, original);
    return [{ ...finding, file, line: position.line, column: position.column }];
  });
}

export function scanSource(file: string, source: string): Finding[] {
  if (file.endsWith(".astro")) return scanAstroSource(file, source);
  return scanTypeScriptSource(file, source);
}

export function isSourceFile(file: string): boolean {
  return (/\.(?:cts|mts|tsx?)$/.test(file) || file.endsWith(".astro")) && !file.endsWith(".gen.ts");
}

function sourceFiles(): string[] {
  const out = execFileSync(
    "git",
    ["ls-files", "-z", "--cached", "--others", "--exclude-standard", "--", "admin", "scripts", "web"],
    { encoding: "utf8" },
  );
  return out.split("\0").filter((file) => file !== "" && isSourceFile(file) && existsSync(file));
}

export function scanFiles(): Finding[] {
  return sourceFiles().flatMap((file) => scanSource(file, readFileSync(file, "utf8")));
}

function key(entry: BaselineEntry): string {
  return `${entry.file}\t${entry.kind}\t${entry.text}`;
}

export function parseBaseline(text: string): BaselineEntry[] {
  return text
    .split("\n")
    .filter((line) => line !== "" && !line.startsWith("#"))
    .map((line) => {
      const [file = "", kind = "", ...rest] = line.split("\t");
      if (file === "" || (kind !== "as" && kind !== "non-null") || rest.length !== 1) {
        throw new Error(`ts-casts: bad baseline line: ${line}`);
      }
      return { file, kind, text: rest[0] ?? "" };
    });
}

export function newFindings(findings: Finding[], baseline: BaselineEntry[]): Finding[] {
  const allowed = new Map<string, number>();
  for (const entry of baseline) allowed.set(key(entry), (allowed.get(key(entry)) ?? 0) + 1);
  const fresh: Finding[] = [];
  for (const finding of findings) {
    const k = key(finding);
    const count = allowed.get(k) ?? 0;
    if (count === 0) {
      fresh.push(finding);
    } else if (count === 1) {
      allowed.delete(k);
    } else {
      allowed.set(k, count - 1);
    }
  }
  return fresh;
}

function main(): number {
  const baseline = parseBaseline(readFileSync(new URL("./ts-casts-baseline.txt", import.meta.url), "utf8"));
  const fresh = newFindings(scanFiles(), baseline);
  if (fresh.length === 0) return 0;
  console.error("ts-casts: fix the type instead of silencing it; use a complete typed fixture (a factory) or a type guard:");
  for (const finding of fresh) {
    console.error(`${finding.file}:${finding.line}:${finding.column}: ${finding.kind}: ${finding.text}`);
  }
  return 1;
}

if (import.meta.main) process.exit(main());

// Keeps evidence under run.evidence and free of secrets. drive.ts (run by Node) and the tests import it.
import { chmodSync, mkdirSync, writeFileSync } from "node:fs";
import { isAbsolute, resolve, sep } from "node:path";

const redacted = "[redacted]";
const sensitiveName = /password|passwd|secret|token|api[_-]?key|private[_-]?key|^key$|cookie|authorization|session|^recovery[_-]?codes?$/i;
// A query or fragment parameter with a sensitive name, such as the token in a password reset link.
const sensitiveParam = /([?&#;][^=&#;\s"']*(?:password|passwd|secret|token|key|code|sig)[^=&#;\s"']*=)[^&#;\s"']+/gi;

export function redactString(s: string): string {
  return s.replace(sensitiveParam, `$1${redacted}`);
}

// Redacts sensitive object fields and token-like URL parameters at any depth.
export function redactValue(v: unknown): unknown {
  if (typeof v === "string") return redactString(v);
  if (Array.isArray(v)) return v.map(redactValue);
  if (v && typeof v === "object") {
    return Object.fromEntries(
      Object.entries(v).map(([k, x]) => [k, sensitiveName.test(k) && x !== null && x !== "" ? redacted : redactValue(x)]),
    );
  }
  return v;
}

// Redacts the values of sensitive flags in a drive command line, given as `--flag value` or
// `--flag=value`: a JSON --body keeps its shape with sensitive fields hidden, fill --value hides when the
// field's name looks sensitive, and any flag named like a secret hides outright.
export function redactArgs(args: string[]): string[] {
  let field = "";
  args.forEach((a, i) => {
    if (a === "--name") field = args[i + 1] ?? "";
    else if (a.startsWith("--name=")) field = a.slice("--name=".length);
  });
  const sensitiveField = sensitiveName.test(field);
  // The redacted form of a flag's value, or undefined when the value may be logged as is.
  const hide = (name: string, value: string): string | undefined => {
    if (name === "body") {
      try {
        return JSON.stringify(redactValue(JSON.parse(value)));
      } catch {
        return redacted;
      }
    }
    if ((name === "value" && sensitiveField) || sensitiveName.test(name)) return redacted;
    return undefined;
  };
  const out = args.map(redactString);
  for (let i = 0; i < args.length; i++) {
    const flag = args[i];
    if (!flag.startsWith("--")) continue;
    const eq = flag.indexOf("=");
    if (eq >= 0) {
      const name = flag.slice(2, eq);
      const h = hide(name, flag.slice(eq + 1));
      if (h !== undefined) out[i] = `--${name}=${h}`;
      continue;
    }
    const value = args[i + 1];
    if (value === undefined || value.startsWith("--")) continue;
    const h = hide(flag.slice(2), value);
    if (h !== undefined) out[i + 1] = h;
  }
  return out;
}

// Resolves an evidence file name under the evidence folder; absolute paths and `..` are refused.
export function evidenceFile(evidence: string, p: string): string {
  if (!p || isAbsolute(p) || p.split(/[\\/]/).includes("..")) throw new Error(`evidence path must be relative, inside the evidence folder: ${p}`);
  const root = resolve(evidence);
  const full = resolve(root, p);
  if (!full.startsWith(root + sep)) throw new Error(`evidence path escapes the evidence folder: ${p}`);
  return full;
}

// A mode passed to mkdirSync or writeFileSync applies only to a new path, so set it again for one that exists.
export function privateDir(dir: string): void {
  mkdirSync(dir, { recursive: true, mode: 0o700 });
  chmodSync(dir, 0o700);
}

export function writePrivate(file: string, data: string): void {
  writeFileSync(file, data, { mode: 0o600 });
  chmodSync(file, 0o600);
}

// Keeps evidence under run.evidence and free of secrets. drive.ts (run by Node) and the tests import it.
import { isAbsolute, resolve, sep } from "node:path";

const redacted = "[redacted]";
const sensitiveName = /password|passwd|secret|token|api[_-]?key|private[_-]?key|^key$|cookie|authorization|session/i;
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

// Redacts the values of sensitive flags in a drive command line: a JSON --body keeps its shape with
// sensitive fields hidden, fill --value hides when the field's name looks sensitive, and any flag named
// like a secret hides outright.
export function redactArgs(args: string[]): string[] {
  const out = args.map(redactString);
  const nameAt = args.indexOf("--name");
  const sensitiveField = nameAt >= 0 && sensitiveName.test(args[nameAt + 1] ?? "");
  for (let i = 0; i < args.length - 1; i++) {
    const flag = args[i];
    if (!flag.startsWith("--") || args[i + 1].startsWith("--")) continue;
    const name = flag.slice(2);
    if (name === "body") {
      try {
        out[i + 1] = JSON.stringify(redactValue(JSON.parse(args[i + 1])));
      } catch {
        out[i + 1] = redacted;
      }
    } else if ((name === "value" && sensitiveField) || sensitiveName.test(name)) {
      out[i + 1] = redacted;
    }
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

import type { PTObject } from './convert';

export type DiffLine = { op: 'same' | 'add' | 'del'; text: string };

// One line of plain text per block, enough to see what changed between two
// bodies. Blocks the editor does not know show as their JSON.
export function bodyLines(body: readonly PTObject[]): string[] {
  return body.map((b) => {
    if (b._type === 'image') return `[image: ${String(b.alt ?? '')} ${String(b.src ?? '')}]`;
    if (b._type !== 'block') return JSON.stringify(b);
    const text = Array.isArray(b.children) ? b.children.map((c) => String((c as { text?: unknown }).text ?? '')).join('') : '';
    const prefix = b.listItem === 'number' ? '1. ' : b.listItem ? '• ' : b.style && b.style !== 'normal' ? `[${b.style}] ` : '';
    return prefix + text;
  });
}

// Line diff by longest common subsequence; bodies are short enough for the
// quadratic table.
export function diffLines(before: readonly string[], after: readonly string[]): DiffLine[] {
  const m = before.length;
  const n = after.length;
  const lcs: number[][] = Array.from({ length: m + 1 }, () => new Array<number>(n + 1).fill(0));
  for (let i = m - 1; i >= 0; i--) {
    for (let j = n - 1; j >= 0; j--) {
      lcs[i][j] = before[i] === after[j] ? lcs[i + 1][j + 1] + 1 : Math.max(lcs[i + 1][j], lcs[i][j + 1]);
    }
  }
  const out: DiffLine[] = [];
  let i = 0;
  let j = 0;
  while (i < m && j < n) {
    if (before[i] === after[j]) {
      out.push({ op: 'same', text: before[i] });
      i++;
      j++;
    } else if (lcs[i + 1][j] >= lcs[i][j + 1]) out.push({ op: 'del', text: before[i++] });
    else out.push({ op: 'add', text: after[j++] });
  }
  while (i < m) out.push({ op: 'del', text: before[i++] });
  while (j < n) out.push({ op: 'add', text: after[j++] });
  return out;
}

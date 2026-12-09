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

  function line(lines: readonly string[], index: number): string {
    const value = lines[index];
    if (value === undefined) throw new Error('diff line index out of range');
    return value;
  }

  function cell(row: number, column: number): number {
    const value = lcs[row]?.[column];
    if (value === undefined) throw new Error('diff table index out of range');
    return value;
  }

  for (let i = m - 1; i >= 0; i--) {
    const row = lcs[i];
    if (row === undefined) throw new Error('diff table index out of range');
    for (let j = n - 1; j >= 0; j--) {
      row[j] = line(before, i) === line(after, j) ? cell(i + 1, j + 1) + 1 : Math.max(cell(i + 1, j), cell(i, j + 1));
    }
  }
  const out: DiffLine[] = [];
  let i = 0;
  let j = 0;
  while (i < m && j < n) {
    if (line(before, i) === line(after, j)) {
      out.push({ op: 'same', text: line(before, i) });
      i++;
      j++;
    } else if (cell(i + 1, j) >= cell(i, j + 1)) out.push({ op: 'del', text: line(before, i++) });
    else out.push({ op: 'add', text: line(after, j++) });
  }
  while (i < m) out.push({ op: 'del', text: line(before, i++) });
  while (j < n) out.push({ op: 'add', text: line(after, j++) });
  return out;
}

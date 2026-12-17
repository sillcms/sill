import type { PTObject } from './convert';

export type DiffLine = { op: 'same' | 'add' | 'del'; text: string };
export type DiffPart = { op: 'same' | 'add' | 'del'; text: string };
export type BodyDiffLine =
  | { op: 'same' | 'add' | 'del'; text: string }
  | { op: 'change'; before: string; after: string; parts: DiffPart[] };

const MAX_WORD_DIFF_TABLE_CELLS = 500_000;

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

function tokens(text: string): string[] {
  return text.match(/[\p{L}\p{M}\p{N}_]+|\s+|[^\p{L}\p{M}\p{N}_\s]/gu) ?? [];
}

function mergeParts(parts: readonly DiffPart[]): DiffPart[] {
  const out: DiffPart[] = [];
  for (const part of parts) {
    const last = out[out.length - 1];
    if (last && last.op === part.op) last.text += part.text;
    else out.push({ ...part });
  }
  return out;
}

// Word-level inline diff. Whitespace is part of the token stream, so the parts
// joined in order reproduce the after text when deletions are skipped. Inputs
// whose LCS table would exceed MAX_WORD_DIFF_TABLE_CELLS compare as one deletion
// followed by one addition, keeping the quadratic pass small enough not to
// freeze the tab.
export function diffWords(before: string, after: string): DiffPart[] {
  if (before === after) return before === '' ? [] : [{ op: 'same', text: before }];
  const beforeTokens = tokens(before);
  const afterTokens = tokens(after);
  if (beforeTokens.length === 0) return [{ op: 'add', text: after }];
  if (afterTokens.length === 0) return [{ op: 'del', text: before }];
  if ((beforeTokens.length + 1) * (afterTokens.length + 1) > MAX_WORD_DIFF_TABLE_CELLS) {
    return [
      { op: 'del', text: before },
      { op: 'add', text: after },
    ];
  }
  return mergeParts(diffLines(beforeTokens, afterTokens));
}

function stableJSON(value: unknown): string {
  if (Array.isArray(value)) return `[${value.map(stableJSON).join(',')}]`;
  if (typeof value === 'object' && value !== null) {
    const entries = Object.entries(value).sort(([a], [b]) => a.localeCompare(b));
    return `{${entries.map(([key, item]) => `${JSON.stringify(key)}:${stableJSON(item)}`).join(',')}}`;
  }
  return JSON.stringify(value);
}

function lcsLength(before: readonly string[], after: readonly string[]): number {
  const widths = Array.from({ length: before.length + 1 }, () => new Array<number>(after.length + 1).fill(0));
  for (let i = before.length - 1; i >= 0; i--) {
    for (let j = after.length - 1; j >= 0; j--) {
      const row = widths[i];
      if (row === undefined) throw new Error('similarity table index out of range');
      row[j] =
        before[i] === after[j]
          ? numberAt(widths, i + 1, j + 1) + 1
          : Math.max(numberAt(widths, i + 1, j), numberAt(widths, i, j + 1));
    }
  }
  return numberAt(widths, 0, 0);
}

function numberAt(table: readonly (readonly number[])[], row: number, column: number): number {
  const value = table[row]?.[column];
  if (value === undefined) throw new Error('diff table index out of range');
  return value;
}

function words(text: string): string[] {
  return text.match(/\S+/g) ?? [];
}

function wordOverlapSimilarity(before: readonly string[], after: readonly string[]): number {
  const counts = new Map<string, number>();
  for (const word of before) counts.set(word, (counts.get(word) ?? 0) + 1);
  let common = 0;
  for (const word of after) {
    const count = counts.get(word) ?? 0;
    if (count === 0) continue;
    common++;
    counts.set(word, count - 1);
  }
  return (2 * common) / (before.length + after.length);
}

function wordSimilarity(before: string, after: string): number {
  if (before === after) return 1;
  const beforeWords = words(before);
  const afterWords = words(after);
  if (beforeWords.length === 0 || afterWords.length === 0) return 0;
  if (beforeWords.length * afterWords.length > MAX_WORD_DIFF_TABLE_CELLS) {
    return wordOverlapSimilarity(beforeWords, afterWords);
  }
  return (2 * lcsLength(beforeWords, afterWords)) / (beforeWords.length + afterWords.length);
}

// Body diff keyed by each block's whole value, so a formatting or attribute
// change marks the block even when its plain text stayed the same. The alignment
// can pair a replaced block with its replacement even when other blocks were
// inserted or removed around it.
export function diffBodies(before: readonly PTObject[], after: readonly PTObject[]): BodyDiffLine[] {
  const beforeLines = bodyLines(before);
  const afterLines = bodyLines(after);
  const beforeKeys = before.map(stableJSON);
  const afterKeys = after.map(stableJSON);
  const m = before.length;
  const n = after.length;
  const costs = Array.from({ length: m + 1 }, () => new Array<number>(n + 1).fill(0));

  function text(lines: readonly string[], index: number): string {
    const value = lines[index];
    if (value === undefined) throw new Error('diff block index out of range');
    return value;
  }

  function key(keys: readonly string[], index: number): string {
    const value = keys[index];
    if (value === undefined) throw new Error('diff block key index out of range');
    return value;
  }

  function substitution(i: number, j: number): number {
    if (key(beforeKeys, i) === key(afterKeys, j)) return 0;
    return 1 - wordSimilarity(text(beforeLines, i), text(afterLines, j));
  }

  for (let i = m - 1; i >= 0; i--) {
    const row = costs[i];
    if (row === undefined) throw new Error('diff cost index out of range');
    row[n] = numberAt(costs, i + 1, n) + 1;
  }
  for (let j = n - 1; j >= 0; j--) {
    const row = costs[m];
    if (row === undefined) throw new Error('diff cost index out of range');
    row[j] = numberAt(costs, m, j + 1) + 1;
  }
  for (let i = m - 1; i >= 0; i--) {
    for (let j = n - 1; j >= 0; j--) {
      const row = costs[i];
      if (row === undefined) throw new Error('diff cost index out of range');
      row[j] = Math.min(
        substitution(i, j) + numberAt(costs, i + 1, j + 1),
        1 + numberAt(costs, i + 1, j),
        1 + numberAt(costs, i, j + 1),
      );
    }
  }

  const out: BodyDiffLine[] = [];
  let i = 0;
  let j = 0;
  while (i < m && j < n) {
    const beforeText = text(beforeLines, i);
    const afterText = text(afterLines, j);
    const changeCost = substitution(i, j) + numberAt(costs, i + 1, j + 1);
    const removeCost = 1 + numberAt(costs, i + 1, j);
    const addCost = 1 + numberAt(costs, i, j + 1);
    if (changeCost <= removeCost && changeCost <= addCost) {
      if (key(beforeKeys, i) === key(afterKeys, j)) out.push({ op: 'same', text: afterText });
      else out.push({ op: 'change', before: beforeText, after: afterText, parts: diffWords(beforeText, afterText) });
      i++;
      j++;
    } else if (removeCost <= addCost) {
      out.push({ op: 'del', text: beforeText });
      i++;
    } else {
      out.push({ op: 'add', text: afterText });
      j++;
    }
  }
  while (i < m) out.push({ op: 'del', text: text(beforeLines, i++) });
  while (j < n) out.push({ op: 'add', text: text(afterLines, j++) });
  return out;
}

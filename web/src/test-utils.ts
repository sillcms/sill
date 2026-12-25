export function mustAt<T>(items: readonly T[] | undefined, index: number): T {
  const value = items?.[index];
  if (value === undefined) throw new Error(`test array has no item ${index}`);
  return value;
}

/**
 * Fails when run(awkward) takes far longer than run(ordinary), two inputs of
 * the same size. The slowest work this accepts is dozens of times the ordinary
 * one, so a busy machine does not fail it, and one of three tries is enough.
 */
export function expectSimilarWork<T>(run: (input: T) => unknown, awkward: T, ordinary: T): void {
  const time = (input: T) => {
    const start = performance.now();
    run(input);
    return performance.now() - start;
  };
  const results: string[] = [];
  for (let attempt = 0; attempt < 3; attempt += 1) {
    const allowed = 40 * Math.max(time(ordinary), 1);
    const took = time(awkward);
    if (took <= allowed) return;
    results.push(`${Math.round(took)} ms, at most ${Math.round(allowed)} ms expected`);
  }
  throw new Error(`the work is out of line with the size of the input: ${results.join("; ")}`);
}

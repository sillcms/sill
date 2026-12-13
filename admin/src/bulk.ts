// Runs `run` over items with at most `limit` in flight and returns the items
// whose run failed, in their original order. Every entry write opens a
// transaction and notifies the deploy hook, so a bulk action must not fire
// them all at once.
export async function runLimited<T>(items: readonly T[], limit: number, run: (item: T) => Promise<unknown>): Promise<T[]> {
  const failed = new Set<number>();
  const pending = items.entries();
  async function worker() {
    for (;;) {
      const next = pending.next();
      if (next.done) return;
      const [index, item] = next.value;
      try {
        await run(item);
      } catch {
        failed.add(index);
      }
    }
  }
  await Promise.all(Array.from({ length: Math.min(limit, items.length) }, worker));
  return items.filter((_, i) => failed.has(i));
}

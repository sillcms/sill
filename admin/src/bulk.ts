// Runs `run` over items with at most `limit` in flight and returns the items
// whose run failed, in their original order. Every entry write opens a
// transaction and notifies the deploy hook, so a bulk action must not fire
// them all at once.
export async function runLimited<T>(items: readonly T[], limit: number, run: (item: T) => Promise<unknown>): Promise<T[]> {
  const failed = new Set<number>();
  let next = 0;
  async function worker() {
    while (next < items.length) {
      const index = next++;
      try {
        await run(items[index]);
      } catch {
        failed.add(index);
      }
    }
  }
  await Promise.all(Array.from({ length: Math.min(limit, items.length) }, worker));
  return items.filter((_, i) => failed.has(i));
}

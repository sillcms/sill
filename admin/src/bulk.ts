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

export type BulkRefusal = { title: string; reason: string };

// The most refused entries one message names.
const NAMED_REFUSALS = 4;

// The API's short reasons that need plainer words. Any other error is already
// a sentence meant for the person.
const REASONS: Record<string, string> = {
  'not found': 'it no longer exists',
  'approval required': 'it needs an approval first',
  'internal error': 'something went wrong on the server',
};

// One line per refused entry, after a line that counts them. verb completes
// "Could not … 2 entries" and denied says what the person may not do.
export function bulkRefusalText(verb: string, denied: string, refused: readonly BulkRefusal[]): string {
  const more = refused.length - NAMED_REFUSALS;
  return [
    `Could not ${verb} ${refused.length === 1 ? '1 entry' : `${refused.length} entries`}:`,
    ...refused
      .slice(0, NAMED_REFUSALS)
      .map(({ title, reason }) => `“${title || 'Untitled'}”: ${reason === 'forbidden' ? denied : (REASONS[reason] ?? reason)}`),
    ...(more > 0 ? [`and ${more} more`] : []),
  ].join('\n');
}

import { type QueryClient, queryOptions } from '@tanstack/react-query';
import type { operations } from '../../web/src/lib/api/admin-schema';
import { api, ApiError } from './api';

export type ReadinessResult = operations['getAgentReadiness']['responses'][200]['content']['application/json']['data'];
export type ReadinessCheck = ReadinessResult['checks'][number];

export const readinessKey = ['agents', 'readiness'] as const;

// The last run, or null before the first one: the API answers 404 then.
export const readinessQuery = queryOptions({
  queryKey: readinessKey,
  queryFn: async ({ signal }): Promise<ReadinessResult | null> => {
    try {
      return (await api<{ data: ReadinessResult }>('/agent-readiness', { signal })).data;
    } catch (err) {
      if (err instanceof ApiError && err.status === 404) return null;
      throw err;
    }
  },
  retry: false,
});

export async function runReadiness(): Promise<ReadinessResult> {
  return (await api<{ data: ReadinessResult }>('/agent-readiness/run', { method: 'POST' })).data;
}

// Stores a run's result as the last result. A load of the last result that is
// still in flight would otherwise land after it and put the older score back.
export async function applyRunResult(client: QueryClient, result: ReadinessResult): Promise<void> {
  await client.cancelQueries({ queryKey: readinessKey });
  client.setQueryData(readinessKey, result);
}

// What to say when a run is refused. A 429 names the wait from Retry-After.
export function runErrorText(err: unknown): string {
  if (err instanceof ApiError && err.status === 429) {
    const secs = err.retryAfter ?? 60;
    return `Try again in ${secs} ${secs === 1 ? 'second' : 'seconds'}.`;
  }
  if (err instanceof ApiError) return err.message;
  return 'Could not reach the server.';
}

// The card on this screen whose settings fix a check, by check id. Checks
// fixed outside Sill (the front door, a CDN, the theme) have no card.
export const checkCard: Record<string, string> = {
  'robots-txt': 'ai-policy',
  'content-signal': 'ai-policy',
  'ai-bot-rules': 'crawler-rules',
  sitemap: 'sitemaps',
  'markdown-negotiation': 'markdown-copies',
  'markdown-mirror': 'markdown-copies',
  'llms-txt': 'llms-txt',
  'llms-full-txt': 'llms-txt',
  'agents-md': 'agents-md',
  'json-ld': 'structured-data',
  'link-header-api-catalog': 'api-catalog',
};

export type CheckGroup = { id: string; title: string; checks: ReadinessCheck[] };

// The three groups of the design: what agents may do, what they can read and
// what they can do. A check id the admin does not know yet goes in "can read".
const groupOf: Record<string, 'may' | 'read' | 'do'> = {
  'robots-txt': 'may',
  'content-signal': 'may',
  'ai-bot-rules': 'may',
  'x-robots-tag': 'may',
  'bot-ua-differential': 'may',
  'link-header-api-catalog': 'do',
};

const groupTitles = { may: 'What agents may do', read: 'What agents can read', do: 'What agents can do' } as const;

export function groupChecks(checks: ReadinessCheck[]): CheckGroup[] {
  return (['may', 'read', 'do'] as const)
    .map((id) => ({ id, title: groupTitles[id], checks: checks.filter((c) => (groupOf[c.id] ?? 'read') === id) }))
    .filter((group) => group.checks.length > 0);
}

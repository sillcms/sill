import { expect, test } from 'bun:test';
import { QueryClient } from '@tanstack/react-query';
import { applyRunResult, checkCard, groupChecks, type ReadinessCheck, type ReadinessResult, readinessKey, runErrorText } from './agent-readiness';
import { agentCards } from './agents';
import { ApiError } from './api';

const result: ReadinessResult = { score: 0, passed: 0, total: 0, target: 'https://example.com/', ran_at: '2026-12-19T00:00:00Z', checks: [] };

const check = (id: string): ReadinessCheck => ({ id, title: id, status: 'pass', meaning: '', fix: '', message: '' });

test('a refused run within the cooldown names the wait', () => {
  expect(runErrorText(new ApiError(429, 'too many', undefined, [], {}, 42))).toBe('Try again in 42 seconds.');
  expect(runErrorText(new ApiError(429, 'too many', undefined, [], {}, 1))).toBe('Try again in 1 second.');
  expect(runErrorText(new ApiError(409, 'SITE_URL is not set'))).toBe('SITE_URL is not set');
  expect(runErrorText(new TypeError('offline'))).toBe('Could not reach the server.');
});

test('every check with a card points at a card on the screen', () => {
  const ids = new Set(agentCards.map((card) => card.id));
  for (const card of Object.values(checkCard)) expect(ids.has(card)).toBe(true);
});

test('checks group as the design does, in order, and an unknown id reads as content', () => {
  const groups = groupChecks(['link-header-api-catalog', 'sitemap', 'robots-txt', 'new-check'].map(check));
  expect(groups.map((g) => g.title)).toEqual(['What agents may do', 'What agents can read', 'What agents can do']);
  expect(groups[1]?.checks.map((c) => c.id)).toEqual(['sitemap', 'new-check']);
});

test('a run result is not overwritten by a load of the last result that was still in flight', async () => {
  const client = new QueryClient();
  const older = { ...result, score: 40 };
  const newer = { ...result, score: 93 };
  let finishLoad: (r: ReadinessResult) => void = () => {};
  const load = client.fetchQuery({
    queryKey: readinessKey,
    queryFn: ({ signal }) =>
      new Promise<ReadinessResult>((resolve, reject) => {
        finishLoad = resolve;
        signal.addEventListener('abort', () => reject(signal.reason));
      }),
  });
  await applyRunResult(client, newer);
  finishLoad(older);
  await load.catch(() => {});
  expect(client.getQueryData<ReadinessResult>(readinessKey)?.score).toBe(93);
});

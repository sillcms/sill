/// <reference types="bun" />
import { afterEach, describe, expect, test } from 'bun:test';
import { cancelScheduledDraft, discardDraft, publishDraft, scheduleEntry } from './entries';
import { mustAt } from './test-utils';

type Call = { url: string; method: string | undefined; ifMatch: string | null; body: unknown };

const realFetch = globalThis.fetch;
afterEach(() => {
  globalThis.fetch = realFetch;
});

function fakeFetch() {
  const calls: Call[] = [];
  const fetcher = Object.assign(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url;
    calls.push({ url, method: init?.method, ifMatch: new Headers(init?.headers).get('If-Match'), body: typeof init?.body === 'string' ? JSON.parse(init.body) : undefined });
    return new Response(JSON.stringify({ data: { id: 'e1', version: 5 } }), {
      status: 200,
      headers: { 'Content-Type': 'application/json' },
    });
  }, realFetch);
  globalThis.fetch = fetcher;
  return calls;
}

// #278 review: both routes answer 428 without If-Match.
describe('working draft actions', () => {
  test('publishDraft sends the version as If-Match', async () => {
    const calls = fakeFetch();
    await publishDraft('e1', 4);
    const call = mustAt(calls, 0);
    expect(call.url).toBe('/api/v1/admin/entries/e1/draft/publish');
    expect(call.method).toBe('POST');
    expect(call.ifMatch).toBe('"4"');
  });

  test('discardDraft sends the version as If-Match', async () => {
    const calls = fakeFetch();
    await discardDraft('e1', 9);
    const call = mustAt(calls, 0);
    expect(call.url).toBe('/api/v1/admin/entries/e1/draft');
    expect(call.method).toBe('DELETE');
    expect(call.ifMatch).toBe('"9"');
  });
});

describe('scheduled changes', () => {
  test('scheduling a live entry never changes its published status', async () => {
    const calls = fakeFetch();
    await scheduleEntry({ id: 'e1', status: 'published' }, '2027-01-18T11:45:00Z');
    expect(calls).toHaveLength(1);
    const call = mustAt(calls, 0);
    expect(call.url).toBe('/api/v1/admin/entries/e1/draft/schedule');
    expect(call.method).toBe('POST');
    expect(call.body).toEqual({ publish_at: '2027-01-18T11:45:00Z' });
  });

  test('first publication still uses the scheduled status', async () => {
    const calls = fakeFetch();
    await scheduleEntry({ id: 'e1', status: 'draft' }, '2027-01-18T11:45:00Z');
    const call = mustAt(calls, 0);
    expect(call.url).toBe('/api/v1/admin/entries/e1/status');
    expect(call.body).toEqual({ status: 'scheduled', publish_at: '2027-01-18T11:45:00Z' });
  });

  test('cancelling removes only the schedule, not the working draft', async () => {
    const calls = fakeFetch();
    await cancelScheduledDraft('e1');
    const call = mustAt(calls, 0);
    expect(call.url).toBe('/api/v1/admin/entries/e1/draft/schedule');
    expect(call.method).toBe('DELETE');
    expect(call.body).toBeUndefined();
  });
});

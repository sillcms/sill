/// <reference types="bun" />
import { afterEach, describe, expect, test } from 'bun:test';
import { discardDraft, publishDraft } from './entries';
import { mustAt } from './test-utils';

type Call = { url: string; method: string | undefined; ifMatch: string | null };

const realFetch = globalThis.fetch;
afterEach(() => {
  globalThis.fetch = realFetch;
});

function fakeFetch() {
  const calls: Call[] = [];
  globalThis.fetch = (async (url: string, init: RequestInit) => {
    calls.push({ url, method: init.method, ifMatch: new Headers(init.headers).get('If-Match') });
    return new Response(JSON.stringify({ data: { id: 'e1', version: 5 } }), {
      status: 200,
      headers: { 'Content-Type': 'application/json' },
    });
  }) as typeof fetch;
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

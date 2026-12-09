/// <reference types="bun" />
import { afterEach, describe, expect, test } from 'bun:test';
import { ApiError } from './api';
import { createPreviewLink } from './preview';
import { mustAt } from './test-utils';

const realFetch = globalThis.fetch;
afterEach(() => {
  globalThis.fetch = realFetch;
});

function fakeFetch(status: number, body: unknown) {
  const calls: { url: string; method?: string | undefined; body: unknown }[] = [];
  globalThis.fetch = (async (url: string, init: RequestInit) => {
    calls.push({ url, method: init.method, body: JSON.parse(String(init.body)) });
    return new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });
  }) as typeof fetch;
  return calls;
}

describe('createPreviewLink', () => {
  test('asks for a link to the entry that expires in one hour and returns its page', async () => {
    const calls = fakeFetch(201, { data: { id: 'l1', token: 'pv_x', url: 'https://site.test/preview/pv_x/' } });
    const link = await createPreviewLink('e1', new Date('2026-12-09T10:00:00Z'));
    expect(link.url).toBe('https://site.test/preview/pv_x/');
    const call = mustAt(calls, 0);
    expect(call.url).toBe('/api/v1/admin/entries/e1/preview-links');
    expect(call.method).toBe('POST');
    expect(call.body).toEqual({ expires_at: '2026-12-09T11:00:00.000Z' });
  });

  test('a refusal surfaces as an ApiError with its status', async () => {
    fakeFetch(403, { detail: 'forbidden' });
    const err = await createPreviewLink('e1').catch((e: unknown) => e);
    expect(err).toBeInstanceOf(ApiError);
    expect(err).toMatchObject({ status: 403 });
  });
});

/// <reference types="bun" />
import { afterEach, describe, expect, test } from 'bun:test';
import { ApiError } from './api';
import type { EntryInput } from './entries';
import { MAX_BODY_BYTES, SAVE_REFUSED, saveEntry, StaleVersionError, typistOf } from './entry-save';
import { mustAt } from './test-utils';

type Call = { url: string; method?: string | undefined; headers: Record<string, string>; body: unknown };

const realFetch = globalThis.fetch;
afterEach(() => {
  globalThis.fetch = realFetch;
});

function fakeFetch(status: number, body: unknown) {
  const calls: Call[] = [];
  globalThis.fetch = (async (url: string, init: RequestInit) => {
    calls.push({
      url,
      method: init.method,
      headers: init.headers as Record<string, string>,
      body: JSON.parse(String(init.body)),
    });
    return new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });
  }) as typeof fetch;
  return calls;
}

const input: EntryInput = { type: 'post', lang: 'en', slug: 'hello', title: 'Hello', body: [], seo: {} };
const saved = { id: 'e1', ...input, version: 8 };

describe('typistOf', () => {
  test('text typed while viewing as a user is the administrator\'s, not that user\'s', () => {
    const impersonation = {
      id: 'i1', administrator_id: 'u9', administrator_name: 'Admin', target_id: 'u1', target_name: 'Ada', reason: 'look',
      started_at: '', expires_at: '', ended_at: null, end_cause: '' as const, active: true,
    };
    expect(typistOf({ id: 'u1' })).toBe('u1');
    expect(typistOf({ id: 'u1', impersonation: null })).toBe('u1');
    expect(typistOf({ id: 'u1', impersonation })).toBe('u1/u9');
  });
});

describe('saveEntry', () => {
  test('content over the size limit is refused with a clear message before it is sent', async () => {
    const calls = fakeFetch(200, { data: saved });
    // Two bytes each in UTF-8, so the character count alone is under the limit.
    const block = { _type: 'block', pad: 'é'.repeat(MAX_BODY_BYTES / 2) };
    const err = await saveEntry('e1', { ...input, body: [block] }, { version: 7, autosave: false, typist: 'u1' }).catch((e: unknown) => e);
    expect(err).toBeInstanceOf(ApiError);
    expect(err).toMatchObject({ field: 'body', message: expect.stringContaining('at most 2 MiB') });
    expect(calls).toHaveLength(0);
  });

  test('a refused save, autosave included, says what the editor may not do', async () => {
    fakeFetch(403, { status: 403, detail: 'forbidden', code: 'forbidden' });
    for (const autosave of [true, false]) {
      const err = await saveEntry('e1', input, { version: 7, autosave, typist: 'u1' }).catch((e: unknown) => e);
      expect(err).toBeInstanceOf(ApiError);
      expect(err).toMatchObject({ status: 403, message: SAVE_REFUSED });
    }
  });

  test('a versioned autosave sends If-Match and ?autosave=1', async () => {
    const calls = fakeFetch(200, { data: saved });
    expect(await saveEntry('e1', input, { version: 7, autosave: true, typist: 'u1' })).toEqual(saved as never);
    expect(calls).toHaveLength(1);
    const call = mustAt(calls, 0);
    expect(call.url).toBe('/api/v1/admin/entries/e1?autosave=1');
    expect(call.method).toBe('PUT');
    expect(call.headers['If-Match']).toBe('"7"');
    expect(call.headers['X-CMS-CSRF']).toBe('1');
    expect(call.body).toEqual(input);
  });

  test('a versioned explicit save sends If-Match without the autosave parameter', async () => {
    const calls = fakeFetch(200, { data: saved });
    await saveEntry('e1', input, { version: 3, autosave: false, typist: 'u1' });
    const call = mustAt(calls, 0);
    expect(call.url).toBe('/api/v1/admin/entries/e1');
    expect(call.headers['If-Match']).toBe('"3"');
  });

  test('an entry without a version saves the old way', async () => {
    const calls = fakeFetch(200, { data: { ...saved, version: undefined } });
    await saveEntry('e1', input, { version: undefined, autosave: true, typist: 'u1' });
    const call = mustAt(calls, 0);
    expect(call.url).toBe('/api/v1/admin/entries/e1');
    expect(call.headers['If-Match']).toBeUndefined();
  });

  test('a stale_version 409 becomes StaleVersionError with the current version', async () => {
    fakeFetch(409, { status: 409, code: 'stale_version', detail: 'stale', current_version: 9 });
    const err = await saveEntry('e1', input, { version: 7, autosave: true, typist: 'u1' }).catch((e) => e);
    expect(err).toBeInstanceOf(StaleVersionError);
    expect((err as StaleVersionError).currentVersion).toBe(9);
  });

  test('another 409 (a taken slug) stays an ApiError', async () => {
    fakeFetch(409, { status: 409, code: 'conflict', detail: 'Slug is taken.' });
    const err = await saveEntry('e1', input, { version: 7, autosave: false, typist: 'u1' }).catch((e) => e);
    expect(err).toBeInstanceOf(ApiError);
    expect(err).not.toBeInstanceOf(StaleVersionError);
    expect((err as ApiError).message).toBe('Slug is taken.');
  });

  test('without a version a 409 is never read as stale', async () => {
    fakeFetch(409, { status: 409, code: 'stale_version', detail: 'stale' });
    const err = await saveEntry('e1', input, { version: undefined, autosave: false, typist: 'u1' }).catch((e) => e);
    expect(err).not.toBeInstanceOf(StaleVersionError);
  });
});

/// <reference types="bun" />
import { describe, expect, test } from 'bun:test';
import { ApiError, type Fetcher } from './api';
import { createPreviewLink, sendLivePreview } from './preview';
import { mustAt } from './test-utils';

function fakeFetch(status: number, body: unknown) {
  const calls: { url: string; method?: string | undefined; body: unknown; revision?: string | undefined }[] = [];
  const fetcher: Fetcher = async (url, init) => {
    calls.push({ url, method: init.method, body: JSON.parse(String(init.body)), revision: new Headers(init.headers).get('X-Live-Preview-Revision') ?? undefined });
    return new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });
  };
  return { calls, fetcher };
}

describe('createPreviewLink', () => {
  test('asks for a link to the entry that expires in one hour and returns its page', async () => {
    const { calls, fetcher } = fakeFetch(201, { data: { id: 'l1', token: 'pv_x', url: 'https://site.test/preview/pv_x/' } });
    const link = await createPreviewLink('e1', new Date('2026-12-09T10:00:00Z'), fetcher);
    expect(link.url).toBe('https://site.test/preview/pv_x/');
    const call = mustAt(calls, 0);
    expect(call.url).toBe('/api/v1/admin/entries/e1/preview-links');
    expect(call.method).toBe('POST');
    expect(call.body).toEqual({ expires_at: '2026-12-09T11:00:00.000Z' });
  });

  test('a refusal surfaces as an ApiError with its status', async () => {
    const { fetcher } = fakeFetch(403, { detail: 'forbidden' });
    const err = await createPreviewLink('e1', new Date(), fetcher).catch((e: unknown) => e);
    expect(err).toBeInstanceOf(ApiError);
    expect(err).toMatchObject({ status: 403 });
  });
});

describe('sendLivePreview', () => {
  test('puts the unsaved fields to the entry and returns the frame address', async () => {
    const { calls, fetcher } = fakeFetch(200, { data: { token: 'lp_x', url: 'https://site.test/preview/lp_x/', expires_at: '2026-12-20T10:30:00Z' } });
    const input = { type: 'post' as const, slug: 'hello', lang: 'en', title: 'Unsaved', body: [] };
    const preview = await sendLivePreview('e1', input, 42, fetcher);
    expect(preview.url).toBe('https://site.test/preview/lp_x/');
    const call = mustAt(calls, 0);
    expect(call.url).toBe('/api/v1/admin/entries/e1/live-preview');
    expect(call.method).toBe('PUT');
    expect(call.body).toEqual(input);
    expect(call.revision).toBe('42');
  });
});

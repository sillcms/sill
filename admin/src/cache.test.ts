/// <reference types="bun" />
import { describe, expect, test } from 'bun:test';
import { ApiError } from './api';
import {
  cacheActorLabel,
  cdnTestErrorMessage,
  cdnTestResultMessage,
  clearCacheErrorMessage,
  clearSiteCache,
  purgeStatusLabel,
  setCDNPurge,
  testCDNConnection,
} from './cache';

describe('cache', () => {
  test('cacheActorLabel prefers trimmed name, falls back to email, and handles deleted users', () => {
    expect(cacheActorLabel({ id: '1', name: ' Alice Admin ', email: 'alice@example.test' })).toBe('Alice Admin');
    expect(cacheActorLabel({ id: '1', name: '   ', email: 'alice@example.test' })).toBe('alice@example.test');
    expect(cacheActorLabel(null)).toBe('Former user');
  });

  test('clearCacheErrorMessage surfaces the server cooldown on 429 and hides 5xx detail', () => {
    const rateLimited = new ApiError(429, 'Too many attempts. Wait a few minutes and try again.', undefined, [], {
      detail: 'cache was cleared recently; try again in 42 seconds',
      code: 'rate_limited',
    });
    expect(clearCacheErrorMessage(rateLimited)).toBe('Cache was cleared recently; try again in 42 seconds.');

    const generic429 = new ApiError(429, 'Too many attempts.', undefined, [], {});
    expect(clearCacheErrorMessage(generic429)).toBe('The cache was cleared recently. Wait a minute and try again.');

    expect(clearCacheErrorMessage(new ApiError(403, 'forbidden'))).toBe('forbidden');
    expect(clearCacheErrorMessage(new ApiError(500, 'internal error'))).toBe('Could not clear the cache. Try again.');
    expect(clearCacheErrorMessage(new Error('network'))).toBe('Could not reach the server.');
  });

  test('clearSiteCache posts to /cache/clear with CSRF header and returns CacheStatus', async () => {
    let seenUrl = '';
    let seenInit: RequestInit | undefined;
    const status = {
      last_cleared_at: '2026-12-11T10:00:00Z',
      last_cleared_by: { id: 'u1', name: 'Alice', email: 'alice@example.test' },
      cdn: { configured: true, enabled: true, last_purge: null },
    };
    const got = await clearSiteCache(async (url, init) => {
      seenUrl = url;
      seenInit = init;
      return new Response(JSON.stringify({ data: status }), {
        status: 202,
        headers: { 'Content-Type': 'application/json' },
      });
    });
    expect(seenUrl).toBe('/api/v1/admin/cache/clear');
    expect(seenInit?.method).toBe('POST');
    expect(new Headers(seenInit?.headers).get('X-CMS-CSRF')).toBe('1');
    expect(got).toEqual(status);
  });

  test('setCDNPurge sends PUT /cache/cdn with the flag only', async () => {
    let seenUrl = '';
    let seenInit: RequestInit | undefined;
    const status = { last_cleared_at: null, last_cleared_by: null, cdn: { configured: true, enabled: false, last_purge: null } };
    const got = await setCDNPurge(false, async (url, init) => {
      seenUrl = url;
      seenInit = init;
      return new Response(JSON.stringify({ data: status }), { status: 200, headers: { 'Content-Type': 'application/json' } });
    });
    expect(seenUrl).toBe('/api/v1/admin/cache/cdn');
    expect(seenInit?.method).toBe('PUT');
    expect(seenInit?.body).toBe('{"enabled":false}');
    expect(got.cdn.enabled).toBe(false);
  });

  test('testCDNConnection posts and maps each result to a message', async () => {
    let seenUrl = '';
    const got = await testCDNConnection(async (url) => {
      seenUrl = url;
      return new Response(JSON.stringify({ data: { ok: false, error: 'unauthorized' } }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      });
    });
    expect(seenUrl).toBe('/api/v1/admin/cache/cdn/test');
    expect(cdnTestResultMessage(got)).toContain('refused the credentials');
    expect(cdnTestResultMessage({ ok: true })).toContain('Connection works');
    expect(cdnTestResultMessage({ ok: false, error: 'timeout' })).toBe('The CDN did not answer in time.');
  });

  test('cdnTestErrorMessage shows the cooldown and hides 5xx detail', () => {
    const limited = new ApiError(429, 'Too many', undefined, [], {
      detail: 'the CDN connection was tested recently; try again in 30 seconds',
    });
    expect(cdnTestErrorMessage(limited)).toBe('The CDN connection was tested recently; try again in 30 seconds.');
    expect(cdnTestErrorMessage(new ApiError(500, 'internal error'))).toBe('Could not test the connection. Try again.');
    expect(cdnTestErrorMessage(new Error('x'))).toBe('Could not reach the server.');
  });

  test('purgeStatusLabel reads deploy statuses', () => {
    expect(purgeStatusLabel(null)).toBe('None yet');
    expect(purgeStatusLabel({ status: 'failed', started_at: '2026-12-11T10:00:00Z', finished_at: null })).toBe('Failed');
    expect(purgeStatusLabel({ status: 'succeeded', started_at: '2026-12-11T10:00:00Z', finished_at: null })).toBe(
      'Succeeded',
    );
  });
});

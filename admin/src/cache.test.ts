/// <reference types="bun" />
import { describe, expect, test } from 'bun:test';
import { ApiError } from './api';
import { cacheActorLabel, clearCacheErrorMessage, clearSiteCache } from './cache';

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
});

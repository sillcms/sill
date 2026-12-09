/// <reference types="bun" />
import { describe, expect, test } from 'bun:test';
import type { Fetcher } from './api';
import { canManageRedirects, ignoreNotFound, isPatternSource, notFoundListPath, redirectListPath, saveRedirect } from './redirects';
import { mustAt } from './test-utils';

function fakeFetch(status: number, body: unknown) {
  const calls: { url: string; method?: string | undefined; body: unknown }[] = [];
  const fetcher: Fetcher = async (url, init) => {
    calls.push({ url, method: init.method, body: init.body === undefined ? undefined : JSON.parse(String(init.body)) });
    return new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });
  };
  return { calls, fetcher };
}

describe('list paths', () => {
  test('redirects page 3 with every filter', () => {
    const path = redirectListPath({ page: 3, q: 'blog', match: 'pattern', type: 410 });
    expect(path).toBe('/redirects?limit=50&offset=100&q=blog&match=pattern&type=410');
  });

  test('the 404 log sends only the flags that are on', () => {
    expect(notFoundListPath({ page: 1, new: true, ignored: false })).toBe('/not-found?limit=50&offset=0&new=true');
    expect(notFoundListPath({ page: 2, q: 'x', ignored: true, bots: true })).toBe(
      '/not-found?limit=50&offset=50&q=x&ignored=true&bots=true',
    );
  });
});

describe('saveRedirect', () => {
  const input = { source_path: '/old', target: '/new', status: 301 as const };
  const saved = { data: { id: 'r1' }, check: { loop: false } };

  test('without an id it creates', async () => {
    const { calls, fetcher } = fakeFetch(201, saved);
    await saveRedirect(undefined, input, fetcher);
    const call = mustAt(calls, 0);
    expect(call.url).toBe('/api/v1/admin/redirects');
    expect(call.method).toBe('POST');
    expect(call.body).toEqual(input);
  });

  test('with an id it replaces that redirect', async () => {
    const { calls, fetcher } = fakeFetch(200, saved);
    await saveRedirect('r1', input, fetcher);
    const call = mustAt(calls, 0);
    expect(call.url).toBe('/api/v1/admin/redirects/r1');
    expect(call.method).toBe('PUT');
  });
});

test('ignoreNotFound sends the path in the body, slashes intact', async () => {
  const { calls, fetcher } = fakeFetch(200, { data: { ignored: 1 } });
  await ignoreNotFound('/a/b?c', fetcher);
  const call = mustAt(calls, 0);
  expect(call.url).toBe('/api/v1/admin/not-found/ignore');
  expect(call.body).toEqual({ paths: ['/a/b?c'] });
});

test('isPatternSource spots the syntax the API reads as a pattern', () => {
  expect(isPatternSource('/help/:topic')).toBe(true);
  expect(isPatternSource('/docs/*')).toBe(true);
  expect(isPatternSource('/a:b/c')).toBe(false);
  expect(isPatternSource('/old/page')).toBe(false);
  expect(isPatternSource('/x*/y')).toBe(false);
});

test('only editors and administrators see the redirects screen', () => {
  expect(['administrator', 'editor', 'author', 'contributor'].filter(canManageRedirects)).toEqual(['administrator', 'editor']);
});

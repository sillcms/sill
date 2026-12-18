import { afterEach, describe, expect, setSystemTime, test } from 'bun:test';
import { QueryClient } from '@tanstack/react-query';
import { ApiError } from './api';
import { cappedCount, durationText, isForbidden, publishWindowQuery, upcomingWindow } from './home';

describe('upcomingWindow', () => {
  test('runs from now to seven days ahead, whatever the browser zone', () => {
    const now = new Date('2026-01-14T15:20:00Z');
    expect(upcomingWindow(now)).toEqual({ from: '2026-01-14T15:20:00.000Z', to: '2026-01-21T15:20:00.000Z' });
  });
});

describe('durationText', () => {
  test('formats seconds and minutes for deploy durations', () => {
    expect(durationText(null)).toBe('Not recorded');
    expect(durationText(800)).toBe('1s');
    expect(durationText(42_000)).toBe('42s');
    expect(durationText(125_000)).toBe('2m 5s');
    expect(durationText(120_000)).toBe('2m');
  });
});

describe('isForbidden', () => {
  test('recognizes only API 403 responses', () => {
    expect(isForbidden(new ApiError(403, 'forbidden'))).toBe(true);
    expect(isForbidden(new ApiError(404, 'not found'))).toBe(false);
    expect(isForbidden(new Error('forbidden'))).toBe(false);
  });
});

describe('publishWindowQuery', () => {
  const realFetch = globalThis.fetch;
  afterEach(() => {
    globalThis.fetch = realFetch;
    setSystemTime();
  });

  test('works out the window on every fetch, not once', async () => {
    const urls: string[] = [];
    globalThis.fetch = Object.assign(
      async (input: string | URL | Request) => {
        urls.push(String(input));
        return Response.json({ data: [], total: 0 });
      },
      { preconnect: realFetch.preconnect },
    );
    const client = new QueryClient();
    const query = publishWindowQuery('en');
    setSystemTime(new Date('2026-01-14T15:20:00Z'));
    await client.fetchQuery(query);
    setSystemTime(new Date('2026-01-15T15:20:00Z'));
    await client.fetchQuery(query);
    const froms = urls.map((u) => new URL(u, 'http://x').searchParams.get('publish_from'));
    const tos = urls.map((u) => new URL(u, 'http://x').searchParams.get('publish_to'));
    expect(froms).toEqual(['2026-01-14T15:20:00.000Z', '2026-01-15T15:20:00.000Z']);
    expect(tos).toEqual(['2026-01-21T15:20:00.000Z', '2026-01-22T15:20:00.000Z']);
    expect(new URL(urls[0] ?? '', 'http://x').searchParams.get('sort')).toBe('scheduled_at');
  });
});

describe('cappedCount', () => {
  test('marks a list at the server cap as a lower bound', () => {
    expect(cappedCount(3)).toBe('3');
    expect(cappedCount(19)).toBe('19');
    expect(cappedCount(20)).toBe('20+');
    expect(cappedCount(21)).toBe('20+');
  });
});

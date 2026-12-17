import { describe, expect, test } from 'bun:test';
import { ApiError } from './api';
import { durationText, isForbidden, upcomingWindow } from './home';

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

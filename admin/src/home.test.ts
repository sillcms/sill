import { describe, expect, test } from 'bun:test';
import { ApiError } from './api';
import { durationText, isForbidden, weekWindow } from './home';

describe('weekWindow', () => {
  test('returns Monday through Sunday of the current week', () => {
    expect(weekWindow(new Date(2026, 0, 14, 15, 20))).toEqual({
      from: new Date(2026, 0, 12, 0, 0, 0, 0).toISOString(),
      to: new Date(2026, 0, 18, 23, 59, 59, 999).toISOString(),
    });
  });

  test('keeps Monday as the first day of the week', () => {
    expect(weekWindow(new Date(2026, 0, 12, 9, 0)).from).toBe(new Date(2026, 0, 12, 0, 0, 0, 0).toISOString());
    expect(weekWindow(new Date(2026, 0, 18, 9, 0)).from).toBe(new Date(2026, 0, 12, 0, 0, 0, 0).toISOString());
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

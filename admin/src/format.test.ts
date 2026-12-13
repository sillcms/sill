import { expect, test } from 'bun:test';
import { formatDate, formatDateTime, formatMonthDay, formatShortDate, formatTime } from './format';

const at = new Date('2026-12-05T14:07:09Z');

// The shared formats replace inline toLocale*String calls, so each must print
// exactly what the call it replaced printed.
test('formats match the toLocale calls they replace', () => {
  expect(formatDateTime(at.toISOString())).toBe(at.toLocaleString());
  expect(formatDate(at.toISOString())).toBe(at.toLocaleDateString());
  expect(formatTime(at)).toBe(at.toLocaleTimeString());
  expect(formatShortDate(at.toISOString())).toBe(at.toLocaleDateString(undefined, { day: 'numeric', month: 'short', year: 'numeric' }));
});

test('formatMonthDay adds the year only when asked', () => {
  const noon = new Date(2026, 11, 5, 12);
  expect(formatMonthDay(noon, false)).toBe('Dec 5');
  expect(formatMonthDay(noon, true)).toBe('Dec 5, 2026');
});

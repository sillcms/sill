import { expect, test } from 'bun:test';
import { pickerDays, stepDate, stepMonth, dateTimeInZone, zonedInstant } from './date-time';

test('the picker uses Monday-first cells and the real month length', () => {
  const days = pickerDays('2026-12');
  expect(days.slice(0, 3)).toEqual([null, '2026-12-01', '2026-12-02']);
  expect(days.filter(Boolean)).toHaveLength(31);
  expect(days).toHaveLength(35);
  expect(days[12]).toBe('2026-12-12');
});

test('leap years and six-row months keep their actual dates', () => {
  expect(pickerDays('2028-02').filter(Boolean)).toHaveLength(29);
  expect(pickerDays('2027-02').filter(Boolean)).toHaveLength(28);
  expect(pickerDays('2026-03')).toHaveLength(42);
});

test('day and month keyboard movement cross boundaries without overflowing', () => {
  expect(stepDate('2026-12-31', 1)).toBe('2027-01-01');
  expect(stepDate('2026-12-01', -1)).toBe('2026-11-30');
  expect(stepDate('2026-12-12', 7)).toBe('2026-12-19');
  expect(stepMonth('2027-01-31', 1)).toBe('2027-02-28');
  expect(stepMonth('2028-01-31', 1)).toBe('2028-02-29');
  expect(stepMonth('2027-01-31', -1)).toBe('2026-12-31');
});

test('local date values use the selected calendar day rather than UTC', () => {
  expect(dateTimeInZone(new Date(2026, 11, 12, 23, 45), Intl.DateTimeFormat().resolvedOptions().timeZone)).toBe('2026-12-12T23:45');
});

test('the displayed clock and UTC instant respect an explicit time zone', () => {
  expect(dateTimeInZone(new Date('2026-12-18T23:45:00Z'), 'Asia/Jerusalem')).toBe('2026-12-19T01:45');
  expect(dateTimeInZone(new Date('2026-12-18T00:00:00Z'), 'UTC')).toBe('2026-12-18T00:00');
  expect(zonedInstant('2026-12-18T13:45', 'Asia/Jerusalem')).toEqual({ kind: 'valid', instant: '2026-12-18T11:45:00.000Z' });
  expect(zonedInstant('2026-12-18T13:45', 'America/New_York')).toEqual({ kind: 'valid', instant: '2026-12-18T18:45:00.000Z' });
  expect(zonedInstant('2026-12-18T13:45', 'Asia/Kathmandu')).toEqual({ kind: 'valid', instant: '2026-12-18T08:00:00.000Z' });
  expect(zonedInstant('2026-12-18T13:45', 'Pacific/Kiritimati')).toEqual({ kind: 'valid', instant: '2026-12-17T23:45:00.000Z' });
});

test('invalid dates, incomplete times and DST gaps cannot silently normalize', () => {
  for (const value of ['', '2026-12-18T', '2026-02-30T09:00', '2026-12-18T24:00', '2027-03-14T02:30']) {
    expect(zonedInstant(value, 'America/New_York')).toEqual({ kind: 'invalid' });
  }
});

test('repeated DST times require an unambiguous choice', () => {
  expect(zonedInstant('2027-11-07T01:30', 'America/New_York')).toEqual({ kind: 'ambiguous' });
  expect(zonedInstant('2027-04-04T01:45', 'Australia/Lord_Howe')).toEqual({ kind: 'ambiguous' });
});

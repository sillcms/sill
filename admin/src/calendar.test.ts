import { expect, test } from 'bun:test';
import { calendarDay, calendarLoad, calendarDays, calendarItems, calendarWindow, isCalendarDate, localMidnight, moveCalendar, scheduledTime, scheduleTimeZone } from './calendar';
import type { Entry } from './entries';
import type { Release } from './releases';

test('invalid date links are rejected without throwing', () => {
  expect(isCalendarDate('not-a-date')).toBe(false);
  expect(isCalendarDate('2026-02-31')).toBe(false);
  expect(isCalendarDate('2024-02-29')).toBe(true);
});

test('a year under 100 stays the typed year at local midnight', () => {
  const zone = process.env.TZ;
  process.env.TZ = 'UTC';
  try {
    expect(localMidnight('0098-01-02')).toBe('0098-01-02T00:00:00.000Z');
  } finally {
    if (zone === undefined) delete process.env.TZ;
    else process.env.TZ = zone;
  }
});

test('month and week grids stay on date boundaries across years', () => {
  const month = calendarDays('2026-12-15', 'month');
  expect(month).toHaveLength(42);
  expect(month[0]).toBe('2026-11-29');
  expect(month.at(-1)).toBe('2027-01-09');
  expect(calendarDays('2026-12-15', 'week')).toEqual(['2026-12-13', '2026-12-14', '2026-12-15', '2026-12-16', '2026-12-17', '2026-12-18', '2026-12-19']);
});
test('month navigation from the 31st never skips February', () => {
  expect(moveCalendar('2026-01-31', 'month', 1)).toBe('2026-02-01');
  expect(moveCalendar('2024-02-29', 'month', 1)).toBe('2024-03-01');
  expect(moveCalendar('2026-12-27', 'week', 1)).toBe('2027-01-03');
});
test('one instant belongs to the day in the profile time zone, not UTC', () => {
  const instant = new Date('2026-12-31T23:30:00Z');
  expect(calendarDay(instant, 'Asia/Jerusalem')).toBe('2027-01-01');
  expect(calendarDay(instant, 'America/Los_Angeles')).toBe('2026-12-31');
});
test('the query window covers zone offsets and fits the API 62-day maximum', () => {
  const window = calendarWindow(calendarDays('2026-12-15', 'month'));
  expect(window).toEqual({ from: '2026-11-28T00:00:00.000Z', to: '2027-01-10T23:59:59.999Z' });
  expect(Date.parse(window.to) - Date.parse(window.from)).toBeLessThan(62 * 86_400_000);
});
test('a scheduled live update uses its draft date, not its original publication', () => {
  const entry: Entry = { id: 'entry', type: 'post', lang: 'en', slug: 'news', title: 'News', body: [], seo: {}, status: 'published', version: 1, translation_status: 'in_progress', source_changed: false, comments_closed: false, excerpt: '', has_draft: true, scheduled_kind: 'change', translation_group: 'group', created_at: '', updated_at: '', publish_at: '2026-01-01T09:00:00Z', draft_publish_at: '2026-12-20T09:00:00Z' };
  expect(scheduledTime(entry)).toBe('2026-12-20T09:00:00Z');
});

test('the calendar uses the site time zone before the profile one, as the editor does', () => {
  expect(scheduleTimeZone('Asia/Tokyo', 'Europe/London')).toBe('Asia/Tokyo');
  expect(scheduleTimeZone('', 'Europe/London')).toBe('Europe/London');
  expect(scheduleTimeZone(undefined, '')).toBe(Intl.DateTimeFormat().resolvedOptions().timeZone);
});
test('releases and entries share a day in time order, and move days with the site zone', () => {
  const entry: Entry = { id: 'entry', type: 'post', lang: 'en', slug: 'news', title: 'News', body: [], seo: {}, status: 'scheduled', version: 1, translation_status: 'in_progress', source_changed: false, comments_closed: false, excerpt: '', has_draft: false, translation_group: 'group', created_at: '', updated_at: '', publish_at: '2026-12-16T22:30:00Z' };
  const open: Release = { id: 'open', name: 'Later', status: 'open', entry_count: 1, ready_count: 0, created_at: '', updated_at: '' };
  const release: Release = { ...open, id: 'release', status: 'scheduled', publish_at: '2026-12-16T22:00:00Z' };
  const days = calendarDays('2026-12-15', 'week');
  const utc = calendarItems([entry], [release, open], days, 'UTC');
  expect(utc.get('2026-12-16')?.map((item) => item.kind)).toEqual(['release', 'entry']);
  expect(utc.size).toBe(1);
  const jerusalem = calendarItems([entry], [release], days, 'Asia/Jerusalem');
  expect(jerusalem.has('2026-12-16')).toBe(false);
  expect(jerusalem.get('2026-12-17')?.map((item) => item.at)).toEqual(['2026-12-16T22:00:00Z', '2026-12-16T22:30:00Z']);
});
test('a failed or slow release request does not hide the entries, and the empty state waits for both', () => {
  expect(calendarLoad('success', 'error')).toEqual({ grid: true, empty: false, missing: { releases: 'error' } });
  expect(calendarLoad('success', 'pending')).toEqual({ grid: true, empty: false, missing: { releases: 'pending' } });
  expect(calendarLoad('error', 'success')).toEqual({ grid: true, empty: false, missing: { entries: 'error' } });
  expect(calendarLoad('success', 'success')).toEqual({ grid: true, empty: true, missing: {} });
  expect(calendarLoad('pending', 'error')).toEqual({ grid: false, empty: false, missing: {} });
});

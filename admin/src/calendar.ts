import { queryOptions } from '@tanstack/react-query';
import { api } from './api';
import { type Entry, entryKeys } from './entries';
import type { Release } from './releases';

const DAY = 86_400_000;
export type CalendarView = 'month' | 'week';
export const calendarDate = (value: Date) => value.toISOString().slice(0, 10);
const dayFormats = new Map<string, Intl.DateTimeFormat>();
export function isCalendarDate(value: string): boolean {
  if (!/^\d{4}-(0[1-9]|1[0-2])-(0[1-9]|[12]\d|3[01])$/.test(value)) return false;
  const date = new Date(`${value}T12:00:00Z`);
  return !Number.isNaN(date.getTime()) && calendarDate(date) === value;
}
// The start of a day in the browser's zone, add days later. A new date for each
// day, because one that has no midnight starts at 01:00 and would pass that on.
export function localMidnight(day: string, add = 0): string {
  const [year = 0, month = 1, date = 1] = day.split('-').map(Number);
  const value = new Date(0);
  value.setHours(0, 0, 0, 0);
  value.setFullYear(year, month - 1, date + add);
  return value.toISOString();
}
// Scheduled times show in the site's zone when it has one, as the entry
// editor schedules them, then the profile's, then the browser's.
export function scheduleTimeZone(siteZone: string | undefined, profileZone: string | undefined): string {
  return siteZone || profileZone || Intl.DateTimeFormat().resolvedOptions().timeZone;
}
export function calendarDay(value: Date, timeZone: string): string {
  const format = dayFormats.get(timeZone) ?? new Intl.DateTimeFormat('en-CA', { timeZone, year: 'numeric', month: '2-digit', day: '2-digit' });
  dayFormats.set(timeZone, format);
  const parts = format.formatToParts(value);
  return ['year', 'month', 'day'].map((type) => parts.find((part) => part.type === type)?.value).join('-');
}
export function calendarDays(anchor: string, view: CalendarView): string[] {
  const start = new Date(`${anchor}T12:00:00Z`);
  if (view === 'month') start.setUTCDate(1);
  start.setUTCDate(start.getUTCDate() - start.getUTCDay());
  return Array.from({ length: view === 'month' ? 42 : 7 }, (_, index) => calendarDate(new Date(start.getTime() + index * DAY)));
}
export function moveCalendar(anchor: string, view: CalendarView, direction: number): string {
  const value = new Date(`${anchor}T12:00:00Z`);
  if (view === 'month') { value.setUTCDate(1); value.setUTCMonth(value.getUTCMonth() + direction); }
  else value.setUTCDate(value.getUTCDate() + 7 * direction);
  return calendarDate(value);
}
export function calendarWindow(days: readonly string[]): { from: string; to: string } {
  const first = days[0];
  const last = days.at(-1);
  if (!first || !last) throw new Error('A calendar window needs at least one day.');
  return { from: new Date(new Date(`${first}T00:00:00Z`).getTime() - DAY).toISOString(), to: new Date(new Date(`${last}T00:00:00Z`).getTime() + 2 * DAY - 1).toISOString() };
}
export const scheduledTime = (entry: Entry) => entry.draft_publish_at ?? entry.publish_at;
export type CalendarItem = { kind: 'entry'; at: string; entry: Entry } | { kind: 'release'; at: string; release: Release };
// Groups entries and releases by their day in the given zone, keeping only the
// shown days, each day in time order.
export function calendarItems(entries: readonly Entry[], releases: readonly Release[], days: readonly string[], timeZone: string): Map<string, CalendarItem[]> {
  const items: CalendarItem[] = [];
  for (const entry of entries) {
    const at = scheduledTime(entry);
    if (at) items.push({ kind: 'entry', at, entry });
  }
  for (const release of releases) if (release.publish_at) items.push({ kind: 'release', at: release.publish_at, release });
  items.sort((a, b) => Date.parse(a.at) - Date.parse(b.at));
  const shown = new Set(days);
  const byDay = new Map<string, CalendarItem[]>();
  for (const item of items) {
    const key = calendarDay(new Date(item.at), timeZone);
    if (!shown.has(key)) continue;
    const list = byDay.get(key) ?? [];
    list.push(item);
    byDay.set(key, list);
  }
  return byDay;
}
type LoadState = 'pending' | 'error' | 'success';
// What the page shows when entries and releases load separately: the grid as
// soon as either has data, a note for the one still missing, and the empty
// state only once both have loaded.
export function calendarLoad(entries: LoadState, releases: LoadState): { grid: boolean; empty: boolean; missing: { entries?: LoadState; releases?: LoadState } } {
  const grid = entries === 'success' || releases === 'success';
  return {
    grid,
    empty: entries === 'success' && releases === 'success',
    missing: grid ? { ...(entries !== 'success' && { entries }), ...(releases !== 'success' && { releases }) } : {},
  };
}
export const calendarQuery = (days: readonly string[], lang: string | undefined) => {
  const window = calendarWindow(days);
  return queryOptions({
    queryKey: [...entryKeys.lists(), 'calendar', { ...window, lang }],
    queryFn: async ({ signal }) => {
      const entries: Entry[] = [];
      for (let offset = 0; ; ) {
        const params = new URLSearchParams({ publish_from: window.from, publish_to: window.to, limit: '100', offset: String(offset), sort: 'publish_date' });
        if (lang) params.set('lang', lang);
        const result = await api<{ data: Entry[]; total: number }>(`/entries?${params}`, { signal });
        entries.push(...result.data);
        offset += result.data.length;
        if (result.data.length < 100 || offset >= result.total) return entries;
      }
    },
  });
};

/// <reference types="bun" />
import { expect, test } from 'bun:test';
import { announcement, countdown, noteActivity, noteEnded, phase, readShared, recordExpiry, WARN_MS } from './session-expiry';

function fresh(): Storage {
  localStorage.clear();
  return localStorage;
}

const t0 = Date.parse('2026-12-20T10:00:00Z');
const minute = 60_000;

test('a six-minute session warns after one minute with a countdown from 5:00', () => {
  const s = fresh();
  recordExpiry(new Date(t0 + 6 * minute).toISOString(), t0, s);
  expect(phase(readShared(s), t0 + 59_000).kind).toBe('active');
  expect(phase(readShared(s), t0 + minute)).toEqual({ kind: 'warn', remainingMs: WARN_MS });
  expect(countdown(WARN_MS)).toBe('5:00');
  expect(countdown(9_001)).toBe('0:10');
});

test('a request in any tab since the last check asks the server instead of warning', () => {
  const s = fresh();
  recordExpiry(new Date(t0 + 6 * minute).toISOString(), t0, s);
  noteActivity(t0 + 30_000, s);
  expect(phase(readShared(s), t0 + 2 * minute).kind).toBe('recheck');
  // Stay signed in, from any tab: the new expiry closes the warning everywhere.
  recordExpiry(new Date(t0 + 8 * minute).toISOString(), t0 + 2 * minute, s);
  expect(phase(readShared(s), t0 + 2 * minute).kind).toBe('active');
});

test('at the expiry time the server decides, and a sign-out in another tab ends this one', () => {
  const s = fresh();
  recordExpiry(new Date(t0 + 6 * minute).toISOString(), t0, s);
  expect(phase(readShared(s), t0 + 6 * minute).kind).toBe('recheck');
  noteEnded(t0 + minute, s);
  expect(phase(readShared(s), t0 + minute).kind).toBe('ended');
  // Signing in again anywhere records a newer check.
  recordExpiry(new Date(t0 + 12 * minute).toISOString(), t0 + 2 * minute, s);
  expect(phase(readShared(s), t0 + 2 * minute).kind).toBe('active');
});

test('the countdown is announced at 60 and 10 seconds only', () => {
  expect(announcement(61_000)).toBe('');
  expect(announcement(60_000)).toBe('You will be signed out in 1 minute.');
  expect(announcement(11_000)).toBe('You will be signed out in 1 minute.');
  expect(announcement(10_000)).toBe('You will be signed out in 10 seconds.');
});

test('a broken stored value reads as unknown', () => {
  const s = fresh();
  s.setItem('sill.session', '{not json');
  expect(phase(readShared(s), t0).kind).toBe('unknown');
});

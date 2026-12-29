/// <reference types="bun" />
import { expect, setSystemTime, test } from 'bun:test';
import { FullStorage } from './storage-fakes';
import { announcement, CheckBackoff, countdown, noteActivity, noteEnded, noteSignedOut, noteStayed, noteWarningClosed, phase, readShared, recordExpiry, resetOwnSession, RETRY_MAX_MS, sessionState, WARN_MS, warningRemaining } from './session-expiry';
import { checkSessionExpiry } from './api';
import { clearAllDrafts, readDrafts, saveDraft } from './editor/draft-store';
import type { EntryFormValues } from './editor/form';

const form: EntryFormValues = {
  title: 'Saved',
  slug: 'saved',
  body: [],
  seo: { title: '', description: '', canonical: '', robots: '', og_image: '', ai_usage: { search: 'follow', ai_input: 'follow', ai_train: 'follow' } },
  translation_status: '',
  cover_media_id: null,
  comments_closed: false,
  excerpt: '',
  focus_keyword: '',
  fields: {},
};

function fresh(): Storage {
  resetOwnSession();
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

test('an expiry answer whose request began before a sign-out is ignored', async () => {
  const s = fresh();
  recordExpiry(new Date(t0 + 6 * minute).toISOString(), t0, s);
  const realFetch = globalThis.fetch;
  let respond: (response: Response) => void = () => {};
  globalThis.fetch = Object.assign(
    async () =>
      new Promise<Response>((resolve) => {
        respond = resolve;
      }),
    { preconnect: realFetch.preconnect },
  );
  try {
    setSystemTime(t0);
    const checking = checkSessionExpiry();
    noteSignedOut(t0 + 1000, s);
    setSystemTime(t0 + 2000);
    respond(Response.json({ data: { expires_at: new Date(t0 + 12 * minute).toISOString() } }));
    await checking;
    expect(phase(readShared(s), t0 + 2000).kind).toBe('ended');
  } finally {
    globalThis.fetch = realFetch;
    setSystemTime();
  }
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

test('an open warning stays mounted while a check is outstanding', () => {
  const s = fresh();
  recordExpiry(new Date(t0 + 6 * minute).toISOString(), t0, s);
  const at = t0 + 2 * minute;
  const warn = phase(readShared(s), at);
  expect(warningRemaining(warn, readShared(s), at, false)).toBe(4 * minute);
  // A request in another tab: the phase asks the server, the warning stays.
  noteActivity(at + 1000, s);
  const p = phase(readShared(s), at + 2000);
  expect(p.kind).toBe('recheck');
  expect(warningRemaining(p, readShared(s), at + 2000, true)).toBe(4 * minute - 2000);
  // A first-time check does not open a warning that may be wrong.
  expect(warningRemaining(p, readShared(s), at + 2000, false)).toBeNull();
  // The same expiry confirmed: back to the warning, no gap.
  recordExpiry(new Date(t0 + 6 * minute).toISOString(), at + 3000, s);
  expect(warningRemaining(phase(readShared(s), at + 3000), readShared(s), at + 3000, true)).toBe(4 * minute - 3000);
});

test('past the expiry time with the check failing, the warning shows 0:00', () => {
  const s = fresh();
  recordExpiry(new Date(t0 + 6 * minute).toISOString(), t0, s);
  const late = t0 + 7 * minute;
  expect(warningRemaining(phase(readShared(s), late), readShared(s), late, true)).toBe(0);
});

test('failed checks back off from 1 s, doubling to a minute, and reset on success', () => {
  const b = new CheckBackoff();
  expect(b.due(0)).toBe(true);
  b.failed(0);
  expect(b.due(999)).toBe(false);
  expect(b.due(1000)).toBe(true);
  b.failed(1000);
  expect(b.due(2999)).toBe(false);
  expect(b.due(3000)).toBe(true);
  let now = 3000;
  for (let i = 0; i < 10; i++) {
    b.failed(now);
    now += RETRY_MAX_MS;
  }
  b.failed(now);
  expect(b.due(now + RETRY_MAX_MS - 1)).toBe(false);
  expect(b.due(now + RETRY_MAX_MS)).toBe(true);
  b.succeeded();
  expect(b.due(0)).toBe(true);
});

test('with storage blocked or full, the tab still times its own session', () => {
  resetOwnSession();
  const full = new FullStorage();
  recordExpiry(new Date(t0 + 6 * minute).toISOString(), t0, full);
  expect(phase(readShared(full), t0).kind).toBe('active');
  expect(phase(readShared(full), t0 + minute).kind).toBe('warn');
  recordExpiry(new Date(t0 + 6 * minute).toISOString(), t0, null);
  expect(phase(readShared(null), t0 + minute).kind).toBe('warn');
});

test('a sign-out is told apart from an expiry', () => {
  const s = fresh();
  recordExpiry(new Date(t0 + 6 * minute).toISOString(), t0, s);
  noteEnded(t0 + minute, s);
  expect(readShared(s).signedOutAt).toBe(0);
  noteSignedOut(t0 + 2 * minute, s);
  expect(readShared(s).signedOutAt).toBe(t0 + 2 * minute);
  expect(phase(readShared(s), t0 + 2 * minute).kind).toBe('ended');
});

test('a chosen sign-out removes the user id from the stored session', () => {
  const s = fresh();
  recordExpiry(new Date(t0 + 6 * minute).toISOString(), t0, s, 'u1', undefined, 'imp1');
  expect(readShared(s).userId).toBe('u1');
  expect(readShared(s).impersonationId).toBe('imp1');
  noteSignedOut(t0 + minute, s);
  expect(readShared(s).userId).toBe('');
  expect(readShared(s).impersonationId).toBe('');
});

test('a sign-out seen after a 401 already ended this tab still clears the drafts kept since', () => {
  const s = fresh();
  recordExpiry(new Date(t0 + 6 * minute).toISOString(), t0, s);
  // Another tab signs out; before this tab's next tick, a request here gets a 401.
  noteSignedOut(t0 + minute, s);
  sessionState.end();
  expect(sessionState.get().signedOut).toBe(false);
  // The editor keeps its unsaved text in the browser for an ordinary expiry.
  saveDraft(s, 'u1', 'e1', 'p1-1', { base: form, values: { ...form, title: 'Unsaved' } }, t0 + minute);
  let clears = 0;
  const clear = () => {
    clears++;
    clearAllDrafts(s);
  };
  expect(sessionState.followSignOut(readShared(s), clear)).toBe(true);
  expect(sessionState.get()).toMatchObject({ ended: true, signedOut: true });
  expect(readDrafts(s, 'u1', 'e1', t0 + minute)).toEqual([]);
  // Once acted on, later ticks leave memory alone.
  expect(sessionState.followSignOut(readShared(s), clear)).toBe(true);
  expect(clears).toBe(1);
  sessionState.signedIn();
});

test('Stay on a session that cannot get more time warns once more in the last minute, then not again', () => {
  const s = fresh();
  const end = new Date(t0 + 4 * minute).toISOString();
  recordExpiry(end, t0, s);
  expect(phase(readShared(s), t0).kind).toBe('warn');
  let before = readShared(s);
  recordExpiry(end, t0 + 1000, s);
  expect(noteStayed(before, t0 + 1000, s)).toEqual({ endsAt: t0 + 4 * minute, fixed: true });
  expect(phase(readShared(s), t0 + 2 * minute).kind).toBe('active');
  expect(phase(readShared(s), t0 + 3 * minute).kind).toBe('warn');
  before = readShared(s);
  recordExpiry(end, t0 + 3 * minute, s);
  noteStayed(before, t0 + 3 * minute, s);
  expect(phase(readShared(s), t0 + 4 * minute - 1).kind).toBe('active');
  // The next session warns as usual.
  noteEnded(t0 + 4 * minute, s);
  recordExpiry(new Date(t0 + 9 * minute).toISOString(), t0 + 5 * minute, s);
  expect(phase(readShared(s), t0 + 5 * minute).kind).toBe('warn');
});

test('an idle time shorter than the warning period warns near its end once Stay was chosen', () => {
  const s = fresh();
  recordExpiry(new Date(t0 + 3 * minute).toISOString(), t0, s);
  const before = readShared(s);
  recordExpiry(new Date(t0 + 4 * minute).toISOString(), t0 + minute, s);
  expect(noteStayed(before, t0 + minute, s)).toEqual({ endsAt: t0 + 4 * minute, fixed: false });
  expect(phase(readShared(s), t0 + 2 * minute).kind).toBe('active');
  expect(phase(readShared(s), t0 + 3 * minute).kind).toBe('warn');
});

test('a failed Stay does not close the warning of a session renewed since it started', () => {
  const s = fresh();
  recordExpiry(new Date(t0 + 4 * minute).toISOString(), t0, s);
  const before = readShared(s);
  recordExpiry(new Date(t0 + 60 * minute).toISOString(), t0 + minute, s);
  setSystemTime(t0 + minute);
  try {
    noteWarningClosed(before);
    expect(readShared(s).warnAt).toBe(WARN_MS);
  } finally {
    setSystemTime();
  }
});

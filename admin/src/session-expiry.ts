export const WARN_MS = 5 * 60_000;
const LAST_WARN_MS = 60_000;
const KEY = 'sill.session';

// expiresAt: when the server said the session ends, as of checkedAt.
// activityAt: the last answered API request in any tab; the server counts it
// as activity, so the expiry above may be out of date.
// endedAt: when a tab found the session over or signed out.
// signedOutAt: when someone chose to sign out, which also ends it.
// userId: whose session it is, so a tab that slept through a sign-out and a
// sign-in sees that the browser is now someone else's. impersonationId tells
// two views as that same user apart.
// warnAt: how long before the expiry to warn; Stay lowers it when it could not
// buy more than that, or the warning would never close.
// fixed: Stay did not move the expiry, so nothing will.
export type SharedSession = {
  expiresAt: number;
  checkedAt: number;
  activityAt: number;
  endedAt: number;
  signedOutAt: number;
  userId: string;
  impersonationId: string;
  warnAt: number;
  fixed: boolean;
};

const empty: SharedSession = { expiresAt: 0, checkedAt: 0, activityAt: 0, endedAt: 0, signedOutAt: 0, userId: '', impersonationId: '', warnAt: WARN_MS, fixed: false };

// This tab's own copy. Storage may be blocked or full; the tab then still
// times its own session from what it saw, and merges in what other tabs wrote.
let own: SharedSession = { ...empty };

// For tests: forget what this tab saw.
export function resetOwnSession() {
  own = { ...empty };
}

function merge(a: SharedSession, b: SharedSession): SharedSession {
  const newer = a.checkedAt >= b.checkedAt ? a : b;
  return {
    ...newer,
    activityAt: Math.max(a.activityAt, b.activityAt),
    endedAt: Math.max(a.endedAt, b.endedAt),
    signedOutAt: Math.max(a.signedOutAt, b.signedOutAt),
  };
}

function store(): Storage | null {
  try {
    return globalThis.localStorage ?? null;
  } catch {
    return null;
  }
}

export function readShared(storage: Storage | null = store()): SharedSession {
  return merge(readStored(storage), own);
}

function readStored(storage: Storage | null): SharedSession {
  try {
    const raw: unknown = JSON.parse(storage?.getItem(KEY) ?? 'null');
    if (!raw || typeof raw !== 'object') return { ...empty };
    const num = (k: keyof SharedSession, missing = 0) => {
      const v: unknown = Reflect.get(raw, k);
      return typeof v === 'number' && Number.isFinite(v) ? v : missing;
    };
    const userId: unknown = Reflect.get(raw, 'userId');
    const impersonationId: unknown = Reflect.get(raw, 'impersonationId');
    return {
      expiresAt: num('expiresAt'),
      checkedAt: num('checkedAt'),
      activityAt: num('activityAt'),
      endedAt: num('endedAt'),
      signedOutAt: num('signedOutAt'),
      userId: typeof userId === 'string' ? userId : '',
      impersonationId: typeof impersonationId === 'string' ? impersonationId : '',
      warnAt: num('warnAt', WARN_MS),
      fixed: Reflect.get(raw, 'fixed') === true,
    };
  } catch {
    return { ...empty };
  }
}

function update(change: Partial<SharedSession>, storage: Storage | null = store()) {
  own = { ...readShared(storage), ...change };
  try {
    storage?.setItem(KEY, JSON.stringify(own));
  } catch {
    // Storage full or blocked: this tab keeps its own copy and warns on it.
  }
}

export function recordExpiry(expiresAt: string, now = Date.now(), storage = store(), userId?: string, requestStartedAt = now, impersonationId = '') {
  const at = Date.parse(expiresAt);
  if (!Number.isFinite(at)) return;
  const before = readShared(storage);
  // The answer belongs to the session that made the request, not one that
  // began after that session ended.
  if (before.endedAt > requestStartedAt) return;
  // Another session, or more time than the warning needs: warn as usual again.
  const usual = before.endedAt > before.checkedAt || at - now > WARN_MS;
  update({ expiresAt: at, checkedAt: now, ...(userId && { userId, impersonationId }), ...(usual && { warnAt: WARN_MS, fixed: false }) }, storage);
}

// Called when Stay was answered, with the state from before it. When less than
// the warning period is left all the same, the warning closes and comes back
// once near the end. Returns that end, or null when Stay bought the usual time.
export function noteStayed(before: SharedSession, now = Date.now(), storage = store()): { endsAt: number; fixed: boolean } | null {
  const { expiresAt } = readShared(storage);
  const left = expiresAt - now;
  if (left > WARN_MS) return null;
  const fixed = expiresAt === before.expiresAt;
  let warnAt = LAST_WARN_MS;
  if (left <= LAST_WARN_MS) warnAt = fixed ? 0 : left / 2;
  update({ warnAt, fixed }, storage);
  return { endsAt: expiresAt, fixed };
}

// A warning the person chose to close does not depend on Stay reaching the
// server: without an answer it behaves like a session that gained no time. A
// session renewed or replaced since then keeps its own warning time.
export function noteWarningClosed(before: SharedSession, now = Date.now(), storage = store()) {
  const current = readShared(storage);
  if (current.expiresAt !== before.expiresAt || current.userId !== before.userId) return;
  update({ warnAt: current.expiresAt - now > LAST_WARN_MS ? LAST_WARN_MS : 0 }, storage);
}

export function noteActivity(now = Date.now(), storage = store()) {
  update({ activityAt: now }, storage);
}

export function noteEnded(now = Date.now(), storage = store()) {
  update({ endedAt: now }, storage);
}

// A chosen sign-out, here or in another tab.
export function noteSignedOut(now = Date.now(), storage = store()) {
  update({ endedAt: now, signedOutAt: now, userId: '', impersonationId: '' }, storage);
}

export type Phase =
  | { kind: 'unknown' }
  | { kind: 'active' }
  // Ask the server again: a request since the last check moved the expiry, or
  // the time is up and only the server knows whether another tab kept it.
  | { kind: 'recheck' }
  | { kind: 'warn'; remainingMs: number }
  | { kind: 'ended' };

export function phase(s: SharedSession, now: number): Phase {
  if (s.endedAt > s.checkedAt) return { kind: 'ended' };
  if (s.expiresAt === 0) return { kind: 'unknown' };
  if (now < s.expiresAt - s.warnAt) return { kind: 'active' };
  if (s.activityAt > s.checkedAt || now >= s.expiresAt) return { kind: 'recheck' };
  return { kind: 'warn', remainingMs: s.expiresAt - now };
}

// What the warning dialog shows. A check under way (activity moved the
// expiry, or the time is up) keeps an open warning on screen, counting down
// from the last known expiry, until the server's answer moves the expiry out
// of the warning window; a dialog that closed and reopened would lose focus
// and repeat its announcement.
export function warningRemaining(p: Phase, s: SharedSession, now: number, showing: boolean): number | null {
  if (p.kind === 'warn') return p.remainingMs;
  if (p.kind === 'recheck' && showing) return Math.max(0, s.expiresAt - now);
  return null;
}

export const RETRY_FIRST_MS = 1000;
export const RETRY_MAX_MS = 60_000;

// Spaces out the expiry checks that fail: 1 s, then doubling to a minute,
// instead of one request per tick in every tab.
export class CheckBackoff {
  private delay = 0;
  private notBefore = 0;
  due(now: number): boolean {
    return now >= this.notBefore;
  }
  failed(now: number) {
    this.delay = this.delay === 0 ? RETRY_FIRST_MS : Math.min(this.delay * 2, RETRY_MAX_MS);
    this.notBefore = now + this.delay;
  }
  succeeded() {
    this.delay = 0;
    this.notBefore = 0;
  }
}

export function countdown(ms: number): string {
  const secs = Math.max(0, Math.ceil(ms / 1000));
  return `${Math.floor(secs / 60)}:${String(secs % 60).padStart(2, '0')}`;
}

// Screen readers hear the countdown only at these marks, not every second.
export function announcement(remainingMs: number): string {
  const secs = Math.ceil(remainingMs / 1000);
  if (secs <= 10) return 'You will be signed out in 10 seconds.';
  if (secs <= 60) return 'You will be signed out in 1 minute.';
  return '';
}

// Whether this tab is signed out. page counts the users this tab has shown:
// the shell remounts its page when it moves, so nothing one user typed is left
// for the next. signedOut: the session ended because someone signed out, so
// the browser keeps nothing of this tab's unsaved text. savesStopped holds back
// every entry save while the browser may already be another user.
type State = { ended: boolean; signedOut: boolean; page: number; savesStopped: boolean };
let state: State = { ended: false, signedOut: false, page: 0, savesStopped: false };
const listeners = new Set<() => void>();
function set(next: State) {
  state = next;
  for (const l of listeners) l();
}

export const sessionState = {
  get: (): State => state,
  subscribe(listener: () => void) {
    listeners.add(listener);
    return () => void listeners.delete(listener);
  },
  end(signedOut = false) {
    if (state.ended) return;
    if (signedOut) noteSignedOut();
    else noteEnded();
    set({ ...state, ended: true, signedOut, savesStopped: true });
  },
  // Another user's session is already in the browser: nothing this page was
  // about to save may go out under it, even before its own user answer arrives.
  stopSaves() {
    if (!state.savesStopped) set({ ...state, savesStopped: true });
  },
  // Acts once on a sign-out the shared state records: clears the kept drafts
  // and marks this tab signed out, also when a 401 already ended it as an
  // expiry before the sign-out marker arrived. True while that sign-out holds.
  followSignOut(shared: SharedSession, clearDrafts: () => void): boolean {
    if (shared.signedOutAt <= shared.checkedAt) return false;
    if (state.signedOut) return true;
    clearDrafts();
    if (state.ended) set({ ...state, signedOut: true });
    else sessionState.end(true);
    return true;
  },
  // The same user is signed in again: the page goes on where it was.
  signedIn() {
    if (state.ended || state.savesStopped) set({ ...state, ended: false, signedOut: false, savesStopped: false });
  },
  // Someone else is signed in now. A page that never saw the session end
  // first gets to keep its text for the user who typed it.
  userChanged(signedOut: boolean) {
    if (!state.ended) set({ ...state, ended: true, signedOut, savesStopped: true });
    set({ ended: false, signedOut: false, page: state.page + 1, savesStopped: false });
  },
};

// Who the page in this tab was opened for, as X-CMS-User names them (see
// typistOf). Another tab can change the session under an open page, so this
// changes only when the page itself ends or starts over. Each page has an
// object of its own: a write that finds another one when its answer arrives
// belongs to a page that is gone. A page that stays through a sign-out in
// another tab holds the answers until its user is back. changing: this tab
// started or ended a view as another user, and that user's page is not open yet.
export type PageOwner = { readonly typist: string | undefined; readonly changing?: true; held?: Promise<void> | undefined };
let release = () => {};
let owner: PageOwner = { typist: undefined };

export const pageOwner = {
  get: (): PageOwner => owner,
  open(typist: string) {
    if (owner.typist !== typist) owner = { typist };
  },
  leave() {
    owner = { typist: undefined };
  },
  change() {
    owner = { typist: undefined, changing: true };
  },
  hold() {
    owner.held ??= new Promise((resolve) => {
      release = resolve;
    });
  },
  release() {
    owner.held = undefined;
    release();
  },
};

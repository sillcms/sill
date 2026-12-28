import type { Entry, EntryInput } from './entries';
import { saveEntry, StaleVersionError } from './entry-save';
import { sessionState } from './session-expiry';

export type SaverOptions<T> = {
  id: string;
  version: number | undefined;
  // Whoever opened the editor (see typistOf), fixed for its life: a save after
  // someone else signed in still names the user who typed it.
  typist: string | undefined;
  // Reads what to send when the save starts, not when it was asked for, so a
  // queued save carries the latest edits. Null sends nothing.
  read: (autosave: boolean) => { input: EntryInput; sent: T } | null;
  onSaved: (saved: Entry, autosave: boolean, sent: T) => void;
  onError: (err: unknown, autosave: boolean) => void;
  // Fixes what the server refused, so the save goes once more; false when it can't.
  repair?: (err: unknown, sent: T) => boolean;
  onBusy: (busy: boolean) => void;
};

// What a save came to. ok is false when the PUT failed (error holds why) and
// when nothing was sent: the saver or the session had stopped saves, or read gave nothing to send.
export type SaveResult = { ok: true; saved: Entry } | { ok: false; error?: unknown };

export type EntrySaver = {
  // Resolves when this save, or the queued save it joined, has finished. It
  // never rejects; a caller that must not go on after a failed write checks ok.
  save: (autosave: boolean) => Promise<SaveResult>;
  // The version the next save sends as If-Match.
  version: number | undefined;
  // Drops a queued save and sends nothing more.
  stop: () => void;
};

// One PUT at a time: two in flight would both send the same If-Match, and the
// second answer would be a conflict or older text overwriting newer. Saves
// asked for while one runs collapse into one queued save, which goes with the
// version the running save returns. An explicit save outranks an autosave, so
// a queued Ctrl+S still writes a revision.
export function createEntrySaver<T>(opts: SaverOptions<T>): EntrySaver {
  let running: Promise<SaveResult> | null = null;
  let queued: { autosave: boolean; done: Promise<SaveResult> } | null = null;
  let stopped = false;
  let busy = false;
  const setBusy = (b: boolean) => {
    if (b !== busy) opts.onBusy((busy = b));
  };

  async function send(autosave: boolean, again = false): Promise<SaveResult> {
    if (stopped || sessionState.get().savesStopped) return { ok: false };
    const next = opts.read(autosave);
    if (!next) return { ok: false };
    try {
      const saved = await saveEntry(opts.id, next.input, { version: saver.version, autosave, typist: opts.typist });
      saver.version = saved.version;
      opts.onSaved(saved, autosave, next.sent);
      return { ok: true, saved };
    } catch (err) {
      if (!again && opts.repair?.(err, next.sent)) return send(autosave, true);
      if (err instanceof StaleVersionError) stopped = true;
      opts.onError(err, autosave);
      return { ok: false, error: err };
    }
  }

  function start(autosave: boolean): Promise<SaveResult> {
    setBusy(true);
    const run = send(autosave).finally(() => {
      running = null;
      if (!queued) setBusy(false);
    });
    running = run;
    return run;
  }

  const saver: EntrySaver = {
    version: opts.version,
    save(autosave) {
      if (queued) {
        queued.autosave &&= autosave;
        return queued.done;
      }
      if (!running) return start(autosave);
      const slot: { autosave: boolean; done: Promise<SaveResult> } = { autosave, done: Promise.resolve({ ok: false }) };
      slot.done = running.then(() => {
        queued = null;
        return start(slot.autosave);
      });
      queued = slot;
      return slot.done;
    },
    stop() {
      stopped = true;
    },
  };
  return saver;
}

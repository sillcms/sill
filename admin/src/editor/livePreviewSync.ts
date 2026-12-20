// The two small state machines behind the live preview pane, kept apart from
// React so their timing can be tested without a browser.

// Sends one request at a time. Edits that arrive while one is in flight replace
// each other, and only the newest goes out when it finishes, so the server sees
// the sends in order and the last one is always the latest edit. Each send
// carries a revision that only grows.
export function createSender<T, R>(opts: {
  send: (input: T, revision: number) => Promise<R>;
  onStart: () => void;
  onSuccess: (result: R, input: T) => void;
  onError: (error: unknown, input: T) => void;
  // Starts above any revision an earlier pane of the same entry used.
  firstRevision?: number;
}) {
  let revision = opts.firstRevision ?? Date.now();
  let inFlight = false;
  let pending: { input: T } | null = null;
  let disposed = false;

  const run = async (input: T) => {
    inFlight = true;
    opts.onStart();
    try {
      const result = await opts.send(input, ++revision);
      if (!disposed) opts.onSuccess(result, input);
    } catch (error) {
      if (!disposed) opts.onError(error, input);
    }
    inFlight = false;
    const next = pending;
    pending = null;
    if (next && !disposed) void run(next.input);
  };

  return {
    submit(input: T) {
      if (inFlight) pending = { input };
      else void run(input);
    },
    dispose() {
      disposed = true;
      pending = null;
    },
  };
}

type Timers = {
  set: (fn: () => void, ms: number) => number;
  clear: (id: number) => void;
};

const realTimers: Timers = {
  set: (fn, ms) => window.setTimeout(fn, ms),
  clear: (id) => window.clearTimeout(id),
};

// Asks the frame to reload and waits for it to say it will. The frame's script
// may not be listening yet, or may not exist at all on an error page, so the
// request repeats until acknowledged; after maxTries it reloads the frame
// itself by assigning its address again, which also recovers a failed load.
export function createReloader(opts: { post: () => void; hardReload: () => void; retryMs: number; maxTries: number; timers?: Timers }) {
  const timers = opts.timers ?? realTimers;
  let timer: number | null = null;
  let active = false;
  let tries = 0;

  const attempt = () => {
    timer = null;
    if (tries >= opts.maxTries) {
      active = false;
      opts.hardReload();
      return;
    }
    tries++;
    opts.post();
    timer = timers.set(attempt, opts.retryMs);
  };

  const stop = () => {
    if (timer !== null) timers.clear(timer);
    timer = null;
    active = false;
  };

  return {
    request() {
      if (active) return;
      active = true;
      tries = 0;
      attempt();
    },
    ack: stop,
    cancel: stop,
  };
}

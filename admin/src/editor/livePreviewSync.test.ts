/// <reference types="bun" />
import { describe, expect, test } from 'bun:test';
import { createReloader, createSender } from './livePreviewSync';

function deferred<T>() {
  let resolve!: (v: T) => void;
  const promise = new Promise<T>((r) => {
    resolve = r;
  });
  return { promise, resolve };
}

describe('createSender', () => {
  test('sends one request at a time and sends only the newest edit made meanwhile, with growing revisions', async () => {
    const calls: { input: string; revision: number }[] = [];
    const gates: ReturnType<typeof deferred<string>>[] = [];
    const done: string[] = [];
    const sender = createSender<string, string>({
      send: (input, revision) => {
        calls.push({ input, revision });
        const gate = deferred<string>();
        gates.push(gate);
        return gate.promise;
      },
      onStart: () => {},
      onSuccess: (_result, input) => done.push(input),
      onError: () => {},
      firstRevision: 10,
    });
    sender.submit('a');
    sender.submit('b');
    sender.submit('c');
    expect(calls).toEqual([{ input: 'a', revision: 11 }]);
    // The slow first request finishes; only then does the newest go out.
    gates[0]?.resolve('ok');
    await Promise.resolve();
    await Promise.resolve();
    expect(calls).toEqual([
      { input: 'a', revision: 11 },
      { input: 'c', revision: 12 },
    ]);
    gates[1]?.resolve('ok');
    await Promise.resolve();
    await Promise.resolve();
    expect(done).toEqual(['a', 'c']);
  });

  test('a failed send does not stop the next edit', async () => {
    const errors: unknown[] = [];
    let n = 0;
    const sender = createSender<string, string>({
      send: async () => {
        if (n++ === 0) throw new Error('boom');
        return 'ok';
      },
      onStart: () => {},
      onSuccess: () => {},
      onError: (e) => errors.push(e),
    });
    sender.submit('a');
    await new Promise((r) => setTimeout(r, 0));
    sender.submit('b');
    await new Promise((r) => setTimeout(r, 0));
    expect(errors).toHaveLength(1);
    expect(n).toBe(2);
  });
});

function fakeTimers() {
  const queue: (() => void)[] = [];
  return {
    timers: {
      set: (fn: () => void) => {
        queue.push(fn);
        return queue.length;
      },
      clear: () => {
        queue.length = 0;
      },
    },
    tick: () => queue.shift()?.(),
    pending: () => queue.length,
  };
}

describe('createReloader', () => {
  test('stops asking once the frame acknowledges', () => {
    const t = fakeTimers();
    let posts = 0;
    let hard = 0;
    const r = createReloader({ post: () => posts++, hardReload: () => hard++, retryMs: 1, maxTries: 3, timers: t.timers });
    r.request();
    t.tick(); // frame did not hear the first one
    r.ack();
    expect(posts).toBe(2);
    expect(t.pending()).toBe(0);
    expect(hard).toBe(0);
  });

  test('a frame that never answers is reloaded by the pane after the last try', () => {
    const t = fakeTimers();
    let posts = 0;
    let hard = 0;
    const r = createReloader({ post: () => posts++, hardReload: () => hard++, retryMs: 1, maxTries: 3, timers: t.timers });
    r.request();
    r.request(); // a second request while one is running changes nothing
    t.tick();
    t.tick();
    t.tick();
    expect(posts).toBe(3);
    expect(hard).toBe(1);
    // The next request starts afresh.
    r.request();
    expect(posts).toBe(4);
  });
});

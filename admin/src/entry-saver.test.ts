/// <reference types="bun" />
import { afterEach, describe, expect, test } from 'bun:test';
import type { EntryInput } from './entries';
import { createEntrySaver } from './entry-saver';
import { StaleVersionError } from './entry-save';
import { sessionState } from './session-expiry';
import { mustAt } from './test-utils';

type Pending = { url: string; ifMatch: string | null; typist: string | null; title: string; respond: (status: number, body: unknown) => void };

const realFetch = globalThis.fetch;
afterEach(() => {
  globalThis.fetch = realFetch;
  sessionState.signedIn();
});

// A fetch whose answers the test sends, in any order it likes.
function manualFetch() {
  const requests: Pending[] = [];
  let open = 0;
  let maxOpen = 0;
  const answer = (input: Parameters<typeof fetch>[0], init?: RequestInit) =>
    new Promise<Response>((resolve) => {
      open++;
      maxOpen = Math.max(maxOpen, open);
      const headers = new Headers(init?.headers);
      requests.push({
        url: String(input),
        ifMatch: headers.get('If-Match'),
        typist: headers.get('X-CMS-User'),
        title: JSON.parse(String(init?.body)).title,
        respond: (status, body) => {
          open--;
          resolve(new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } }));
        },
      });
    });
  globalThis.fetch = Object.assign(answer, { preconnect: realFetch.preconnect });
  return { requests, maxOpen: () => maxOpen };
}

const tick = () => new Promise((r) => setTimeout(r, 0));
const input = (title: string): EntryInput => ({ type: 'post', lang: 'en', slug: 'hello', title, body: [], seo: {} });
const entry = (title: string, version: number) => ({ data: { id: 'e1', ...input(title), version } });

function setup() {
  let title = 'one';
  const saved: { title: string; autosave: boolean; sent: string }[] = [];
  const errors: unknown[] = [];
  const busy: boolean[] = [];
  const saver = createEntrySaver<string>({
    id: 'e1',
    version: 1,
    typist: 'u1',
    read: () => ({ input: input(title), sent: title }),
    onSaved: (s, autosave, sent) => saved.push({ title: s.title, autosave, sent }),
    onError: (err) => errors.push(err),
    onBusy: (b) => busy.push(b),
  });
  return { saver, saved, errors, busy, edit: (t: string) => (title = t) };
}

describe('createEntrySaver', () => {
  test('an unmount flush during a save waits for it and sends the newest text with the new version', async () => {
    const net = manualFetch();
    const { saver, saved, edit } = setup();

    const first = saver.save(true);
    await tick();
    edit('two');
    const flush = saver.save(true);
    await tick();
    expect(net.requests).toHaveLength(1);

    mustAt(net.requests, 0).respond(200, entry('one', 2));
    await first;
    await tick();
    expect(net.requests).toHaveLength(2);
    expect(mustAt(net.requests, 1).ifMatch).toBe('"2"');
    expect(mustAt(net.requests, 1).title).toBe('two');

    mustAt(net.requests, 1).respond(200, entry('two', 3));
    await flush;
    expect(saved.map((s) => s.sent)).toEqual(['one', 'two']);
    expect(saver.version).toBe(3);
    expect(net.maxOpen()).toBe(1);
  });

  test('saves asked for during a save collapse into one, and an explicit save wins', async () => {
    const net = manualFetch();
    const { saver, saved, busy, edit } = setup();

    void saver.save(true);
    await tick();
    edit('two');
    const a = saver.save(true);
    const b = saver.save(false);
    edit('three');
    const c = saver.save(false);
    expect(a).toBe(b);
    expect(b).toBe(c);

    mustAt(net.requests, 0).respond(200, entry('one', 2));
    await tick();
    expect(net.requests).toHaveLength(2);
    expect(mustAt(net.requests, 1).url).toBe('/api/v1/admin/entries/e1');
    expect(mustAt(net.requests, 1).title).toBe('three');
    expect(busy).toEqual([true]);

    mustAt(net.requests, 1).respond(200, entry('three', 3));
    await c;
    expect(saved.map((s) => s.autosave)).toEqual([true, false]);
    expect(busy.at(-1)).toBe(false);
    expect(net.maxOpen()).toBe(1);
  });

  test('a save that answers late cannot be overtaken by a later one', async () => {
    const net = manualFetch();
    const { saver, saved, edit } = setup();

    void saver.save(false);
    edit('two');
    void saver.save(false);
    await tick();
    // Only the first is on the wire; the second waits for its answer.
    expect(net.requests.map((r) => r.title)).toEqual(['one']);
    mustAt(net.requests, 0).respond(200, entry('one', 2));
    await tick();
    mustAt(net.requests, 1).respond(200, entry('two', 3));
    await tick();
    expect(saved.map((s) => s.sent)).toEqual(['one', 'two']);
    expect(net.requests.map((r) => r.ifMatch)).toEqual(['"1"', '"2"']);
  });

  test('a save asked for after the session ended sends nothing', async () => {
    const net = manualFetch();
    const { saver } = setup();

    sessionState.end();
    const done = saver.save(true);
    await tick();
    if (net.requests[0]) net.requests[0].respond(200, entry('one', 2));
    await done;
    expect(net.requests).toHaveLength(0);
  });

  test('a conflict drops the queued save and sends nothing more', async () => {
    const net = manualFetch();
    const { saver, errors } = setup();

    void saver.save(true);
    await tick();
    const queued = saver.save(false);
    mustAt(net.requests, 0).respond(409, { status: 409, code: 'stale_version', detail: 'stale', current_version: 5 });
    await queued;
    await saver.save(true);
    expect(net.requests).toHaveLength(1);
    expect(errors[0]).toBeInstanceOf(StaleVersionError);
  });

  test('every save names the user who opened the editor, and one refused as another user can go again', async () => {
    const net = manualFetch();
    const { saver, errors, saved } = setup();

    const refused = saver.save(true);
    await tick();
    expect(mustAt(net.requests, 0).typist).toBe('u1');
    mustAt(net.requests, 0).respond(409, { status: 409, code: 'user_changed', detail: 'This was typed as another user, so it was not saved.' });
    expect((await refused).ok).toBe(false);
    expect(errors).toHaveLength(1);

    // The same user is back: the text is still there and saves under their name.
    const again = saver.save(false);
    await tick();
    expect(mustAt(net.requests, 1).typist).toBe('u1');
    mustAt(net.requests, 1).respond(200, entry('one', 2));
    expect((await again).ok).toBe(true);
    expect(saved).toHaveLength(1);
  });

  test('a failed save does not block the next one', async () => {
    const net = manualFetch();
    const { saver, errors, saved } = setup();

    const first = saver.save(true);
    await tick();
    mustAt(net.requests, 0).respond(500, { status: 500, detail: 'boom' });
    await first;
    const second = saver.save(false);
    await tick();
    mustAt(net.requests, 1).respond(200, entry('one', 2));
    await second;
    expect(errors).toHaveLength(1);
    expect(saved).toHaveLength(1);
    expect(mustAt(net.requests, 1).ifMatch).toBe('"1"');
  });

  // #278 review: Publish and Preview flush first and must stop when the PUT
  // failed, so the result has to say so.
  test('a save the server refuses resolves with ok false and the error', async () => {
    const net = manualFetch();
    const { saver } = setup();

    const done = saver.save(true);
    await tick();
    mustAt(net.requests, 0).respond(409, { status: 409, detail: 'slug is taken', errors: [{ field: 'slug', message: 'taken' }] });
    const result = await done;
    expect(result.ok).toBe(false);
    expect(result.ok ? undefined : result.error).toBeInstanceOf(Error);
  });

  test('a save queued behind a stale one resolves with ok false', async () => {
    const net = manualFetch();
    const { saver } = setup();

    void saver.save(true);
    await tick();
    const queued = saver.save(true);
    mustAt(net.requests, 0).respond(409, { status: 409, code: 'stale_version', detail: 'stale', current_version: 5 });
    expect((await queued).ok).toBe(false);
  });

  test('a save that lands resolves with ok true and the saved entry', async () => {
    const net = manualFetch();
    const { saver } = setup();

    const done = saver.save(true);
    await tick();
    mustAt(net.requests, 0).respond(200, entry('one', 2));
    const result = await done;
    expect(result.ok && result.saved.version).toBe(2);
  });
});

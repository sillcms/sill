/// <reference types="bun" />
import '../test-dom';
import { afterEach, beforeEach, expect, test } from 'bun:test';
import { Dialog as BaseDialog } from '@base-ui/react/dialog';
import { act } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import type { EntryInput } from '../entries';
import { installEditorKeys } from './focus-mode';
import type { PopoverAnchor } from '../ui/Overlay';
import { LivePreview, type PageTyping } from './LivePreview';
import type { Json } from './sections';
import { panelOpenChange } from './SidePanel';

// The pane driven end to end on a controlled clock: a fake API that keeps the
// draft the way the server does (newest revision wins, 30 minutes after the
// last send), and a fake frame that shows whatever the API serves when it loads.

const TTL_MS = 30 * 60_000;
const MINUTE = 60_000;
const isReload = (message: unknown) => typeof message === 'object' && message !== null && 'type' in message && message.type === 'reload';

const realSetTimeout = globalThis.setTimeout;
const realFetch = globalThis.fetch;
const saved = {
  setTimeout: window.setTimeout,
  clearTimeout: window.clearTimeout,
  setInterval: window.setInterval,
  clearInterval: window.clearInterval,
};

// Bun's timer types do not match the DOM's, so the stubs are defined rather
// than assigned.
function stubWindow(fns: Record<string, unknown>) {
  for (const [name, value] of Object.entries(fns)) {
    Object.defineProperty(window, name, { configurable: true, writable: true, value });
  }
}

type Timer = { at: number; fn: () => void; every: number | null };
let now = 0;
let timers = new Map<number, Timer>();
let nextTimer = 1;

function addTimer(handler: TimerHandler, ms: number | undefined, every: boolean): number {
  const id = nextTimer++;
  const delay = Math.max(0, ms ?? 0);
  const fn = () => {
    if (typeof handler === 'function') handler();
  };
  timers.set(id, { at: now + delay, fn, every: every ? Math.max(1, delay) : null });
  return id;
}

async function flush() {
  for (let i = 0; i < 6; i++) await new Promise((resolve) => realSetTimeout(resolve, 0));
}

// Moves the clock forward, firing every timer that falls due on the way.
async function advance(ms: number) {
  const target = now + ms;
  for (;;) {
    let dueId = -1;
    let due: Timer | undefined;
    for (const [id, t] of timers) {
      if (t.at <= target && (!due || t.at < due.at)) {
        dueId = id;
        due = t;
      }
    }
    if (!due) break;
    now = due.at;
    if (due.every === null) timers.delete(dueId);
    else due.at += due.every;
    const run = due.fn;
    await act(async () => {
      run();
      await flush();
    });
  }
  now = target;
}

// The API: newest revision wins; each accepted send renews the draft.
type Server = {
  title: string | null;
  revision: number;
  expires: number;
  hold: Promise<void> | null;
  sends: string[];
  // Titles the server refuses as too large.
  tooLarge: Set<string>;
  url: string;
};
let server: Server;

function served(): string | null {
  return server.title !== null && now < server.expires ? server.title : null;
}

// The frame: a document shows what the API served when it loaded. A good
// document listens for reload requests; an error page has no script.
type Frame = { shown: string | null; listening: boolean; posts: number; hardReloads: number; nextLoadFails: boolean; messages: unknown[]; targets: unknown[]; src: string };
let frame: Frame;
let host: HTMLDivElement;
let root: Root;

function iframe(): HTMLIFrameElement {
  const el = host.querySelector('iframe');
  if (!el) throw new Error('no preview frame');
  return el;
}

// The frame finishes loading a document. Called from inside a running act
// when the pane itself made the frame load.
function loaded(shown: string | null) {
  const fails = frame.nextLoadFails;
  frame.nextLoadFails = false;
  frame.shown = fails ? 'error page' : shown;
  frame.listening = !fails;
  iframe().dispatchEvent(new Event('load'));
}

async function load(shown: string | null = served()) {
  await act(async () => {
    loaded(shown);
    await flush();
  });
}

function wireFrame() {
  const el = iframe();
  const fakeWindow = {
    postMessage(message: unknown, target?: unknown) {
      frame.posts++;
      frame.targets.push(target);
      if (!isReload(message)) frame.messages.push(message);
      if (!frame.listening || !isReload(message)) return;
      // Messages arrive later, never during the postMessage call.
      queueMicrotask(() => {
        const ack = new MessageEvent('message', { data: { sill: 'live-edit', v: 1, token: token(), type: 'reload-ack' }, origin: 'null' });
        Object.defineProperty(ack, 'source', { value: fakeWindow });
        window.dispatchEvent(ack);
        loaded(served());
      });
    },
  };
  Object.defineProperty(el, 'contentWindow', { configurable: true, get: () => fakeWindow });
  const setAttribute = el.setAttribute.bind(el);
  el.setAttribute = (name: string, value: string) => {
    if (name === 'src') {
      frame.hardReloads++;
      frame.src = value;
      queueMicrotask(() => loaded(served()));
      return;
    }
    setAttribute(name, value);
  };
}

const draft = (title: string): EntryInput => ({ type: 'page', slug: 'about', lang: 'en', title });

const NO_TYPING: PageTyping = { allowed: false, read: () => null, write: () => null };
async function render(read: () => EntryInput | null, changes: number, edit: { editable: boolean; onLiveEdit: (c: unknown, anchor: PopoverAnchor | null) => boolean; selected?: string; body?: Json[]; typing?: PageTyping } = { editable: false, onLiveEdit: () => false }) {
  await act(async () => {
    root.render(<LivePreview entryId="e1" read={read} changes={changes} onClose={() => {}} editable={edit.editable} onLiveEdit={edit.onLiveEdit} selected={edit.selected ?? null} onSelect={() => {}} onDrawn={() => {}} body={edit.body ?? []} typing={edit.typing ?? NO_TYPING} />);
    await flush();
  });
}

beforeEach(() => {
  now = 0;
  timers = new Map();
  nextTimer = 1;
  const clear = (id?: number) => void (id !== undefined && timers.delete(id));
  stubWindow({
    setTimeout: (handler: TimerHandler, ms?: number) => addTimer(handler, ms, false),
    setInterval: (handler: TimerHandler, ms?: number) => addTimer(handler, ms, true),
    clearTimeout: clear,
    clearInterval: clear,
  });
  server = { title: null, revision: Number.NEGATIVE_INFINITY, expires: 0, hold: null, sends: [], tooLarge: new Set(), url: 'about:blank#lp_x' };
  frame = { shown: null, listening: false, posts: 0, hardReloads: 0, nextLoadFails: false, messages: [], targets: [], src: '' };
  globalThis.fetch = Object.assign(
    async (_input: RequestInfo | URL, init?: RequestInit) => {
      const body: { title: string } = JSON.parse(String(init?.body));
      const revision = Number(new Headers(init?.headers).get('X-Live-Preview-Revision'));
      server.sends.push(body.title);
      if (server.hold) await server.hold;
      if (server.tooLarge.has(body.title)) {
        return Response.json({ status: 413, detail: 'The draft is too large to preview.' }, { status: 413 });
      }
      if (revision >= server.revision) {
        server.title = body.title;
        server.revision = revision;
        server.expires = now + TTL_MS;
      }
      return Response.json({ data: { token: 'lp_x', url: server.url, expires_at: '2026-12-20T10:00:00Z' } });
    },
    { preconnect: realFetch.preconnect },
  );
  host = document.createElement('div');
  document.body.append(host);
  root = createRoot(host);
});

afterEach(async () => {
  await act(async () => root.unmount());
  host.remove();
  stubWindow(saved);
  globalThis.fetch = realFetch;
});

// Opens the pane on draft v1 and lets the frame load it.
async function openOnV1() {
  await render(() => draft('v1'), 0);
  wireFrame();
  await load();
  expect(frame.shown).toBe('v1');
}

test('keepalive keeps the latest edit visible past the draft lifetime, read through the current reader', async () => {
  await openOnV1();
  await render(() => draft('v2'), 1);
  await advance(1000);
  expect(frame.shown).toBe('v2');
  // Nothing more is typed for longer than the server keeps a draft.
  await advance(TTL_MS + 5 * MINUTE);
  expect(served()).toBe('v2');
  expect(frame.shown).toBe('v2');
});

test('keepalive while the form has an error renews the newest submitted draft, not an older one', async () => {
  await openOnV1();
  // v2 goes out and is slow to answer.
  let release = () => {};
  server.hold = new Promise<void>((resolve) => {
    release = resolve;
  });
  await render(() => draft('v2'), 1);
  await advance(1000);
  expect(server.sends).toEqual(['v1', 'v2']);
  // The form turns invalid while v2 is in flight, and the keepalive comes due.
  await render(() => null, 2);
  await advance(5 * MINUTE);
  server.hold = null;
  await act(async () => {
    release();
    await flush();
  });
  await advance(20_000);
  expect(server.sends.slice(2)).not.toContain('v1');
  expect(served()).toBe('v2');
  expect(frame.shown).toBe('v2');
});

test('keepalive while the form has an error renews the last accepted draft, not one the server rejected', async () => {
  await openOnV1();
  // v2 is too large, and the server refuses it.
  server.tooLarge.add('v2');
  await render(() => draft('v2'), 1);
  await advance(1000);
  expect(server.sends).toEqual(['v1', 'v2']);
  expect(host.textContent).toContain('Not updated');
  // The form turns invalid, and nothing more is typed for longer than the
  // server keeps a draft.
  await render(() => null, 2);
  await advance(TTL_MS + 5 * MINUTE);
  expect(server.sends.slice(2)).not.toContain('v2');
  expect(served()).toBe('v1');
  expect(frame.shown).toBe('v1');
});

test('a rejection does not displace a newer draft waiting behind it', async () => {
  await openOnV1();
  // v2 goes out, is slow to answer, and will be refused; v3 waits behind it.
  let release = () => {};
  server.hold = new Promise<void>((resolve) => {
    release = resolve;
  });
  server.tooLarge.add('v2');
  await render(() => draft('v2'), 1);
  await advance(1000);
  await render(() => draft('v3'), 2);
  await advance(1000);
  await render(() => null, 3);
  server.hold = null;
  await act(async () => {
    release();
    await flush();
  });
  await advance(TTL_MS + 5 * MINUTE);
  expect(server.sends.slice(3)).not.toContain('v1');
  expect(served()).toBe('v3');
  expect(frame.shown).toBe('v3');
});

test('an invalid form pauses the preview with the reason, and a valid form resumes it', async () => {
  await render(() => null, 0);
  await advance(1000);
  expect(host.textContent).toContain('Preview paused: fix invalid fields.');
  expect(host.textContent).not.toContain('Drawing the preview');

  await render(() => draft('v1'), 1);
  await advance(1000);
  expect(host.textContent).not.toContain('Preview paused');
  expect(server.sends).toEqual(['v1']);
});

test('an invalid edit says the frame shows the last valid draft', async () => {
  await openOnV1();
  await render(() => null, 1);
  await advance(1000);
  expect(host.textContent).toContain('The frame may not include your latest edits.');
});

test('an edit that lands while the frame is first loading is drawn once the frame loads', async () => {
  await render(() => draft('v1'), 0);
  wireFrame();
  // The document was fetched with v1; v2 arrives before it finishes loading.
  const fetched = served();
  await render(() => draft('v2'), 1);
  await advance(1000);
  expect(served()).toBe('v2');
  await load(fetched);
  expect(frame.shown).toBe('v2');
  expect(frame.hardReloads).toBe(0);
});

test('a reload request to a frame with its own origin is sent only to that origin', async () => {
  server.url = 'http://site.test/preview/lp_x/';
  await openOnV1();
  frame.targets = [];
  await render(() => draft('v2'), 1);
  await advance(1000);
  expect(frame.targets[0]).toBe('http://site.test');
});

test('a frame that loaded an error page with no listener recovers and draws later edits', async () => {
  await render(() => draft('v1'), 0);
  wireFrame();
  frame.nextLoadFails = true;
  await load();
  expect(frame.shown).toBe('error page');
  // The next edit cannot be acknowledged by the error page, so the pane
  // reloads the frame itself, well before the periodic recheck.
  await render(() => draft('v2'), 1);
  await advance(1000 + 5 * 600);
  expect(frame.hardReloads).toBe(1);
  expect(frame.shown).toBe('v2');
  // The recovered document listens again: the next edit is acknowledged.
  await render(() => draft('v3'), 2);
  await advance(1000);
  expect(frame.shown).toBe('v3');
  expect(frame.hardReloads).toBe(1);
});

// ---- the edit layer's messages (#783) -------------------------------------------------

// The token in the frame's current address.
function token(): string {
  return /sill-token=([0-9a-f]{32})/.exec(frame.src || iframe().getAttribute('src') || '')?.[1] ?? '';
}

// A message from the frame, carrying the current token unless the data names
// one. The test frame is about:blank, whose origin is "null".
async function fromFrame(data: object, origin = 'null', source: unknown = iframe().contentWindow) {
  await act(async () => {
    const event = new MessageEvent('message', { data: { token: token(), ...data }, origin });
    Object.defineProperty(event, 'source', { value: source });
    window.dispatchEvent(event);
    await flush();
  });
}
const ready = { sill: 'live-edit', v: 1, type: 'ready' };
const select = { sill: 'live-edit', v: 1, type: 'select', key: 'cards', field: 'cards.1.title' };

async function openEditable(editable: boolean) {
  const commands: unknown[] = [];
  await render(() => draft('v1'), 0, { editable, onLiveEdit: (c) => commands.push(c) > 0 });
  wireFrame();
  await load();
  return commands;
}

test('the desktop page scales to the width left for it, and a click rect scales with it', async () => {
  class FakeResizeObserver {
    element: Element | null = null;
    callback: (...args: unknown[]) => void;
    constructor(callback: (...args: unknown[]) => void) {
      this.callback = callback;
      observers.push(this);
    }
    observe(element: Element) {
      this.element = element;
    }
    unobserve() {}
    disconnect() {}
    fire() {
      this.callback([], this);
    }
  }
  const observers: FakeResizeObserver[] = [];
  const observerBefore = Object.getOwnPropertyDescriptor(globalThis, 'ResizeObserver');
  Object.defineProperty(globalThis, 'ResizeObserver', { configurable: true, writable: true, value: FakeResizeObserver });
  try {
    const anchors: (PopoverAnchor | null)[] = [];
    await render(() => draft('v1'), 0, {
      editable: true,
      onLiveEdit: (_c, anchor) => {
        anchors.push(anchor);
        return true;
      },
    });
    wireFrame();
    await load();
    const scroll = host.querySelector<HTMLElement>('.ed-live-scroll');
    if (!scroll) throw new Error('no preview scroll box');
    Object.defineProperty(scroll, 'clientWidth', { configurable: true, value: 640 });
    const box = new DOMRect(100, 100, 640, 450);
    scroll.getBoundingClientRect = () => box;
    const frameEl = iframe();
    frameEl.getBoundingClientRect = () => box;
    const pane = frameEl.parentElement;
    if (!pane) throw new Error('no frame pane');
    pane.getBoundingClientRect = () => box;
    await act(async () => {
      for (const observer of observers) observer.fire();
      await flush();
    });
    expect(scroll.style.getPropertyValue('--ed-live-scale')).toBe('0.5');
    expect(scroll.style.getPropertyValue('--ed-live-frame-height')).toBe('200%');
    await fromFrame(ready);
    await fromFrame({ ...select, rect: { x: 20, y: 30, width: 90, height: 40 } });
    const anchor = anchors.at(-1);
    if (!anchor) throw new Error('no anchor');
    const measured = () => {
      const rect = anchor.getBoundingClientRect();
      return [rect.x, rect.y, rect.width, rect.height];
    };
    expect(measured()).toEqual([110, 115, 45, 20]);
    Object.defineProperty(scroll, 'clientWidth', { configurable: true, value: 320 });
    await act(async () => {
      for (const observer of observers) observer.fire();
      await flush();
    });
    expect(measured()).toEqual([105, 107.5, 22.5, 10]);
  } finally {
    if (observerBefore) Object.defineProperty(globalThis, 'ResizeObserver', observerBefore);
    else Reflect.deleteProperty(globalThis, 'ResizeObserver');
  }
});

test('a user without edit rights gets the preview without the edit layer', async () => {
  const commands = await openEditable(false);
  await fromFrame(ready);
  await fromFrame(select);
  expect(frame.messages).toEqual([{ sill: 'live-edit', v: 1, type: 'select', key: null, edit: false }]);
  expect(commands).toEqual([]);
  expect(host.querySelector('[role="switch"]')).toBeNull();
});

test('an editor gets the edit layer, and a select from the page reaches the body editor and is echoed', async () => {
  const commands = await openEditable(true);
  await fromFrame(ready);
  await fromFrame(select);
  expect(commands).toEqual([{ type: 'select', key: 'cards', field: 'cards.1.title' }]);
  expect(frame.messages.at(-1)).toEqual({ sill: 'live-edit', v: 1, type: 'select', key: 'cards', edit: true });
});

test('a message from another origin or window, or with an unknown type or version, is ignored', async () => {
  const commands = await openEditable(true);
  await fromFrame(select, 'https://evil.example');
  await fromFrame(select, 'null', {});
  await fromFrame({ ...select, v: 2 });
  await fromFrame({ ...select, type: 'paint' });
  expect(commands).toEqual([]);
  expect(frame.messages).toEqual([]);
});

test('with Edit off the page is told to stop editing and its selects are ignored', async () => {
  const commands = await openEditable(true);
  await fromFrame(ready);
  const edit = host.querySelector<HTMLElement>('[role="switch"]')?.closest('label');
  if (!edit) throw new Error('no Edit switch');
  await act(async () => {
    edit.click();
    await flush();
  });
  expect(frame.messages.at(-1)).toEqual({ sill: 'live-edit', v: 1, type: 'select', key: null, edit: false });
  await fromFrame(select);
  expect(commands).toEqual([]);
});

test('a frame message without the token, or with a wrong one, changes nothing and gets no reply', async () => {
  const commands = await openEditable(true);
  expect(token()).toMatch(/^[0-9a-f]{32}$/);
  const action = { sill: 'live-edit', v: 1, type: 'action', action: 'delete', key: 'cards' };
  for (const wrong of [undefined, null, '', 'f'.repeat(32), '0123456789abcdef0123456789abcdef']) {
    await fromFrame({ ...ready, token: wrong });
    await fromFrame({ ...select, token: wrong });
    await fromFrame({ ...action, token: wrong });
  }
  expect(commands).toEqual([]);
  expect(frame.messages).toEqual([]);
  await fromFrame(ready);
  await fromFrame(action);
  expect(commands).toEqual([{ type: 'action', action: 'delete', key: 'cards' }]);
});

test('nothing reaches the frame before it proves it holds the token', async () => {
  const commands = await openEditable(true);
  const edit = host.querySelector<HTMLElement>('[role="switch"]')?.closest('label');
  if (!edit) throw new Error('no Edit switch');
  await act(async () => {
    edit.click();
    await flush();
  });
  expect(frame.messages).toEqual([]);
  await fromFrame(ready);
  expect(frame.messages).toEqual([{ sill: 'live-edit', v: 1, type: 'select', key: null, edit: false }]);
  expect(commands).toEqual([]);
});

test('after the frame loads a page the pane did not ask for, the old token is dead until a new address brings a new one', async () => {
  const commands = await openEditable(true);
  const old = token();
  await fromFrame(ready);
  const told = frame.messages.length;
  // A link takes the frame to an outside page: a load the pane did not start.
  await load('outside page');
  await fromFrame({ ...ready, token: old });
  await fromFrame({ ...select, token: old });
  expect(frame.messages).toHaveLength(told);
  expect(commands).toEqual([]);
  // The periodic recheck loads the preview again from a new address.
  await advance(15_000);
  expect(frame.hardReloads).toBe(1);
  expect(token()).toMatch(/^[0-9a-f]{32}$/);
  expect(token()).not.toBe(old);
  await fromFrame({ ...ready, token: old });
  await fromFrame({ ...select, token: old });
  expect(frame.messages).toHaveLength(told);
  expect(commands).toEqual([]);
  await fromFrame(ready);
  await fromFrame(select);
  expect(commands).toEqual([{ type: 'select', key: 'cards', field: 'cards.1.title' }]);
  expect(frame.messages.at(-1)).toEqual({ sill: 'live-edit', v: 1, type: 'select', key: 'cards', edit: true });
});

test('a reload acknowledgement without the current token does not count', async () => {
  await openEditable(true);
  await fromFrame(ready);
  frame.listening = false;
  await render(() => draft('v2'), 1, { editable: true, onLiveEdit: () => true });
  await advance(1000);
  await fromFrame({ sill: 'live-edit', v: 1, type: 'reload-ack', token: '0123456789abcdef0123456789abcdef' });
  await advance(5 * 600);
  expect(frame.hardReloads).toBe(1);
  expect(frame.shown).toBe('v2');
});

test('a page that starts leaving drops its proof before the outside page loads', async () => {
  const commands = await openEditable(true);
  await fromFrame(ready);
  await fromFrame({ sill: 'live-edit', v: 1, type: 'leaving' });
  const told = frame.messages.length;
  const edit = host.querySelector<HTMLElement>('[role="switch"]')?.closest('label');
  if (!edit) throw new Error('no Edit switch');
  await act(async () => {
    edit.click();
    await flush();
  });
  expect(frame.messages).toHaveLength(told);
  expect(commands).toEqual([]);
});

test('a frame that reloads in place keeps its token but must prove itself again', async () => {
  const commands = await openEditable(true);
  const kept = token();
  await fromFrame(ready);
  await render(() => draft('v2'), 1, { editable: true, onLiveEdit: (c) => commands.push(c) > 0 });
  await advance(1000);
  expect(frame.shown).toBe('v2');
  expect(frame.hardReloads).toBe(0);
  const told = frame.messages.length;
  const edit = host.querySelector<HTMLElement>('[role="switch"]')?.closest('label');
  if (!edit) throw new Error('no Edit switch');
  await act(async () => {
    edit.click();
    await flush();
  });
  expect(frame.messages).toHaveLength(told);
  expect(token()).toBe(kept);
  await fromFrame(ready);
  expect(frame.messages.at(-1)).toEqual({ sill: 'live-edit', v: 1, type: 'select', key: null, edit: false });
});

const escape = (init: KeyboardEventInit = {}) => new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true, ...init });
const press = (target: EventTarget, event: KeyboardEvent) => act(async () => void target.dispatchEvent(event));

test('Escape in the admin clears the page selection', async () => {
  await openEditable(true);
  await fromFrame(ready);
  await fromFrame(select);
  await press(document.body, escape());
  expect(frame.messages.at(-1)).toEqual({ sill: 'live-edit', v: 1, type: 'select', key: null, edit: true });
});

test('Escape that clears the page selection does not also leave focus mode', async () => {
  const focusMode: boolean[] = [];
  const stop = installEditorKeys({ focusMode: () => true, toggleFocusMode: (next) => focusMode.push(next ?? true), save: () => {} });
  try {
    await openEditable(true);
    await fromFrame(ready);
    await fromFrame(select);
    await press(document.body, escape());
    expect(frame.messages.at(-1)).toEqual({ sill: 'live-edit', v: 1, type: 'select', key: null, edit: true });
    expect(focusMode).toEqual([]);
  } finally {
    stop();
  }
});


// A browser can empty the microtask queue between two listeners of one native
// key event. Invoke the captured listeners in registration order with that
// checkpoint between them, rather than dispatching the event synchronously.
test('Escape waits for native delivery before focus mode decides', async () => {
  type KeyListener = { listener: EventListenerOrEventListenerObject; capture: boolean };
  const listeners: KeyListener[] = [];
  const realAdd = window.addEventListener;
  const realRemove = window.removeEventListener;
  const captureOf = (options?: boolean | AddEventListenerOptions) => options === true || (typeof options === 'object' && options.capture === true);
  const add = (type: string, listener: EventListenerOrEventListenerObject | null, options?: boolean | AddEventListenerOptions) => {
    if (type !== 'keydown') {
      // A null listener is a no-op in the real method too.
      if (listener) realAdd.call(window, type, listener, options);
      return;
    }
    if (listener) listeners.push({ listener, capture: captureOf(options) });
  };
  const remove = (type: string, listener: EventListenerOrEventListenerObject | null, options?: boolean | EventListenerOptions) => {
    if (type !== 'keydown') {
      if (listener) realRemove.call(window, type, listener, options);
      return;
    }
    if (!listener) return;
    const index = listeners.findIndex((item) => item.listener === listener);
    if (index >= 0) listeners.splice(index, 1);
  };
  Object.defineProperty(window, 'addEventListener', { configurable: true, writable: true, value: add });
  Object.defineProperty(window, 'removeEventListener', { configurable: true, writable: true, value: remove });
  const focusMode: boolean[] = [];
  try {
    const stop = installEditorKeys({ focusMode: () => true, toggleFocusMode: (next) => focusMode.push(next ?? true), save: () => {} });
    try {
      await openEditable(true);
      await fromFrame(ready);
      await fromFrame(select);
      const event = escape();
      await act(async () => {
        for (const item of listeners.filter((item) => !item.capture)) {
          if (typeof item.listener === 'function') item.listener.call(window, event);
          else item.listener.handleEvent(event);
          // The microtask checkpoint a native browser event can run before the next listener.
          await Promise.resolve();
        }
      });
      expect(frame.messages.at(-1)).toEqual({ sill: 'live-edit', v: 1, type: 'select', key: null, edit: true });
      await advance(1);
      expect(focusMode).toEqual([]);
    } finally {
      stop();
    }
  } finally {
    Object.defineProperty(window, 'addEventListener', { configurable: true, writable: true, value: realAdd });
    Object.defineProperty(window, 'removeEventListener', { configurable: true, writable: true, value: realRemove });
  }
});

test('Escape does not clear the page selection when a dialog or a control already took it', async () => {
  await openEditable(true);
  await fromFrame(ready);
  await fromFrame(select);
  const sent = frame.messages.length;
  const dialog = document.createElement('div');
  dialog.setAttribute('role', 'dialog');
  document.body.append(dialog);
  await press(dialog, escape());
  const handled = escape();
  handled.preventDefault();
  await press(document.body, handled);
  dialog.remove();
  expect(frame.messages).toHaveLength(sent);
});

// Enter on the page moves focus to the section's handle in the form, and the
// desktop side panel, a non-modal dialog that stays open, sits next to it.
test('Escape on the focused section handle clears the page selection with the side panel open', async () => {
  const commands: unknown[] = [];
  const panelHost = document.createElement('div');
  document.body.append(panelHost);
  const panelRoot = createRoot(panelHost);
  const closed: string[] = [];
  await act(async () => {
    panelRoot.render(
      <BaseDialog.Root open modal={false} disablePointerDismissal onOpenChange={panelOpenChange(false, () => closed.push('panel'))}>
        <BaseDialog.Portal keepMounted>
          <BaseDialog.Popup render={<aside />} role="complementary" initialFocus={false} finalFocus={false}>
            Panel
          </BaseDialog.Popup>
        </BaseDialog.Portal>
      </BaseDialog.Root>,
    );
    root.render(
      <>
        <LivePreview entryId="e1" read={() => draft('v1')} changes={0} onClose={() => {}} editable onLiveEdit={(c) => commands.push(c) > 0} selected={null} onSelect={() => {}} onDrawn={() => {}} body={[]} typing={NO_TYPING} />
        <button type="button" className="sec-handle">Move Call to action section</button>
      </>,
    );
    await flush();
  });
  wireFrame();
  await load();
  await fromFrame(ready);
  await fromFrame(select);
  const handle = host.querySelector<HTMLButtonElement>('.sec-handle');
  if (!handle) throw new Error('no handle');
  handle.focus();
  expect(document.activeElement).toBe(handle);
  await press(handle, escape());
  expect(frame.messages.at(-1)).toEqual({ sill: 'live-edit', v: 1, type: 'select', key: null, edit: true });
  expect(closed).toEqual([]);
  await act(async () => panelRoot.unmount());
  panelHost.remove();
});

// ---- redrawing one section (#784) ---------------------------------------------------------

const hero = (heading: string) => ({ _type: 'sectionHero', _key: 'hero', heading });
const cta = { _type: 'sectionCta', _key: 'cta', heading: 'Start' };
const withBody = (body: NonNullable<EntryInput['body']>): EntryInput => ({ ...draft('v1'), body });
// Reload requests the pane sent; every other post is an edit-layer message.
const reloads = () => frame.posts - frame.messages.length;

test('a change inside one section asks the page to redraw that section; a reorder or a failed swap reloads', async () => {
  const edit = { editable: true, onLiveEdit: () => true };
  await render(() => withBody([hero('Hi'), cta]), 0, edit);
  wireFrame();
  await load();
  await fromFrame(ready);

  await render(() => withBody([hero('Hello'), cta]), 1, edit);
  await advance(1000);
  expect(frame.messages.at(-1)).toEqual({ sill: 'live-edit', v: 1, type: 'swap', key: 'hero' });
  expect(reloads()).toBe(0);
  expect(frame.hardReloads).toBe(0);

  await render(() => withBody([cta, hero('Hello')]), 2, edit);
  await advance(1000);
  expect(reloads()).toBe(1);
  expect(frame.messages.filter((m) => typeof m === 'object' && m !== null && 'type' in m && m.type === 'swap')).toHaveLength(1);

  // The reloaded page proves itself again; its swap then fails.
  await fromFrame(ready);
  await render(() => withBody([cta, hero('Hey')]), 3, edit);
  await advance(1000);
  expect(frame.messages.at(-1)).toEqual({ sill: 'live-edit', v: 1, type: 'swap', key: 'hero' });
  expect(reloads()).toBe(1);
  await fromFrame({ sill: 'live-edit', v: 1, type: 'swap-failed', key: 'hero' });
  expect(reloads()).toBe(2);
});

test('a frame that has not proven itself is reloaded, not asked to swap', async () => {
  const edit = { editable: true, onLiveEdit: () => true };
  await render(() => withBody([hero('Hi'), cta]), 0, edit);
  wireFrame();
  await load();
  await render(() => withBody([hero('Hello'), cta]), 1, edit);
  await advance(1000);
  expect(frame.messages).toEqual([]);
  expect(reloads()).toBe(1);
});

test('while an editor types on the page nothing reloads it, and the reload it missed follows', async () => {
  const text = { value: 'Old' };
  const typing: PageTyping = { allowed: true, read: () => text.value, write: (_key, _field, next) => (text.value = next) };
  const props = { editable: true, onLiveEdit: () => true, selected: 'cards', typing };
  await render(() => draft('v1'), 0, props);
  wireFrame();
  await load();
  await fromFrame(ready);
  await fromFrame({ ...select, field: 'heading', session: 'a'.repeat(32) });
  expect(frame.messages.at(-1)).toMatchObject({ type: 'edit-text', key: 'cards', field: 'heading', text: 'Old' });
  // A change outside the body and the periodic recheck would both reload.
  await render(() => draft('v2'), 1, props);
  await advance(16_000);
  expect(server.title).toBe('v2');
  expect(frame.shown).toBe('v1');
  expect(frame.hardReloads).toBe(0);
  const session = frame.messages.flatMap((m) => (typeof m === 'object' && m !== null && 'session' in m ? [m.session] : [])).at(-1);
  await fromFrame({ sill: 'live-edit', v: 1, type: 'edit-end', key: 'cards', field: 'heading', session });
  await advance(500);
  expect(frame.shown).toBe('v2');
});

// Runs body with a window that go() narrows below the typing width.
async function withNarrowing(body: (go: () => Promise<void>) => Promise<void>) {
  let narrow = false;
  const listeners: { query: string; listener: EventListener }[] = [];
  const realMatchMedia = window.matchMedia;
  Object.defineProperty(window, 'matchMedia', {
    configurable: true,
    value: (query: string): MediaQueryList => ({
      matches: narrow && query.includes('width < 600px'),
      media: query,
      addEventListener: (_type: string, listener: EventListener) => void listeners.push({ query, listener }),
      removeEventListener: () => {},
      addListener: () => {},
      removeListener: () => {},
      onchange: null,
      dispatchEvent: () => false,
    }),
  });
  try {
    await body(async () => {
      narrow = true;
      for (const { query, listener } of listeners) {
        if (query.includes('width < 600px')) listener(Object.assign(new Event('change'), { matches: true, media: query }));
      }
      await flush();
    });
  } finally {
    Object.defineProperty(window, 'matchMedia', { configurable: true, value: realMatchMedia });
  }
}

test('narrowing the window below the typing width ends typing on the page and keeps its text', () =>
  withNarrowing(async (go) => {
    const text = { value: 'Old' };
    const typing: PageTyping = { allowed: true, read: () => text.value, write: (_key, _field, next) => (text.value = next) };
    await render(() => draft('v1'), 0, { editable: true, onLiveEdit: () => true, typing });
    wireFrame();
    await load();
    await fromFrame(ready);
    const session = 'a'.repeat(32);
    await fromFrame({ ...select, session });
    expect(frame.messages.at(-1)).toMatchObject({ type: 'edit-text', text: 'Old', session });
    await fromFrame({ sill: 'live-edit', v: 1, type: 'input', key: 'cards', field: 'cards.1.title', text: 'Old new', session, n: 1, seen: 0 });
    expect(text.value).toBe('Old new');
    await go();
    expect(frame.messages.at(-1)).toEqual({ sill: 'live-edit', v: 1, type: 'set-text', key: 'cards', field: 'cards.1.title', text: 'Old new' });
    // Typed before the page was told to stop, and on its way since.
    await fromFrame({ sill: 'live-edit', v: 1, type: 'input', key: 'cards', field: 'cards.1.title', text: 'Old new!', session, n: 2, seen: 0 });
    expect(text.value).toBe('Old new!');
    // Another section selected in the form meanwhile leaves the page its last text.
    await render(() => draft('v1'), 0, { editable: true, onLiveEdit: () => true, typing, selected: 'hero' });
    await fromFrame({ sill: 'live-edit', v: 1, type: 'edit-end', key: 'cards', field: 'cards.1.title', session });
    expect(frame.messages.at(-1)).toEqual({ sill: 'live-edit', v: 1, type: 'set-text', key: 'cards', field: 'cards.1.title', text: 'Old new!' });
    const told = frame.messages.length;
    await fromFrame({ sill: 'live-edit', v: 1, type: 'input', key: 'cards', field: 'cards.1.title', text: 'ignored', session, n: 3, seen: 0 });
    expect(text.value).toBe('Old new!');
    expect(frame.messages).toHaveLength(told);
  }));

test('a page that never says its typing ended is ended after a few seconds, and its reload follows', () =>
  withNarrowing(async (go) => {
    const text = { value: 'Old' };
    const typing: PageTyping = { allowed: true, read: () => text.value, write: (_key, _field, next) => (text.value = next) };
    const props = { editable: true, onLiveEdit: () => true, typing, selected: 'cards' };
    await render(() => draft('v1'), 0, props);
    wireFrame();
    await load();
    await fromFrame(ready);
    const session = 'a'.repeat(32);
    const input = (n: number, value: string) => fromFrame({ sill: 'live-edit', v: 1, type: 'input', key: 'cards', field: 'cards.1.title', text: value, session, n, seen: 0 });
    await fromFrame({ ...select, session });
    await render(() => draft('v2'), 1, props);
    await go();
    await advance(1000);
    await input(1, 'On its way');
    expect(text.value).toBe('On its way');
    expect(frame.shown).toBe('v1');
    await advance(3000);
    await input(2, 'Held open');
    expect(text.value).toBe('On its way');
    expect(frame.shown).toBe('v2');
  }));

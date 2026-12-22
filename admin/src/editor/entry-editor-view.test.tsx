/// <reference types="bun" />
import '../test-dom';
import { afterEach, beforeEach, expect, setSystemTime, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from '@tanstack/react-router';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { type Profile, sessionQuery } from '../api';
import type { Entry } from '../entries';
import { siteQuery } from '../nav';
import { preferencesQuery } from '../preferences';
import type { PTObject } from '../pt/convert';
import { startLiveEdit } from '../../../web/src/scripts/live-edit';
import { SlotContext } from '../shell/Shell';
import { capabilitiesFor, editsOwnPublished } from '../test-capabilities';
import { EntryEditor } from './EntryEditor';
import { newToken } from './liveEditProtocol';
import { sectionStylesQuery } from './section-styles';
import { sectionType, setSectionKeySource } from './sections';

// The real EntryEditor, mounted with its router and queries, so the Form and
// Visual views, the picker and the phone sheet are driven the way a person does.

const PREVIEW = 'http://site.test/preview/lp_abc/';
const realFetch = globalThis.fetch;
const realMatchMedia = window.matchMedia;

const me: Profile = {
  id: 'u1',
  email: 'editor@example.com',
  name: 'Erin Editor',
  role: 'editor',
  created_at: '2026-01-01T00:00:00Z',
  updated_at: '2026-01-01T00:00:00Z',
  display_name: '',
  time_zone: '',
  theme: 'system',
  avatar_media_id: null,
  avatar_url: null,
  email_managed_by: null,
  password_change_due: false,
  password_age_days: null,
  can_publish: true,
  capabilities: capabilitiesFor('editor'),
  edits_own_published: editsOwnPublished('editor'),
};

const section = (type: string, key: string): PTObject => {
  const t = sectionType(type);
  if (!t) throw new Error(type);
  return { _type: type, _key: key, ...t.starter(), settings: { anchorId: `${t.anchor}-${key}` } };
};

const entry: Entry = {
  id: 'e1',
  type: 'page',
  slug: 'home',
  lang: 'en',
  translation_group: 'g1',
  status: 'draft',
  title: 'Home',
  body: [section('sectionHero', 'hero'), section('sectionCta', 'cta')],
  seo: {},
  created_at: '2026-12-01T09:00:00Z',
  updated_at: '2026-12-01T09:00:00Z',
  version: 1,
  translation_status: 'done',
  source_changed: false,
  excerpt: '',
};

let puts: string[] = [];
let liveBodies: unknown[] = [];
// The bodies of the saves sent to the entry itself.
let saves: unknown[] = [];
let next = 0;
beforeEach(() => {
  next = 0;
  puts = [];
  liveBodies = [];
  saves = [];
  told = [];
  localStorage.clear();
  setSectionKeySource(() => `k${++next}`);
  globalThis.fetch = Object.assign(
    async (input: Parameters<typeof fetch>[0], init?: RequestInit) => {
      const url = new URL(String(input), 'http://localhost');
      if (init?.method === 'PUT' && url.pathname.endsWith('/live-preview')) {
        puts.push(url.pathname);
        liveBodies.push(JSON.parse(String(init.body)));
        return Response.json({ data: { url: PREVIEW, expires_at: '2099-01-01T00:00:00Z' } });
      }
      if (init?.method === 'PUT' && url.pathname.endsWith('/entries/e1')) {
        const sent: { body: Entry['body'] } = JSON.parse(String(init.body));
        saves.push(sent.body);
        return Response.json({ data: { ...entry, body: sent.body, version: 2 } });
      }
      return Response.json({ data: [] });
    },
    { preconnect: realFetch.preconnect },
  );
});
afterEach(() => {
  globalThis.fetch = realFetch;
  window.matchMedia = realMatchMedia;
  localStorage.clear();
  document.body.innerHTML = '';
});

function phone(on: boolean) {
  window.matchMedia = (query: string): MediaQueryList => ({
    matches:
      (on && (query.includes('max-width: 767px') || query.includes('width < 768px') || query.includes('width < 600px'))) ||
      (!on && (query.includes('width >= 768px') || query.includes('width >= 1100px'))),
    media: query,
    addEventListener: () => {},
    removeEventListener: () => {},
    addListener: () => {},
    removeListener: () => {},
    onchange: null,
    dispatchEvent: () => false,
  });
}

const settle = () => act(async () => new Promise((resolve) => setTimeout(resolve, 20)));

async function mount(view: 'form' | 'visual' = 'form', shown: Entry = entry) {
  localStorage.setItem(`sill.editor.view.${me.id}`, view);
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  client.setQueryData(sessionQuery.queryKey, me);
  client.setQueryData(preferencesQuery.queryKey, {});
  client.setQueryData(siteQuery.queryKey, { name: 'Site', site_url: 'http://site.test', timezone: 'UTC', languages: [] });
  client.setQueryData(sectionStylesQuery.queryKey, { theme: 'business', styles: {} });
  const root = createRootRoute();
  const page = createRoute({ getParentRoute: () => root, path: '/', component: () => <EntryEditor entry={shown} onReload={() => {}} /> });
  const router = createRouter({ routeTree: root.addChildren([page]), history: createMemoryHistory({ initialEntries: ['/'] }), origin: 'http://localhost' });
  await router.load();
  const host = document.createElement('div');
  document.body.append(host);
  const mounted = createRoot(host);
  // The editor's top-bar controls render into the shell's slots.
  const slots = Object.fromEntries(['lead', 'crumb', 'status', 'action'].map((name) => [name, document.body.appendChild(document.createElement('div'))]));
  await act(async () =>
    mounted.render(
      <QueryClientProvider client={client}>
        <SlotContext.Provider value={slots}>
          <RouterProvider router={router} />
        </SlotContext.Provider>
      </QueryClientProvider>,
    ),
  );
  await settle();
  await settle();
  return { host, unmount: () => act(async () => mounted.unmount()) };
}

const q = <T extends HTMLElement>(sel: string): T => {
  const el = document.querySelector<T>(sel);
  if (!el) throw new Error(`no ${sel}`);
  return el;
};
const click = async (el: HTMLElement) => {
  await act(async () => el.click());
  await settle();
};
const hero = () => q('.sec-host');
const hasSetValue = (v: unknown): v is { setValue: (value: string) => void } => typeof v === 'object' && v !== null && 'setValue' in v;
const hasEditor = (v: unknown): v is { editor: { commands: { clearContent: (emitUpdate: boolean) => void; } } } => typeof v === 'object' && v !== null && 'editor' in v;
const setTitle = (value: string) => type(q<HTMLInputElement>('.ed-title'), value);
const type = async (input: HTMLInputElement | HTMLTextAreaElement, value: string) => {
  await act(async () => {
    // React skips an input event whose value its tracker already holds.
    input.value = value;
    if ('_valueTracker' in input && hasSetValue(input._valueTracker)) input._valueTracker.setValue(`not ${value}`);
    input.dispatchEvent(new Event('input', { bubbles: true }));
  });
};
const selectHero = async () => {
  const handle = hero().querySelector<HTMLElement>('.sec-handle, .sec-head');
  if (!handle) throw new Error('no handle');
  await act(async () => handle.focus());
  await settle();
};

test('a stored width below the narrow window minimum is raised to the width drawn', async () => {
  phone(false);
  class FakeResizeObserver {
    callback: (...args: unknown[]) => void;
    element: Element | null = null;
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
  const realObserver = Object.getOwnPropertyDescriptor(globalThis, 'ResizeObserver');
  Object.defineProperty(globalThis, 'ResizeObserver', { configurable: true, writable: true, value: FakeResizeObserver });
  localStorage.setItem('sill.editor.fields-width', '10');
  const page = await mount('visual');
  try {
    const ed = q('.ed');
    ed.getBoundingClientRect = () => new DOMRect(0, 0, 1200, 800);
    await act(async () => observers.forEach((observer) => observer.fire()));
    await settle();
    expect(localStorage.getItem('sill.editor.fields-width')).toBe('14');
    expect(ed.style.getPropertyValue('--ed-fields')).toBe('14%');
    expect(q('[role="separator"]').getAttribute('aria-valuenow')).toBe('14');
  } finally {
    if (realObserver) Object.defineProperty(globalThis, 'ResizeObserver', realObserver);
    else Reflect.deleteProperty(globalThis, 'ResizeObserver');
    await page.unmount();
  }
});


test('a phone minimum does not overwrite the stored desktop width', async () => {
  phone(true);
  class FakeResizeObserver {
    callback: (...args: unknown[]) => void;
    constructor(callback: (...args: unknown[]) => void) {
      this.callback = callback;
      observers.push(this);
    }
    observe() {}
    unobserve() {}
    disconnect() {}
    fire() {
      this.callback([], this);
    }
  }
  const observers: FakeResizeObserver[] = [];
  const realObserver = Object.getOwnPropertyDescriptor(globalThis, 'ResizeObserver');
  Object.defineProperty(globalThis, 'ResizeObserver', { configurable: true, writable: true, value: FakeResizeObserver });
  localStorage.setItem('sill.editor.fields-width', '10');
  const page = await mount('visual');
  try {
    const ed = q('.ed');
    ed.getBoundingClientRect = () => new DOMRect(0, 0, 390, 800);
    await act(async () => observers.forEach((observer) => observer.fire()));
    await settle();
    expect(ed.style.getPropertyValue('--ed-fields')).toBe('42%');
    expect(localStorage.getItem('sill.editor.fields-width')).toBe('10');
  } finally {
    if (realObserver) Object.defineProperty(globalThis, 'ResizeObserver', realObserver);
    else Reflect.deleteProperty(globalThis, 'ResizeObserver');
    await page.unmount();
  }
});

test('the form picker draws each choice from a private preview address while the preview pane is closed', async () => {
  phone(false);
  const page = await mount('form');
  try {
    expect(document.querySelector('.ed-live')).toBeNull();
    await click(q('.sec-add'));
    await settle();
    expect(puts.length).toBeGreaterThan(0);
    expect(liveBodies.at(-1)).toEqual({ type: 'page', slug: 'home', lang: 'en', title: 'Section samples', body: [], seo: {} });
    const frames = [...document.querySelectorAll('.sec-pick iframe')];
    expect(frames.length).toBeGreaterThan(0);
    expect(frames[0]?.getAttribute('src')).toStartWith(`${PREVIEW}sample/`);
  } finally {
    await page.unmount();
  }
});

test('switching Form to Visual and back keeps an unsaved edit, the editor and the selection', async () => {
  phone(false);
  const page = await mount('form');
  try {
    const card = hero();
    await setTitle('Home, edited');
    await selectHero();
    expect(card.hasAttribute('data-selected')).toBe(true);

    await click(q('.ed-view-btn'));
    expect(q('.ed').getAttribute('data-view')).toBe('visual');
    expect(q<HTMLInputElement>('.ed-title').value).toBe('Home, edited');
    expect(hero()).toBe(card);
    expect(card.hasAttribute('data-selected')).toBe(true);

    await click(q('.ed-view-btn'));
    expect(q('.ed').getAttribute('data-view')).toBeNull();
    expect(q<HTMLInputElement>('.ed-title').value).toBe('Home, edited');
    expect(hero()).toBe(card);
    expect(card.hasAttribute('data-selected')).toBe(true);
  } finally {
    await page.unmount();
  }
});

for (const how of ['close button', 'Escape'] as const) {
  test(`at 390 px, dismissing the section sheet with ${how} leaves focus on the preview`, async () => {
    phone(true);
    const page = await mount('visual');
    try {
      await settle();
      await selectHero();
      expect(q('.ed').hasAttribute('data-picked')).toBe(true);
      if (how === 'close button') {
        await click(q('button[aria-label="Close section fields"]'));
      } else {
        const field = q('.ed-main').querySelector<HTMLElement>('input, textarea, button');
        await act(async () => field?.focus());
        await act(async () => {
          window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
        });
        await settle();
      }
      expect(q('.ed').hasAttribute('data-picked')).toBe(false);
      expect(document.activeElement).toBe(q('.ed-live-frame'));
    } finally {
      await page.unmount();
    }
  });
}

// ---- the popover on the page (#795) ---------------------------------------------------

// A click on a marked field, as the page's edit layer reports it.
const pageSelect = (key: string, field: string, click = newToken()) => fromPage({ type: 'select', key, field, rect: { x: 20, y: 30, width: 90, height: 40 }, session: click });

// What the admin sent the page, reloads included.
let told: unknown[] = [];
const source = { postMessage: (message: unknown) => void told.push(message) };
async function fromPage(data: Record<string, unknown>) {
  const frame = q<HTMLIFrameElement>('.ed-live-frame');
  Object.defineProperty(frame, 'contentWindow', { configurable: true, get: () => source });
  const token = /sill-token=([0-9a-f]{32})/.exec(frame.src)?.[1];
  const event = new MessageEvent('message', {
    origin: new URL(PREVIEW).origin,
    data: { sill: 'live-edit', v: 1, token, ...data },
  });
  Object.defineProperty(event, 'source', { value: source });
  await act(async () => {
    window.dispatchEvent(event);
  });
  await settle();
}
const popover = () => document.querySelector<HTMLElement>('.ed-short');
const inPopover = (label: string) => {
  const found = [...(popover()?.querySelectorAll('label') ?? [])].find((l) => l.textContent === label);
  const input = found && document.getElementById(found.htmlFor);
  if (!(input instanceof HTMLInputElement)) throw new Error(`no ${label}`);
  return input;
};
const popoverButton = (text: string) => {
  const b = [...(popover()?.querySelectorAll('button') ?? [])].find((el) => el.textContent === text);
  if (!b) throw new Error(`no ${text}`);
  return b;
};
const save = async () => {
  await act(async () => {
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 's', ctrlKey: true, bubbles: true }));
  });
  await settle();
  return saves.at(-1);
};

test('a button saved in the popover stores the same body as the form', async () => {
  phone(false);
  const form = await mount('form');
  const field = (sel: string) => q<HTMLInputElement>(`.sec-host[data-key="cta"] ${sel}`);
  await type(field('[data-field="button.text"]'), 'Join');
  const link = [...document.querySelectorAll<HTMLInputElement>('.sec-host[data-key="cta"] .sec-pair input')][1];
  if (!link) throw new Error('no link');
  await type(link, '/join/');
  const byForm = await save();
  await form.unmount();
  document.body.innerHTML = '';
  localStorage.clear();
  saves = [];

  const page = await mount('visual');
  try {
    await settle();
    await pageSelect('cta', 'button.text');
    expect(document.activeElement).toBe(inPopover('Button text'));
    await type(inPopover('Button text'), 'Join');
    await type(inPopover('Button link'), '/join/');
    await click(popoverButton('Save'));
    expect(popover()).toBeNull();
    expect(document.activeElement).toBe(q('.ed-live-frame'));
    const byPopover = await save();
    expect(JSON.stringify(byForm)).toContain('"button":{"text":"Join","href":"/join/"}');
    expect(byPopover).toEqual(byForm);
  } finally {
    await page.unmount();
  }
});

for (const how of ['Escape', 'Cancel'] as const) {
  test(`${how} closes the popover, changes nothing and gives focus back to the page`, async () => {
    phone(false);
    const page = await mount('visual');
    try {
      await settle();
      await pageSelect('cta', 'button.text');
      const input = inPopover('Button text');
      await type(input, 'Dropped');
      if (how === 'Cancel') await click(popoverButton('Cancel'));
      else {
        await act(async () => {
          input.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true }));
        });
        await settle();
      }
      expect(popover()).toBeNull();
      expect(document.activeElement).toBe(q('.ed-live-frame'));
      expect(q<HTMLInputElement>('[data-field="button.text"]').value).not.toBe('Dropped');
      // The section stays selected, and its fields stay beside the page.
      expect(q('.sec-host[data-key="cta"]').hasAttribute('data-selected')).toBe(true);
    } finally {
      await page.unmount();
    }
  });
}

test('at 390 px Escape in the popover closes only it, not the section sheet', async () => {
  phone(true);
  const page = await mount('visual');
  try {
    await settle();
    await pageSelect('cta', 'button.text');
    expect(popover()).not.toBeNull();
    expect(q('.ed').hasAttribute('data-picked')).toBe(true);
    await act(async () => {
      inPopover('Button text').dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true }));
    });
    await settle();
    expect(popover()).toBeNull();
    expect(q('.ed').hasAttribute('data-picked')).toBe(true);
  } finally {
    await page.unmount();
  }
});

test('a blank button text is not saved, and an unknown section or field opens nothing', async () => {
  phone(false);
  const page = await mount('visual');
  try {
    await settle();
    await pageSelect('nope', 'button.text');
    expect(popover()).toBeNull();
    await pageSelect('cta', 'buttons.0.text');
    expect(popover()).toBeNull();
    expect(q('.ed').hasAttribute('data-picked')).toBe(false);
    await pageSelect('cta', 'button.text');
    await type(inPopover('Button text'), ' ');
    await click(popoverButton('Save'));
    expect(popover()?.textContent).toContain('Button text is required.');
  } finally {
    await page.unmount();
  }
});

test('a collapsed card shows the draft section drawn by the theme, with no preview pane open', async () => {
  phone(false);
  const [first, ...rest] = entry.body;
  if (!first) throw new Error('no hero');
  const page = await mount('form', { ...entry, body: [Object.assign({}, first, { collapsed: true }), ...rest] });
  try {
    await settle();
    expect(puts).toHaveLength(1);
    const thumbs = [...document.querySelectorAll('.sec-card-thumb iframe')].map((f) => f.getAttribute('src'));
    expect(thumbs).toEqual([`${PREVIEW}sample/_draft/hero/#sill-sample`]);
  } finally {
    await page.unmount();
  }
});

test('a collapsed card scrolled into view after its draft expired renews the drawing without an edit', async () => {
  phone(false);
  class FakeIntersectionObserver {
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
    fire(intersecting: boolean) {
      this.callback([{ isIntersecting: intersecting, target: this.element }], this);
    }
  }
  const observers: FakeIntersectionObserver[] = [];
  const realObserver = Object.getOwnPropertyDescriptor(globalThis, 'IntersectionObserver');
  Object.defineProperty(globalThis, 'IntersectionObserver', { configurable: true, writable: true, value: FakeIntersectionObserver });
  const [first, ...rest] = entry.body;
  if (!first) throw new Error('no hero');
  const page = await mount('form', { ...entry, body: [Object.assign({}, first, { collapsed: true }), ...rest] });
  const pause = () => act(async () => new Promise((resolve) => setTimeout(resolve, 1100)));
  try {
    await settle();
    expect(puts).toHaveLength(1);
    expect(observers.length).toBeGreaterThan(0);
    setSystemTime(Date.now() + 31 * 60_000);
    const stale = q('.sec-card-thumb iframe');
    await act(async () => observers.at(-1)?.fire(false));
    await act(async () => observers.at(-1)?.fire(true));
    await pause();
    expect(puts).toHaveLength(2);
    expect(q('.sec-card-thumb iframe')).not.toBe(stale);
  } finally {
    setSystemTime();
    if (realObserver) Object.defineProperty(globalThis, 'IntersectionObserver', realObserver);
    else Reflect.deleteProperty(globalThis, 'IntersectionObserver');
    await page.unmount();
  }
});

test('a second selection while the popover is open changes neither its field nor its text', async () => {
  phone(false);
  const page = await mount('visual', { ...entry, body: [...entry.body, section('sectionCta', 'last')] });
  try {
    await settle();
    await pageSelect('cta', 'button.text');
    await type(inPopover('Button text'), 'Join');
    await pageSelect('last', 'button.text');
    expect(inPopover('Button text').value).toBe('Join');
    await click(popoverButton('Save'));
    const body = await save();
    expect(body).toMatchObject([{ _key: 'hero' }, { _key: 'cta', button: { text: 'Join' } }, { _key: 'last', button: { text: q<HTMLInputElement>('.sec-host[data-key="last"] [data-field="button.text"]').value } }]);
    expect(q<HTMLInputElement>('.sec-host[data-key="last"] [data-field="button.text"]').value).not.toBe('Join');
  } finally {
    await page.unmount();
  }
});

test('a popover edit that cannot be applied stays open with its text until the editor cancels', async () => {
  phone(false);
  const page = await mount('visual');
  try {
    await settle();
    await pageSelect('cta', 'button.text');
    await type(inPopover('Button text'), 'Keep me');
    // The section goes away under the popover, as a change from outside it would.
    const body: unknown = q('.ProseMirror');
    if (!hasEditor(body)) throw new Error('no editor');
    await act(async () => {
      body.editor.commands.clearContent(true);
    });
    await settle();
    expect(document.querySelector('.sec-host[data-key="cta"]')).toBeNull();
    await click(popoverButton('Save'));
    expect(inPopover('Button text').value).toBe('Keep me');
    expect(popover()?.querySelector('[role="alert"]')?.textContent).toContain('can no longer be edited');
    await click(popoverButton('Cancel'));
    expect(popover()).toBeNull();
  } finally {
    await page.unmount();
  }
});

test('expanding and collapsing a card after its preview draft expired draws it from a fresh draft', async () => {
  phone(false);
  const [first, ...rest] = entry.body;
  if (!first) throw new Error('no hero');
  const page = await mount('form', { ...entry, body: [Object.assign({}, first, { collapsed: true }), ...rest] });
  // Longer than the pause before a draft goes out for the thumbnails.
  const pause = () => act(async () => new Promise((resolve) => setTimeout(resolve, 1100)));
  try {
    await settle();
    expect(puts).toHaveLength(1);
    setSystemTime(Date.now() + 31 * 60_000);
    await click(q('button[aria-label^="Expand"]'));
    await click(q('button[aria-label^="Collapse"]'));
    const stale = q('.sec-card-thumb iframe');
    await pause();
    expect(puts).toHaveLength(2);
    // The same address again, so only a new frame loads it.
    expect(q('.sec-card-thumb iframe')).not.toBe(stale);
  } finally {
    setSystemTime();
    await page.unmount();
  }
});

// ---- typing on the page (#786) ----------------------------------------------------------

// The id the admin gave the last typing it started.
const session = () => told.flatMap((m) => (typeof m === 'object' && m !== null && 'session' in m ? [m.session] : [])).at(-1);
let inputs = 0;
const typed = (text: string, key = 'hero', field = 'heading', id = session() ?? 'a'.repeat(32)) => fromPage({ type: 'input', key, field, text, session: id, n: ++inputs, seen: inputs - 1 });
const pageStep = (step: string, text: string) => fromPage({ type: 'history', step, from: { session: session(), n: ++inputs, seen: inputs - 1, text } });
const typingEnds = (id = session()) => fromPage({ type: 'edit-end', key: 'hero', field: 'heading', session: id });
const heading = () => q<HTMLInputElement>('.sec-host[data-key="hero"] [data-field="heading"]');

test('typing on the page updates the form each time, stores the same body as the form, and undoes at once', async () => {
  phone(false);
  const form = await mount('form');
  await type(heading(), 'Hello');
  const byForm = await save();
  await form.unmount();
  document.body.innerHTML = '';
  localStorage.clear();

  const page = await mount('visual');
  try {
    const before = heading().value;
    await pageSelect('hero', 'heading');
    expect(told.at(-1)).toEqual({ sill: 'live-edit', v: 1, type: 'edit-text', key: 'hero', field: 'heading', text: before, session: expect.any(String) });
    // Focus stays on the page, not in the form.
    expect(document.activeElement).not.toBe(heading());
    expect(q('.sec-host[data-key="hero"]').hasAttribute('data-selected')).toBe(true);
    for (const text of ['H', 'He', 'Hello']) {
      await typed(text);
      expect(heading().value).toBe(text);
      // Longer than the pause that starts a new undo step while typing in the form.
      await act(async () => new Promise((resolve) => setTimeout(resolve, 550)));
    }
    expect(await save()).toEqual(byForm);
    // Enter or Escape on the page.
    await typingEnds();
    await click(historyButton('Undo'));
    expect(heading().value).toBe(before);
    expect(told.at(-1)).toMatchObject({ type: 'set-text', key: 'hero', field: 'heading', text: before });
    expect(historyButton('Undo').getAttribute('aria-disabled')).toBe('true');
    await click(historyButton('Redo'));
    expect(heading().value).toBe('Hello');
  } finally {
    await page.unmount();
  }
});

test('the page may change only the field being typed in, and only while it is', async () => {
  phone(false);
  const page = await mount('visual');
  try {
    const before = heading().value;
    await typed('Early');
    expect(heading().value).toBe(before);
    await pageSelect('hero', 'heading');
    await typed('Other', 'hero', 'subheading');
    await typed('Other', 'cta', 'heading');
    expect(q<HTMLTextAreaElement>('.sec-host[data-key="hero"] [data-field="subheading"]').value).not.toBe('Other');
    expect(q<HTMLInputElement>('.sec-host[data-key="cta"] [data-field="heading"]').value).not.toBe('Other');
    await typed('Two\nlines');
    expect(heading().value).toBe('Two lines');
    expect(told.at(-1)).toMatchObject({ type: 'set-text', field: 'heading', text: 'Two lines' });
    await typingEnds();
    await typed('Late');
    expect(heading().value).toBe('Two lines');
  } finally {
    await page.unmount();
  }
});

const historyButton = (name: string) => q<HTMLButtonElement>(`.ed-live-history [aria-label="${name}"]`);
async function shortcut(target: Element, init: KeyboardEventInit = {}) {
  const event = new KeyboardEvent('keydown', { key: 'z', code: 'KeyZ', ctrlKey: true, bubbles: true, cancelable: true, ...init });
  await act(async () => void target.dispatchEvent(event));
  await settle();
  return event.defaultPrevented;
}

test('the shortcut undoes typing on the page from the page, during and after it, and from the admin around it', async () => {
  phone(false);
  const page = await mount('visual');
  try {
    const before = heading().value;
    await pageSelect('hero', 'heading');
    await typed('One');
    await typed('One two');
    await pageStep('undo', 'One two');
    expect(heading().value).toBe(before);
    // Typing goes on, so the page gets the text as the answer to its last message.
    expect(told.at(-1)).toMatchObject({ type: 'set-text', text: before, answers: { session: session(), n: inputs } });
    await pageStep('redo', before);
    expect(heading().value).toBe('One two');
    await typingEnds();
    await fromPage({ type: 'history', step: 'undo' });
    expect(heading().value).toBe(before);
    expect(await shortcut(document.body, { shiftKey: true, key: 'Z' })).toBe(true);
    expect(heading().value).toBe('One two');
    expect(await shortcut(q('.ed-live-width'))).toBe(true);
    expect(heading().value).toBe(before);
    await shortcut(document.body, { key: 'y', code: 'KeyY' });
    expect(await shortcut(q('.ed-title'))).toBe(false);
    expect(heading().value).toBe('One two');
  } finally {
    await page.unmount();
  }
});

test('the shortcut leaves a contenteditable control outside the body editor its own undo', async () => {
  phone(false);
  const page = await mount('visual');
  try {
    await pageSelect('hero', 'heading');
    await typed('Typed');
    await typingEnds();
    const note = document.body.appendChild(document.createElement('div'));
    note.contentEditable = 'true';
    const word = note.appendChild(document.createElement('b'));
    expect(await shortcut(word)).toBe(false);
    expect(heading().value).toBe('Typed');
  } finally {
    await page.unmount();
  }
});

test('the end or the input of an earlier typing in the same field does not touch the newer one', async () => {
  phone(false);
  const page = await mount('visual');
  try {
    await pageSelect('hero', 'heading');
    const first = session();
    if (typeof first !== 'string') throw new Error('no typing');
    await pageSelect('hero', 'heading');
    expect(session()).not.toBe(first);
    const before = heading().value;
    await typed('Earlier', 'hero', 'heading', first);
    expect(heading().value).toBe(before);
    await typingEnds(first);
    await typed('Kept');
    expect(heading().value).toBe('Kept');
  } finally {
    await page.unmount();
  }
});

test('typing in the form shows on the page with no request', async () => {
  phone(false);
  const page = await mount('visual');
  try {
    await fromPage({ type: 'ready' });
    const sent = puts.length;
    await type(heading(), 'From the form');
    expect(told.at(-1)).toEqual({ sill: 'live-edit', v: 1, type: 'set-text', key: 'hero', field: 'heading', text: 'From the form' });
    expect(puts).toHaveLength(sent);
  } finally {
    await page.unmount();
  }
});

for (const [where, view, small] of [['on a phone', 'visual', true], ['in the form view', 'form', false]] as const) {
  test(`${where} a click on the page's text focuses the form field instead`, async () => {
    phone(small);
    const page = await mount(view);
    try {
      if (view === 'form') await click(q('.ed-top-live'));
      await settle();
      await pageSelect('hero', 'heading');
      expect(document.activeElement).toBe(heading());
      expect(told).not.toContainEqual(expect.objectContaining({ type: 'edit-text' }));
    } finally {
      await page.unmount();
    }
  });
}

// ---- the page's own edit layer and the editor, joined (#786) ------------------------------

// Runs the real edit layer in this window as the framed page. Messages wait in
// a queue each way until the test delivers them, so either side can act first.
async function joinPage(sections: string) {
  const toPage: unknown[] = [];
  const toAdmin: unknown[] = [];
  const pageWindow = { postMessage: (message: unknown) => void toPage.push(message) };
  const adminWindow = { postMessage: (message: unknown) => void toAdmin.push(message) };
  const frame = q<HTMLIFrameElement>('.ed-live-frame');
  Object.defineProperty(frame, 'contentWindow', { configurable: true, get: () => pageWindow });
  const site = document.body.appendChild(document.createElement('main'));
  site.innerHTML = sections;
  const real = Object.getOwnPropertyDescriptor(window, 'parent');
  Object.defineProperty(window, 'parent', { configurable: true, value: adminWindow });
  location.hash = new URL(frame.src).hash;
  const stopLiveEdit = startLiveEdit();
  if (real) Object.defineProperty(window, 'parent', real);
  else Reflect.deleteProperty(window, 'parent');
  const send = async (data: unknown, origin: string, from: unknown) => {
    const event = new MessageEvent('message', { origin, data });
    Object.defineProperty(event, 'source', { value: from });
    await act(async () => void window.dispatchEvent(event));
  };
  const admin = async (count = toAdmin.length) => {
    for (const message of toAdmin.splice(0, count)) await send(message, new URL(PREVIEW).origin, pageWindow);
    await settle();
  };
  const pageGets = async () => {
    for (const message of toPage.splice(0)) await send(message, location.origin, adminWindow);
  };
  const all = async () => {
    while (toAdmin.length + toPage.length > 0) {
      await admin();
      await pageGets();
    }
  };
  const area = () => q('[data-sill-typing]');
  await all();
  return {
    admin,
    pageGets,
    all,
    area,
    enter: (html: string) => {
      area().innerHTML = html;
      area().dispatchEvent(new Event('input', { bubbles: true }));
    },
    key: (key: string, init: KeyboardEventInit = {}) => void area().dispatchEvent(new KeyboardEvent('keydown', { key, bubbles: true, cancelable: true, ...init })),
    leave: () => send({ sill: 'live-edit', v: 1, type: 'select', key: null, edit: false }, location.origin, adminWindow),
    stop: stopLiveEdit,
  };
}
const HERO = '<section data-sill-section="hero" data-sill-type="sectionHero"><h1 data-sill-field="heading"></h1><p data-sill-field="subheading" data-sill-multiline="true"></p></section>';
const CTRL_Z = { code: 'KeyZ', ctrlKey: true };
const typingNow = () => document.querySelector('[data-sill-typing]');

async function joined(run: (page: Awaited<ReturnType<typeof joinPage>>, title: HTMLElement) => Promise<void>) {
  phone(false);
  const editor = await mount('visual');
  try {
    const page = await joinPage(HERO);
    try {
      await run(page, q('main [data-sill-field="heading"]'));
      await page.leave();
    } finally {
      page.stop();
    }
  } finally {
    await editor.unmount();
  }
}

test('text typed and ended with Enter before the answer to a second quick click is kept', () =>
  joined(async (page, title) => {
    title.click();
    title.click();
    await page.admin(1);
    await page.pageGets();
    page.enter('Typed');
    page.key('Enter');
    await page.all();
    expect(heading().value).toBe('Typed');
    expect(title.textContent).toBe('Typed');
    expect(typingNow()).toBeNull();
  }));

test('of clicks on one field, another and the first again, the last one starts the typing', () =>
  joined(async (page, title) => {
    title.click();
    q('main [data-sill-field="subheading"]').click();
    title.click();
    await page.admin(1);
    await page.pageGets();
    // The answer to the first click: typing now would be lost to the later ones.
    expect(typingNow()).toBeNull();
    await page.all();
    page.enter('Typed');
    page.key('Enter');
    await page.all();
    expect(heading().value).toBe('Typed');
    expect(title.textContent).toBe('Typed');
    expect(typingNow()).toBeNull();
  }));

for (const end of ['goes on', 'ends with Enter'] as const) {
  test(`a key pressed after undo, before the page has the answer, goes into the restored text when typing ${end}`, () =>
    joined(async (page, title) => {
      const before = heading().value;
      title.click();
      await page.all();
      page.enter(`${before}B`);
      await page.all();
      page.key('z', CTRL_Z);
      page.enter(`${before}BC`);
      if (end === 'ends with Enter') page.key('Enter');
      await page.all();
      expect(heading().value).toBe(`${before}C`);
      expect(title.textContent).toBe(`${before}C`);
      if (end === 'ends with Enter') return;
      // The page has the answer now, so what it sends next is taken as it is.
      page.enter(`${before}CD`);
      await page.all();
      expect(heading().value).toBe(`${before}CD`);
      page.key('z', CTRL_Z);
      await page.all();
      expect(heading().value).toBe(before);
      expect(title.textContent).toBe(before);
    }));
}

test('two keys after undo, in different places and before the answer, both go into the restored text', () =>
  joined(async (page, title) => {
    const before = heading().value;
    title.click();
    await page.all();
    page.enter(`${before}B`);
    await page.all();
    page.key('z', CTRL_Z);
    await page.admin();
    page.enter(`${before}BC`);
    await page.admin();
    page.enter(`X${before}BC`);
    await page.admin();
    await page.all();
    expect(heading().value).toBe(`X${before}C`);
    expect(title.textContent).toBe(`X${before}C`);
  }));

test('undo, a key and undo again, all before the first answer, leave the restored text', () =>
  joined(async (page, title) => {
    const before = heading().value;
    title.click();
    await page.all();
    page.enter(`${before}B`);
    await page.all();
    page.key('z', CTRL_Z);
    page.enter(`${before}BC`);
    page.key('z', CTRL_Z);
    await page.all();
    expect(heading().value).toBe(before);
    expect(title.textContent).toBe(before);
    page.enter(`${before}D`);
    await page.all();
    expect(heading().value).toBe(`${before}D`);
  }));


test('a key typed fast after an acknowledged undo and a delayed redo keeps the redone text', () =>
  joined(async (page, title) => {
    await type(heading(), 'A');
    title.click();
    await page.all();
    page.enter('AB');
    await page.all();
    expect(heading().value).toBe('AB');

    page.key('z', CTRL_Z);
    await page.all();
    expect(heading().value).toBe('A');
    expect(title.textContent).toBe('A');

    page.key('z', { ...CTRL_Z, shiftKey: true });
    // The admin takes the redo, but its answer has not reached the page yet.
    await page.admin();
    expect(heading().value).toBe('AB');
    expect(title.textContent).toBe('A');

    page.enter('AC');
    await page.all();
    expect(heading().value).toBe('ABC');
    expect(title.textContent).toBe('ABC');
  }));

test('an undo in the admin is not overridden by a key the page sent just before it', () =>
  joined(async (page, title) => {
    const before = heading().value;
    title.click();
    await page.all();
    page.enter(`${before}B`);
    await page.all();
    page.enter(`${before}BC`);
    await click(historyButton('Undo'));
    await page.all();
    expect(heading().value).toBe(before);
    expect(title.textContent).toBe(before);
  }));

test("typing past a field's length limit is cut in the form and on the page, and cannot grow it", async () => {
  phone(false);
  const comparison = {
    ...section('sectionComparison', 'cmp'),
    rows: [{ label: 'A feature', cells: [{ value: 'text', text: 'x' }, { value: 'no' }] }],
  };
  const editor = await mount('visual', { ...entry, body: [comparison] });
  try {
    const page = await joinPage('<section data-sill-section="cmp" data-sill-type="sectionComparison"><span data-sill-field="rows.0.cells.0.text">x</span></section>');
    try {
      const marked = q('main [data-sill-field="rows.0.cells.0.text"]');
      marked.click();
      await page.all();
      page.enter('a'.repeat(125));
      await page.all();
      const field = q<HTMLInputElement>('.sec-host[data-key="cmp"] [data-field="rows.0.cells.0.text"]');
      expect([...field.value]).toHaveLength(120);
      expect([...(marked.textContent ?? '')]).toHaveLength(120);
      page.enter(`${'a'.repeat(120)}b`);
      await page.all();
      expect([...field.value]).toHaveLength(120);
      expect(field.value.endsWith('b')).toBe(false);
      await page.leave();
    } finally {
      page.stop();
    }
  } finally {
    await editor.unmount();
  }
});

test('several lines typed on the page save the same body as the same lines typed in the form', async () => {
  const field = () => q<HTMLTextAreaElement>('.sec-host[data-key="hero"] [data-field="subheading"]');
  phone(false);
  const form = await mount('form');
  await type(field(), 'a\n\nb\nc\n');
  const byForm = await save();
  await form.unmount();
  document.body.innerHTML = '';
  localStorage.clear();
  await joined(async (page) => {
    q('main [data-sill-field="subheading"]').click();
    await page.all();
    // What Chromium and WebKit leave after a, Enter, Enter, b, a paste of "\nc" and Enter.
    page.enter('a\n\nb<div>c</div><div><br></div>');
    page.key('Escape');
    await page.all();
    expect(field().value).toBe('a\n\nb\nc\n');
    expect(await save()).toEqual(byForm);
  });
});

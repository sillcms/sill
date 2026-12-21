/// <reference types="bun" />
import '../test-dom';
import { expect, test } from 'bun:test';
import { startLiveEdit } from '../../../web/src/scripts/live-edit';

// The page's edit layer (web/src/scripts/live-edit.ts) run in a DOM whose
// parent window is a stub admin.

const ORIGIN = 'http://localhost';
const TOKEN = '0123456789abcdef0123456789abcdef';
const posts: unknown[] = [];
const fakeParent = { postMessage: (m: unknown) => posts.push(m) };
Object.defineProperty(window, 'parent', { configurable: true, value: fakeParent });
Object.defineProperty(location, 'hash', { configurable: true, value: `#sill-admin=${encodeURIComponent(ORIGIN)}&sill-token=${TOKEN}` });
if (!('ResizeObserver' in globalThis)) {
  class Stub {
    observe() {}
    unobserve() {}
    disconnect() {}
  }
  Object.defineProperty(globalThis, 'ResizeObserver', { configurable: true, value: Stub });
}

document.body.innerHTML = ['hero', 'cards', 'cta'].map((k) => `<section data-sill-section="${k}" data-sill-type="sectionHero"><h2>${k}</h2></section>`).join('');
startLiveEdit();

const root = () => {
  const shadow = document.querySelector('sill-live-edit')?.shadowRoot;
  if (!shadow) throw new Error('no edit layer');
  return shadow;
};
const buttons = () => [...root().querySelectorAll<HTMLButtonElement>('[role=toolbar] button')];
const frames = () => new Promise((resolve) => requestAnimationFrame(() => resolve(null)));

async function adminSelect(key: string | null) {
  const event = new MessageEvent('message', { data: { sill: 'live-edit', v: 1, type: 'select', key, edit: true }, origin: ORIGIN });
  Object.defineProperty(event, 'source', { value: fakeParent });
  window.dispatchEvent(event);
  await frames();
  await frames();
}

test('the first section leaves an enabled toolbar button in the tab order', async () => {
  await adminSelect('hero');
  const [up] = buttons();
  expect(up?.disabled).toBe(true);
  const stops = buttons().filter((b) => b.tabIndex === 0);
  expect(stops).toHaveLength(1);
  expect(stops[0]?.disabled).toBe(false);
  await adminSelect('cards');
  const later = buttons().filter((b) => b.tabIndex === 0);
  expect(later).toHaveLength(1);
  expect(later[0]?.disabled).toBe(false);
  await adminSelect('cta');
  expect(buttons().filter((b) => b.tabIndex === 0 && !b.disabled)).toHaveLength(1);
});

test('the layer leaves no style attribute on any element', async () => {
  await adminSelect('cards');
  document.querySelector('section')?.dispatchEvent(new Event('pointerover', { bubbles: true }));
  await frames();
  expect(document.querySelectorAll('[style]')).toHaveLength(0);
  expect(root().querySelectorAll('[style]')).toHaveLength(0);
  expect(root().adoptedStyleSheets.length).toBeGreaterThan(1);
});

test('a click on a marked field sends its path and where it sits; one beside it sends the section only', async () => {
  await adminSelect('cta');
  const section = document.querySelector('[data-sill-section="cta"]');
  const link = document.createElement('a');
  link.href = '/go/';
  link.dataset.sillField = 'button.text';
  link.getBoundingClientRect = () => new DOMRect(10, 20, 80, 30);
  section?.append(link);
  try {
    link.click();
    expect(posts.at(-1)).toMatchObject({ type: 'select', key: 'cta', field: 'button.text', rect: { x: 10, y: 20, width: 80, height: 30 } });
    // The admin's popover closed: the document gets focus, and the layer moves it to the field.
    expect(document.activeElement).toBe(document.body);
    window.dispatchEvent(new Event('focus'));
    expect(document.activeElement).toBe(link);
    link.blur();
    section?.querySelector('h2')?.click();
    window.dispatchEvent(new Event('focus'));
    expect(document.activeElement).toBe(document.body);
    expect(posts.at(-1)).toEqual({ sill: 'live-edit', v: 1, token: TOKEN, type: 'select', key: 'cta' });
  } finally {
    link.remove();
  }
});

test('every message the layer sends carries the token', () => {
  expect(posts.length).toBeGreaterThan(0);
  for (const post of posts) expect(post).toMatchObject({ sill: 'live-edit', token: TOKEN });
});

// ---- swap (#784) ----------------------------------------------------------------------

async function adminSwap(key: string) {
  const event = new MessageEvent('message', { data: { sill: 'live-edit', v: 1, type: 'swap', key }, origin: ORIGIN });
  Object.defineProperty(event, 'source', { value: fakeParent });
  window.dispatchEvent(event);
  for (let i = 0; i < 5; i++) await new Promise((resolve) => setTimeout(resolve, 0));
  await frames();
}

async function withFetch(answer: (url: string) => Promise<Response>, run: (asked: string[]) => Promise<void>) {
  const real = globalThis.fetch;
  const asked: string[] = [];
  globalThis.fetch = Object.assign(async (input: RequestInfo | URL) => {
    asked.push(String(input));
    return answer(String(input));
  }, { preconnect: real.preconnect });
  try {
    await run(asked);
  } finally {
    globalThis.fetch = real;
  }
}

const swapFailed = (key: string) => posts.filter((p) => typeof p === 'object' && p !== null && 'type' in p && p.type === 'swap-failed' && 'key' in p && p.key === key);

test('a swap redraws that section only: the other sections keep their nodes and the page keeps its scroll', async () => {
  await adminSelect('cards');
  const [hero, cards, cta] = [...document.querySelectorAll('[data-sill-section]')];
  window.scrollTo(0, 120);
  const scrolled = window.scrollY;
  await withFetch(
    async () => new Response('<link rel="stylesheet" href="/x.css"><section data-sill-section="cards" data-sill-type="sectionCards"><h2>New cards</h2></section>'),
    async (asked) => {
      await adminSwap('cards');
      expect(asked).toHaveLength(1);
      expect(new URL(asked[0] ?? '').pathname).toBe(`${location.pathname.replace(/\/?$/, '/')}section/cards/`);
    },
  );
  const now = [...document.querySelectorAll('[data-sill-section]')];
  expect(now[0]).toBe(hero);
  expect(now[2]).toBe(cta);
  expect(now[1]).not.toBe(cards);
  expect(now[1]?.textContent).toBe('New cards');
  expect(document.querySelectorAll('link[href="/x.css"]')).toHaveLength(0);
  expect(window.scrollY).toBe(scrolled);
  expect(swapFailed('cards')).toHaveLength(0);
  // The new node is still selectable from the keyboard while editing is on.
  expect(now[1]?.getAttribute('tabindex')).toBe('0');
});

test('a swap keeps keyboard focus on the section that had it, and leaves focus elsewhere alone', async () => {
  await adminSelect('cards');
  const old = document.querySelector<HTMLElement>('[data-sill-section="cards"]');
  old?.focus();
  expect(document.activeElement).toBe(old);
  const answer = async () => new Response('<section data-sill-section="cards" data-sill-type="sectionCards"><h2>New</h2></section>');
  await withFetch(answer, () => adminSwap('cards'));
  const next = document.querySelector<HTMLElement>('[data-sill-section="cards"]');
  expect(next).not.toBe(old);
  expect(document.activeElement).toBe(next);
  // With focus on another section, the swap does not take it.
  const other = document.querySelector<HTMLElement>('[data-sill-section="cta"]');
  other?.focus();
  expect(document.activeElement).toBe(other);
  await withFetch(answer, () => adminSwap('cards'));
  expect(document.activeElement).toBe(other);
});

test('a swap that fails on the network, with a 4xx or without the section, asks the admin to reload', async () => {
  const before = [...document.querySelectorAll('[data-sill-section]')];
  await withFetch(() => Promise.reject(new TypeError('offline')), () => adminSwap('hero'));
  expect(swapFailed('hero')).toHaveLength(1);
  await withFetch(async () => new Response('', { status: 404 }), () => adminSwap('hero'));
  expect(swapFailed('hero')).toHaveLength(2);
  await withFetch(async () => new Response('<section data-sill-section="other"></section>'), () => adminSwap('hero'));
  expect(swapFailed('hero')).toHaveLength(3);
  expect([...document.querySelectorAll('[data-sill-section]')]).toEqual(before);
});

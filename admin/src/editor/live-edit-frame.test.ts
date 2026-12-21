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

test('every message the layer sends carries the token', () => {
  expect(posts.length).toBeGreaterThan(0);
  for (const post of posts) expect(post).toMatchObject({ sill: 'live-edit', token: TOKEN });
});

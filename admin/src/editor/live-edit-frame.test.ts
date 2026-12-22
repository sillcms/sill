/// <reference types="bun" />
import '../test-dom';
import { afterAll, expect, test } from 'bun:test';
import { sectionURL, startLiveEdit } from '../../../web/src/scripts/live-edit';
import { readText } from '../../../web/src/scripts/live-edit-text';

// The page's edit layer (web/src/scripts/live-edit.ts) run in a DOM whose
// parent window is a stub admin.

const ORIGIN = 'http://localhost';
const TOKEN = '0123456789abcdef0123456789abcdef';
const posts: unknown[] = [];
const fakeParent = { postMessage: (m: unknown) => posts.push(m) };
const parentBefore = Object.getOwnPropertyDescriptor(window, 'parent');
const hashBefore = Object.getOwnPropertyDescriptor(location, 'hash');
const hashText = location.hash;
const bodyBefore = document.body.innerHTML;
Object.defineProperty(window, 'parent', { configurable: true, value: fakeParent });
Object.defineProperty(location, 'hash', { configurable: true, value: `#sill-admin=${encodeURIComponent(ORIGIN)}&sill-token=${TOKEN}` });
afterAll(() => {
  stopLiveEdit();
  if (parentBefore) Object.defineProperty(window, 'parent', parentBefore);
  else Object.defineProperty(window, 'parent', { configurable: true, value: window });
  if (hashBefore) Object.defineProperty(location, 'hash', hashBefore);
  else Reflect.deleteProperty(location, 'hash');
  if (location.hash !== hashText) location.hash = hashText;
  document.body.innerHTML = bodyBefore;
});
if (!('ResizeObserver' in globalThis)) {
  class Stub {
    observe() {}
    unobserve() {}
    disconnect() {}
  }
  Object.defineProperty(globalThis, 'ResizeObserver', { configurable: true, value: Stub });
}

document.body.innerHTML = ['hero', 'cards', 'cta'].map((k) => `<section data-sill-section="${k}" data-sill-type="sectionHero"><h2>${k}</h2></section>`).join('');
const stopLiveEdit = startLiveEdit();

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

test('a section drawing is under the preview address whether that address ends in a slash or not', () => {
  expect(sectionURL('https://site.test/preview/lp_token/', 'cards').pathname).toBe('/preview/lp_token/section/cards/');
  expect(sectionURL('https://site.test/preview/lp_token', 'cards').pathname).toBe('/preview/lp_token/section/cards/');
  expect(sectionURL('https://site.test/preview/lp_token/#sill-admin=x', 'cards').hash).toBe('');
});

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

test('leaving the page tells the admin at once, with the token', () => {
  window.dispatchEvent(new Event('pagehide'));
  expect(posts.at(-1)).toEqual({ sill: 'live-edit', v: 1, token: TOKEN, type: 'leaving' });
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
  expect(scrolled).toBe(120);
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


test('a swap keeps keyboard focus on the replacement of the focused field', async () => {
  await adminSelect('cards');
  const old = document.querySelector<HTMLElement>('[data-sill-section="cards"]');
  old?.insertAdjacentHTML('beforeend', '<h2 data-sill-field="heading">Old</h2>');
  const field = old?.querySelector<HTMLElement>('[data-sill-field="heading"]');
  if (!field) throw new Error('no field');
  field.tabIndex = 0;
  field.focus();
  expect(document.activeElement).toBe(field);
  await withFetch(
    async () => new Response('<section data-sill-section="cards" data-sill-type="sectionCards"><h2 data-sill-field="heading">New</h2></section>'),
    () => adminSwap('cards'),
  );
  const replacement = document.querySelector<HTMLElement>('[data-sill-section="cards"] [data-sill-field="heading"]');
  expect(replacement).not.toBe(field);
  expect(document.activeElement).toBe(replacement);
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

// ---- typing (#786) --------------------------------------------------------------------

// The id of the click that started the last typing.
let session = '';
const LATER = 'b'.repeat(32);
async function adminSend(data: Record<string, unknown>) {
  const event = new MessageEvent('message', { data: { sill: 'live-edit', v: 1, ...data }, origin: ORIGIN });
  Object.defineProperty(event, 'source', { value: fakeParent });
  window.dispatchEvent(event);
  await frames();
}
const last = (type: string) => posts.filter((p) => typeof p === 'object' && p !== null && 'type' in p && p.type === type).at(-1);
const clickId = () => {
  const click = last('select');
  if (typeof click !== 'object' || click === null || !('session' in click) || typeof click.session !== 'string') throw new Error('no click');
  return click.session;
};
const area = () => {
  const el = document.querySelector<HTMLElement>('[data-sill-typing]');
  if (!el) throw new Error('nothing is being typed in');
  return el;
};
const key = (name: string, init: KeyboardEventInit = {}) => area().dispatchEvent(new KeyboardEvent('keydown', { key: name, bubbles: true, cancelable: true, ...init }));
const input = (text: string) => {
  area().textContent = text;
  area().dispatchEvent(new Event('input', { bubbles: true }));
};
// Draws a hero section of its own and starts typing in one of its fields.
async function typeIn(html: string, field: string, text: string) {
  document.querySelector('[data-sill-section="typed"]')?.remove();
  document.body.insertAdjacentHTML('beforeend', `<section data-sill-section="typed" data-sill-type="sectionHero">${html}</section>`);
  await adminSelect('typed');
  document.querySelector<HTMLElement>(`[data-sill-section="typed"] [data-sill-field="${field}"]`)?.click();
  session = clickId();
  await adminSend({ type: 'edit-text', key: 'typed', field, text, session });
}
const answer = (text: string, n: number, id = session) => adminSend({ type: 'set-text', key: 'typed', field: 'heading', text, answers: { session: id, n } });
const HEADING = '<h2 id="t" data-sill-field="heading">Old</h2>';

test('Enter on a marked field starts typing in it by keyboard, and Escape gives it focus back', async () => {
  document.querySelector('[data-sill-section="typed"]')?.remove();
  document.body.insertAdjacentHTML('beforeend', `<section data-sill-section="typed" data-sill-type="sectionHero">${HEADING}</section>`);
  await adminSend({ type: 'select', key: null, edit: false });
  await adminSelect('typed');
  const heading = document.querySelector<HTMLElement>('[data-sill-section="typed"] [data-sill-field="heading"]');
  if (!heading) throw new Error('no heading');
  expect(heading.tabIndex).toBe(0);
  heading.focus();
  expect(document.activeElement).toBe(heading);
  const before = posts.length;
  heading.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true }));
  expect(posts.slice(before)).toMatchObject([{ type: 'select', key: 'typed', field: 'heading' }]);
  session = clickId();
  await adminSend({ type: 'edit-text', key: 'typed', field: 'heading', text: 'Old', session });
  expect(document.activeElement).toBe(area());
  expect(area().getAttribute('aria-label')).toBe('Heading');
  input('New');
  key('Escape');
  expect(document.activeElement).toBe(heading);
});

test('typing sends the whole text after each input, and Enter ends it and gives the element back', async () => {
  await typeIn(HEADING, 'heading', 'Old');
  expect(area().id).toBe('t');
  input('Olde');
  expect(last('input')).toEqual({ sill: 'live-edit', v: 1, token: TOKEN, type: 'input', key: 'typed', field: 'heading', text: 'Olde', session, n: 1, seen: 0 });
  key('Enter');
  expect(document.querySelector('[data-sill-typing]')).toBeNull();
  expect(document.querySelector('#t')?.outerHTML).toBe('<h2 id="t" data-sill-field="heading">Olde</h2>');
  expect(last('edit-end')).toMatchObject({ key: 'typed', field: 'heading', session });
  expect(document.activeElement).toBe(document.querySelector('#t'));
});

test('Escape ends typing and keeps the text and the selection; a multi-line field takes Enter', async () => {
  await typeIn('<p data-sill-field="subheading" data-sill-multiline="true">Old</p>', 'subheading', 'Old');
  input('New');
  key('Enter');
  expect(area().textContent).toBe('New');
  const selects = posts.length;
  key('Escape');
  expect(document.querySelector('[data-sill-typing]')).toBeNull();
  expect(document.querySelector('[data-sill-field="subheading"]')?.textContent).toBe('New');
  expect(posts.slice(selects)).toMatchObject([{ type: 'edit-end' }]);
});

test('Enter and Escape that belong to an input method do not end typing, and the admin waits for its word', async () => {
  await typeIn(HEADING, 'heading', 'Old');
  area().dispatchEvent(new Event('compositionstart'));
  key('Enter', { isComposing: true });
  key('Escape', { isComposing: true });
  input('に');
  await answer('Old', 1);
  expect(area().textContent).toBe('に');
  area().dispatchEvent(new Event('compositionend'));
  await answer('Old', 2);
  expect(area().textContent).toBe('Old');
  key('Enter');
});

test('a correction typed over a composition reaches the admin, past an answer held for the word', async () => {
  await typeIn(HEADING, 'heading', 'Old');
  area().dispatchEvent(new Event('compositionstart'));
  input('n');
  await answer('Old', 1);
  input('に');
  input('二');
  area().dispatchEvent(new Event('compositionend'));
  expect(area().textContent).toBe('二');
  expect(last('input')).toMatchObject({ text: '二', n: 4, seen: 0 });
  await answer('二', 4);
  expect(area().textContent).toBe('二');
  key('Enter');
});

test('a cancelled composition leaves the field text unchanged and typing still active', async () => {
  await typeIn(HEADING, 'heading', 'Old');
  area().dispatchEvent(new Event('compositionstart'));
  area().textContent = 'Old';
  area().dispatchEvent(new Event('compositionend'));
  expect(area().textContent).toBe('Old');
  expect(last('input')).toMatchObject({ text: 'Old', n: 1 });
  input('New');
  expect(last('input')).toMatchObject({ text: 'New', n: 2 });
  key('Enter');
});

test('a paste inserts the plain text only, on one line in a single-line field', async () => {
  await typeIn(HEADING, 'heading', 'Old');
  const inserted: unknown[] = [];
  Object.defineProperty(document, 'execCommand', { configurable: true, value: (...args: unknown[]) => inserted.push(args) > 0 });
  const paste = new Event('paste', { bubbles: true, cancelable: true });
  Object.defineProperty(paste, 'clipboardData', { value: { getData: (type: string) => (type === 'text/plain' ? 'a\r\nb' : '<b>a</b>') } });
  area().dispatchEvent(paste);
  expect(paste.defaultPrevented).toBe(true);
  expect(inserted).toEqual([['insertText', false, 'a b']]);
  key('Enter');
});

test('a section is not redrawn while it is typed in, and is once typing ends', async () => {
  await typeIn(HEADING, 'heading', 'Old');
  const el = area();
  input('Newer');
  await withFetch(
    async () => new Response('<section data-sill-section="typed" data-sill-type="sectionHero"><h2 data-sill-field="heading">Older draft</h2></section>'),
    async (asked) => {
      await adminSwap('typed');
      expect(asked).toHaveLength(0);
      expect(area()).toBe(el);
      key('Enter');
      await new Promise((resolve) => setTimeout(resolve, 600));
      expect(asked).toHaveLength(1);
    },
  );
  const now = document.querySelector('[data-sill-section="typed"] h2');
  expect(now).not.toBe(el);
  // The server drew a draft older than what was typed.
  expect(now?.textContent).toBe('Newer');
});

test('set-text shows the form text as text, inside the link of a linked title', async () => {
  await typeIn('<h3 data-sill-field="cards.0.title"><a href="/x">Old</a></h3>', 'cards.0.title', 'Old');
  expect(area().nodeName).toBe('A');
  await adminSelect(null);
  expect(document.querySelector('[data-sill-typing]')).toBeNull();
  await adminSend({ type: 'set-text', key: 'typed', field: 'cards.0.title', text: '<i>New</i>' });
  expect(document.querySelector('[data-sill-field="cards.0.title"]')?.innerHTML).toBe('<a href="/x">&lt;i&gt;New&lt;/i&gt;</a>');
});

test('edit-text for a field the editor did not click starts nothing', async () => {
  await typeIn(HEADING, 'heading', 'Old');
  key('Enter');
  await adminSend({ type: 'edit-text', key: 'hero', field: 'heading', text: 'x', session: LATER });
  expect(document.querySelector('[data-sill-typing]')).toBeNull();
  expect(last('edit-end')).toMatchObject({ key: 'hero', field: 'heading', session: LATER });
});

test('an answer to an earlier input never replaces what was typed after it', async () => {
  await typeIn(HEADING, 'heading', 'Old');
  input('Far too long');
  input('Short');
  await answer('Far too l', 1);
  expect(area().textContent).toBe('Short');
  await answer('Shor', 2, LATER);
  expect(area().textContent).toBe('Short');
  await answer('Shor', 2);
  expect(area().textContent).toBe('Shor');
  input('Shore');
  key('Enter');
  // Late answers count after the typing has ended, too.
  await answer('Shor', 2);
  expect(document.querySelector('#t')?.textContent).toBe('Shore');
  await answer('Sho', 3);
  expect(document.querySelector('#t')?.textContent).toBe('Sho');
});

test('a click on another field ends the typing before the admin hears of the click', async () => {
  await typeIn(`${HEADING}<p data-sill-field="subheading">Sub</p>`, 'heading', 'Old');
  input('Older');
  const from = posts.length;
  document.querySelector<HTMLElement>('[data-sill-section="typed"] [data-sill-field="subheading"]')?.click();
  expect(posts.slice(from)).toMatchObject([{ type: 'edit-end', field: 'heading', session }, { type: 'select', field: 'subheading' }]);
  expect(clickId()).not.toBe(session);
});

test('an input says which answer its text includes, and one that came during a word counts only when shown', async () => {
  await typeIn(HEADING, 'heading', 'Old');
  input('Olds');
  await answer('Old', 1);
  input('Oldt');
  expect(last('input')).toMatchObject({ n: 2, seen: 1 });
  area().dispatchEvent(new Event('compositionstart'));
  input('Oldに');
  await answer('Old', 3);
  area().dispatchEvent(new Event('compositionend'));
  expect(last('input')).toMatchObject({ text: 'Oldに', n: 4, seen: 1 });
  key('Enter');
});

test('undo and redo on the page go to the admin, while typing and after it', async () => {
  await typeIn(HEADING, 'heading', 'Old');
  input('New');
  const from = posts.length;
  expect(key('z', { ctrlKey: true })).toBe(false);
  expect(key('Z', { ctrlKey: true, shiftKey: true })).toBe(false);
  key('Escape');
  const press = (el: Element) => el.dispatchEvent(new KeyboardEvent('keydown', { key: 'z', metaKey: true, bubbles: true, cancelable: true }));
  const section = document.querySelector('[data-sill-section="typed"]');
  if (!section) throw new Error('no section');
  expect(press(section)).toBe(false);
  expect(posts.slice(from)).toMatchObject([{ type: 'history', step: 'undo', from: { session, n: 2, seen: 0, text: 'New' } }, { type: 'history', step: 'redo', from: { n: 3 } }, { type: 'edit-end' }, { type: 'history', step: 'undo' }]);
  // A search box on the page keeps its own undo.
  const box = section.appendChild(document.createElement('input'));
  const before = posts.length;
  expect(press(box)).toBe(true);
  expect(posts).toHaveLength(before);
});

// What Chromium's plaintext-only editing leaves in the element, and the
// text a form field holds after the same keys.
for (const [did, html, text] of [
  ['Enter at the end', 'a\n\n', 'a\n'],
  ['Enter twice at the end', 'a\n\n\n', 'a\n\n'],
  ['a blank line, then text', 'a\n\nb', 'a\n\nb'],
  ['Backspace over the last line', 'a\n<br>', 'a\n'],
  ['Backspace over the last break', 'a<br>', 'a'],
  ['Enter, then Backspace', 'a\n', 'a'],
  ['Backspace over everything', '<br>', ''],
  ['a paste with a blank line', 'ax<div>y</div><div><br></div><div>z</div>', 'ax\ny\n\nz'],
  ['a paste that ends in a break', 'aq<div><br></div>', 'aq\n'],
  ['a paste before other text', 'ax<div>y</div><div>b</div>', 'ax\ny\nb'],
  ['one empty block between two lines', 'a<div><br></div><div>b</div>', 'a\n\nb'],
] as const) {
  test(`a multi-line field after ${did} sends the text a form would hold`, async () => {
    await typeIn('<p data-sill-field="subheading" data-sill-multiline="true">Old</p>', 'subheading', 'Old');
    area().innerHTML = html;
    area().dispatchEvent(new Event('input', { bubbles: true }));
    expect(last('input')).toMatchObject({ text });
    // Showing that text again changes nothing in it.
    await adminSend({ type: 'set-text', key: 'typed', field: 'subheading', text: `${text}!`, answers: { session, n: 1 } });
    await adminSend({ type: 'set-text', key: 'typed', field: 'subheading', text, answers: { session, n: 1 } });
    expect(readText(area())).toBe(text);
    key('Escape');
  });
}

test('disposing the layer removes its listeners, focus keys and typing stylesheet', async () => {
  await adminSelect('cards');
  const styles = document.adoptedStyleSheets.length;
  const sent = posts.length;
  stopLiveEdit();
  expect(document.querySelector('sill-live-edit')).toBeNull();
  expect(document.adoptedStyleSheets).toHaveLength(styles - 1);
  expect(document.querySelector('[data-sill-section]')?.hasAttribute('tabindex')).toBe(false);

  const section = document.querySelector('[data-sill-section="cards"]');
  if (!section) throw new Error('no section');
  const click = new MouseEvent('click', { bubbles: true, cancelable: true });
  section.dispatchEvent(click);
  expect(click.defaultPrevented).toBe(false);
  const event = new MessageEvent('message', { data: { sill: 'live-edit', v: 1, token: TOKEN, type: 'select', key: 'cards', edit: true }, origin: ORIGIN });
  Object.defineProperty(event, 'source', { value: fakeParent });
  window.dispatchEvent(event);
  section.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true }));
  expect(posts).toHaveLength(sent);
});

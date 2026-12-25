/// <reference types="bun" />
import '../test-dom';
import { afterAll, afterEach, expect, spyOn, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { Editor } from '@tiptap/core';
import { act, useState } from 'react';
import { createRoot } from 'react-dom/client';
import type { PTObject } from '../pt/convert';
import { toastManager } from '../toast';
import { BodyEditor } from './BodyEditor';
import { installEditorKeys } from './focus-mode';
import { sectionStylesQuery } from './section-styles';
import { SectionCard } from './SectionEditor';
import { moveSection, removeSection, sectionType } from './sections';

// Interaction tests: the real body editor with its section layer, mounted in happy-dom.

const noop = () => {};

const section = (type: string, key: string, extra: Record<string, unknown> = {}): PTObject => {
  const t = sectionType(type);
  if (!t) throw new Error(type);
  return { _type: type, _key: key, ...t.starter(), settings: { anchorId: `${t.anchor}-${key}` }, ...extra };
};
const para = (text: string): PTObject => ({
  _type: 'block',
  _key: `p-${text}`,
  style: 'normal',
  markDefs: [],
  children: [{ _type: 'span', _key: `s-${text}`, text, marks: [] }],
});

type ToastCall = { id?: string | undefined; actionProps?: { onClick?: unknown } | undefined };
const toasts: ToastCall[] = [];
const realAdd = toastManager.add;
const realClose = toastManager.close;
const closed: string[] = [];
toastManager.add = (opts) => {
  toasts.push(opts);
  return opts.id ?? '';
};
toastManager.close = (id) => {
  if (id) closed.push(id);
};

const cleanups: (() => Promise<void>)[] = [];
afterEach(async () => {
  for (const c of cleanups.splice(0)) await c();
  toasts.length = 0;
  closed.length = 0;
});
afterAll(() => {
  toastManager.add = realAdd;
  toastManager.close = realClose;
});

// Clicks Undo on the toast a delete showed.
async function toastUndo(id: string) {
  const onClick = toasts.find((t) => t.id === id)?.actionProps?.onClick;
  if (typeof onClick !== 'function') throw new Error(`no toast ${id}`);
  await act(async () => onClick());
}

async function mount(body: PTObject[]) {
  const host = document.createElement('div');
  document.body.append(host);
  const root = createRoot(host);
  const changes: PTObject[][] = [];
  let setEditable: (v: boolean) => void = noop;
  function Harness() {
    const [editable, set] = useState(true);
    setEditable = set;
    return (
      <BodyEditor
        initial={body}
        language={{ code: 'en', direction: 'ltr' }}
        defaultLanguage={{ code: 'en', direction: 'ltr' }}
        onChange={(b) => changes.push(b)}
        labelledBy="l"
        marks={[]}
        activeMark={null}
        onComment={noop}
        onMarkSelect={noop}
        editable={editable}
      />
    );
  }
  // The section picker reads the theme's styles; an empty list keeps it offline.
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  client.setQueryData(sectionStylesQuery.queryKey, { theme: 'starter', styles: {} });
  await act(async () =>
    root.render(
      <QueryClientProvider client={client}>
        <Harness />
      </QueryClientProvider>,
    ),
  );
  await settle();
  const dom = host.querySelector('.ProseMirror');
  const editor = dom && 'editor' in dom ? dom.editor : null;
  if (!(editor instanceof Editor)) throw new Error('no editor');
  cleanups.push(async () => {
    await act(async () => root.unmount());
    host.remove();
  });
  return {
    host,
    editor,
    changes,
    setEditable: async (v: boolean) => {
      await act(async () => setEditable(v));
      await settle();
    },
  };
}

const settle = () => act(async () => new Promise((resolve) => setTimeout(resolve, 0)));

const handles = (host: HTMLElement) => [...host.querySelectorAll<HTMLButtonElement>('.sec-handle')];
const button = (host: ParentNode, label: string) => {
  const b = [...host.querySelectorAll<HTMLButtonElement>('button')].find((el) => el.getAttribute('aria-label') === label || el.textContent?.trim() === label);
  if (!b) throw new Error(`no button ${label}`);
  return b;
};
const byLabel = (host: ParentNode, label: string) =>
  [...host.querySelectorAll<HTMLButtonElement>('button')].find((el) => el.getAttribute('aria-label') === label || el.textContent?.trim() === label) ?? null;

async function press(el: HTMLElement, key: string) {
  await act(async () => {
    el.dispatchEvent(new KeyboardEvent('keydown', { key, bubbles: true, cancelable: true }));
  });
  await settle();
}
async function click(el: HTMLElement) {
  await act(async () => el.click());
  await settle();
}
const keysOf = (editor: Editor) => {
  const out: string[] = [];
  editor.state.doc.forEach((n) => {
    const block = n.attrs.block;
    out.push(block && typeof block === 'object' && '_key' in block ? String(block._key) : `text:${n.textContent}`);
  });
  return out;
};

const page = () => [section('sectionHero', 'hero'), para('between'), section('sectionCards', 'cards'), section('sectionCta', 'cta')];

// ---- Escape and focus mode: a control in the editor that used Escape keeps it -------

function focusModeOn() {
  const exits: Array<boolean | undefined> = [];
  const stop = installEditorKeys({ focusMode: () => true, toggleFocusMode: (next) => exits.push(next), save: noop });
  cleanups.push(async () => stop());
  return exits;
}

test('Escape that cancels a keyboard lift does not also leave focus mode', async () => {
  const exits = focusModeOn();
  const { host } = await mount(page());
  const handle = handles(host)[0];
  if (!handle) throw new Error('no handle');
  handle.focus();
  await press(handle, ' ');
  await press(handle, 'ArrowDown');
  await press(document.activeElement instanceof HTMLElement ? document.activeElement : handle, 'Escape');
  expect(host.textContent).toContain('Move cancelled. Hero is back at position 1 of 3.');
  expect(exits).toEqual([]);
});

test('Escape that closes the slash menu does not also leave focus mode', async () => {
  const exits = focusModeOn();
  const { host, editor } = await mount([para('x')]);
  await act(async () => {
    editor.chain().focus().setTextSelection({ from: 1, to: 2 }).insertContent('/').run();
  });
  await settle();
  expect(host.querySelector('[role="listbox"]')).not.toBeNull();
  await act(async () => {
    editor.view.dom.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', keyCode: 27, bubbles: true, cancelable: true }));
  });
  await settle();
  expect(host.querySelector('[role="listbox"]')).toBeNull();
  expect(exits).toEqual([]);
});

test('Escape in the body text with no control open leaves focus mode', async () => {
  const exits = focusModeOn();
  const { editor } = await mount([para('words')]);
  await act(async () => {
    editor.commands.focus('end');
  });
  // ProseMirror reads keyCode, as browsers send it, to decide it captures Escape.
  await act(async () => {
    editor.view.dom.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', keyCode: 27, bubbles: true, cancelable: true }));
  });
  await settle();
  expect(exits).toEqual([false]);
});

// ---- 1 and 2: a keyboard lift is transient until it drops -----------------------------

test('Escape after a keyboard lift leaves the whole document, history and autosave untouched', async () => {
  const { host, editor, changes } = await mount(page());
  const before = JSON.stringify(editor.getJSON());
  const handle = handles(host)[0];
  if (!handle) throw new Error('no handle');
  handle.focus();
  await press(handle, ' ');
  await press(handle, 'ArrowDown');
  await press(handle, 'ArrowDown');
  // An autosave interval passes while the section is lifted.
  await act(async () => new Promise((resolve) => setTimeout(resolve, 50)));
  expect(changes.length).toBe(0);
  await press(document.activeElement instanceof HTMLElement ? document.activeElement : handle, 'Escape');
  expect(JSON.stringify(editor.getJSON())).toBe(before);
  expect(keysOf(editor)).toEqual(['hero', 'text:between', 'cards', 'cta']);
  expect(changes.length).toBe(0);
  expect(editor.can().undo()).toBe(false);
  expect(host.textContent).toContain('Move cancelled. Hero is back at position 1 of 3.');
});

test('a keyboard lift drops as one move: one change for autosave and one undo step', async () => {
  const { host, editor, changes } = await mount(page());
  const before = JSON.stringify(editor.getJSON());
  const handle = handles(host)[0];
  if (!handle) throw new Error('no handle');
  handle.focus();
  await press(handle, ' ');
  await press(handle, 'ArrowDown');
  await press(handle, 'ArrowDown');
  expect(changes.length).toBe(0);
  await press(document.activeElement instanceof HTMLElement ? document.activeElement : handle, ' ');
  expect(keysOf(editor)).toEqual(['text:between', 'cards', 'cta', 'hero']);
  expect(changes.length).toBe(1);
  expect(document.activeElement === handles(host)[2]).toBe(true);
  await act(async () => {
    editor.commands.undo();
  });
  expect(JSON.stringify(editor.getJSON())).toBe(before);
  expect(editor.can().undo()).toBe(false);
});

// ---- 3: the editor's own delete keys ask before removing a section with content ------------

test('Backspace on a selected section with content opens the confirmation instead of deleting it', async () => {
  const { host, editor } = await mount([section('sectionCards', 'cards', { heading: 'Our work' }), para('after')]);
  await act(async () => {
    editor.commands.setNodeSelection(0);
  });
  await act(async () => {
    editor.view.someProp('handleKeyDown', (f) => f(editor.view, new KeyboardEvent('keydown', { key: 'Backspace' })));
  });
  await settle();
  expect(keysOf(editor)).toEqual(['cards', 'text:after']);
  expect(document.body.textContent).toContain('Delete this Cards section?');
  await click(button(document.body, 'Delete section'));
  expect(keysOf(editor)).toEqual(['text:after']);
  expect(toasts.map((t) => t.id)).toContain('section-deleted-cards');
  expect(host.isConnected).toBe(true);
});

test('Backspace at the start of the paragraph after a section with content does not remove it unasked', async () => {
  const { editor } = await mount([section('sectionCards', 'cards', { heading: 'Our work' }), para('after')]);
  await act(async () => {
    editor.commands.setTextSelection(editor.state.doc.child(0).nodeSize + 1);
    editor.commands.joinBackward();
  });
  await settle();
  expect(keysOf(editor)).toEqual(['cards', 'text:after']);
  expect(document.body.textContent).toContain('Delete this Cards section?');
  await click(button(document.body, 'Keep it'));
  expect(keysOf(editor)).toEqual(['cards', 'text:after']);
});

test('the editor deletes an empty section, and undo of an added section still works', async () => {
  const { editor } = await mount([section('sectionCards', 'cards'), para('after')]);
  await act(async () => {
    editor.commands.setNodeSelection(0);
    editor.commands.deleteSelection();
  });
  expect(keysOf(editor)).toEqual(['text:after']);
  await act(async () => {
    editor.commands.undo();
  });
  expect(keysOf(editor)).toEqual(['cards', 'text:after']);
});

test('a pending delete confirmation deletes the section it asked about after the sections moved', async () => {
  const { editor } = await mount([section('sectionCards', 'cards', { heading: 'Our work' }), section('sectionCta', 'cta', { heading: 'Call us' }), para('after')]);
  await act(async () => {
    editor.commands.setNodeSelection(0);
  });
  await act(async () => {
    editor.view.someProp('handleKeyDown', (f) => f(editor.view, new KeyboardEvent('keydown', { key: 'Backspace' })));
  });
  await settle();
  expect(document.body.textContent).toContain('Delete this Cards section?');
  // Another change reorders the page while the dialog is open: the CTA now sits where Cards was.
  await act(async () => {
    const tr = moveSection(editor.state, 0, 1);
    if (tr) editor.view.dispatch(tr);
  });
  expect(keysOf(editor)).toEqual(['cta', 'cards', 'text:after']);
  await click(button(document.body, 'Delete section'));
  expect(keysOf(editor)).toEqual(['cta', 'text:after']);
});

test('a pending delete confirmation deletes nothing once its section left the document', async () => {
  const { editor } = await mount([section('sectionCards', 'cards', { heading: 'Our work' }), section('sectionCta', 'cta', { heading: 'Call us' }), para('after')]);
  await act(async () => {
    editor.commands.setNodeSelection(0);
  });
  await act(async () => {
    editor.view.someProp('handleKeyDown', (f) => f(editor.view, new KeyboardEvent('keydown', { key: 'Backspace' })));
  });
  await settle();
  expect(document.body.textContent).toContain('Delete this Cards section?');
  await act(async () => {
    editor.view.dispatch(removeSection(editor.state, 0));
  });
  expect(keysOf(editor)).toEqual(['cta', 'text:after']);
  await click(button(document.body, 'Delete section'));
  expect(keysOf(editor)).toEqual(['cta', 'text:after']);
});

// ---- 6: deleting the last section ------------------------------------------------------

test('deleting the only section focuses Add section, and the next added section gets focus', async () => {
  const { host, editor } = await mount([section('sectionCta', 'cta')]);
  await click(button(host, 'Delete Call to action'));
  expect(keysOf(editor)).toEqual(['text:']);
  const add = host.querySelector<HTMLElement>('.sec-add');
  expect(document.activeElement === add).toBe(true);
  if (!add) throw new Error('no add');
  await click(add);
  const item = [...document.querySelectorAll<HTMLElement>('.global-pick-item')].find((el) => el.firstElementChild?.textContent === 'Quote');
  if (!item) throw new Error('no Quote item');
  await click(item);
  expect(handles(host).length).toBe(1);
  expect(document.activeElement === handles(host)[0]).toBe(true);
});

// ---- 7: the toast's Undo after the body's own undo -----------------------------------------

test('the toast Undo does nothing once the body already restored the section, and keeps anchors unique', async () => {
  const { host, editor } = await mount([section('sectionCta', 'cta'), para('after')]);
  await click(button(host, 'Delete Call to action'));
  expect(keysOf(editor)).toEqual(['text:after']);
  await act(async () => {
    editor.commands.undo();
  });
  expect(keysOf(editor)).toEqual(['cta', 'text:after']);
  await toastUndo('section-deleted-cta');
  expect(keysOf(editor)).toEqual(['cta', 'text:after']);
});

test('the toast Undo gives the restored section a free anchor id when a new section took its old one', async () => {
  const { host, editor } = await mount([section('sectionCta', 'cta', { settings: { anchorId: 'cta' } }), para('after')]);
  await click(button(host, 'Delete Call to action'));
  await act(async () => {
    editor.commands.insertContentAt(editor.state.doc.content.size, { type: 'ptSection', attrs: { block: section('sectionCta', 'new', { settings: { anchorId: 'cta' } }) } });
  });
  await toastUndo('section-deleted-cta');
  const anchors: string[] = [];
  editor.state.doc.forEach((n) => {
    const s = n.attrs.block?.settings;
    if (s) anchors.push(s.anchorId);
  });
  expect(anchors.sort()).toEqual(['cta', 'cta-2']);
  expect(keysOf(editor)).toEqual(['cta', 'text:after', 'new']);
});

// ---- 9: losing edit rights ------------------------------------------------------------------

test('losing edit rights closes an open delete confirmation and disarms the toast Undo', async () => {
  const { host, editor, setEditable } = await mount([section('sectionCards', 'cards', { heading: 'Our work' }), section('sectionCta', 'cta'), para('after')]);
  await click(button(host, 'Delete Call to action'));
  expect(keysOf(editor)).toEqual(['cards', 'text:after']);
  await click(button(host, 'Delete Cards'));
  expect(document.body.textContent).toContain('Delete this Cards section?');
  await setEditable(false);
  expect(byLabel(document.body, 'Delete section') === null).toBe(true);
  await toastUndo('section-deleted-cta');
  expect(keysOf(editor)).toEqual(['cards', 'text:after']);
  expect(closed).toContain('section-deleted-cta');
});

// ---- 4 and 8: the card's own fields -----------------------------------------------------------

type External = { set?: (b: Record<string, unknown>) => void; taken?: ReadonlySet<string> };

function CardHarness({ initial, onBlock, external }: { initial: Record<string, unknown>; onBlock: (b: Record<string, unknown>) => void; external: External }) {
  const [block, setBlock] = useState(initial);
  external.set = setBlock;
  return (
    <SectionCard
      block={block}
      index={0}
      total={1}
      editable
      lifted={false}
      dropEdge={null}
      instructionsId="i"
      onChange={(next) => {
        onBlock(next);
        setBlock(next);
      }}
      onAnchorTaken={(id) => (external.taken ?? new Set(['taken'])).has(id)}
      onHandleKey={noop}
      onHandleBlur={noop}
      onMove={noop}
      onDuplicate={noop}
      onDelete={noop}
      onDragStart={noop}
      onDragEnd={noop}
      onDragOver={noop}
      onDrop={noop}
    />
  );
}

async function mountCard(initial: Record<string, unknown>) {
  const host = document.createElement('div');
  document.body.append(host);
  const root = createRoot(host);
  const sent: Record<string, unknown>[] = [];
  const external: External = {};
  // The settings' Style dropdown reads the theme's styles; an empty list keeps it offline.
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  client.setQueryData(sectionStylesQuery.queryKey, { theme: 'starter', styles: {} });
  await act(async () =>
    root.render(
      <QueryClientProvider client={client}>
        <CardHarness initial={initial} onBlock={(b) => sent.push(b)} external={external} />
      </QueryClientProvider>,
    ),
  );
  cleanups.push(async () => {
    await act(async () => root.unmount());
    host.remove();
  });
  return {
    host,
    sent,
    client,
    replace: async (b: Record<string, unknown>) => {
      await act(async () => external.set?.(b));
    },
    setTaken: (ids: string[]) => {
      external.taken = new Set(ids);
    },
  };
}

async function type(input: HTMLInputElement, value: string) {
  await act(async () => {
    const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set;
    setter?.call(input, value);
    input.dispatchEvent(new Event('input', { bubbles: true }));
  });
}

test('Remove photo takes the photo off the stored quote', async () => {
  const quote = section('sectionQuote', 'q', { quote: 'Great work', photo: { src: '/m/a.jpg', alt: 'Ann', width: 10, height: 10 } });
  const { host, sent } = await mountCard(quote);
  await click(button(host, 'Remove photo'));
  const last = sent.at(-1);
  expect(last && 'photo' in last).toBe(false);
  expect(JSON.stringify(last)).not.toContain('a.jpg');
  expect(host.textContent).toContain('No image.');
});

const fieldInput = (host: HTMLElement, path: string) => {
  const input = host.querySelector(`[data-field="${path}"]`);
  if (!(input instanceof HTMLInputElement)) throw new Error(`no input ${path}`);
  return input;
};

test('a cards section edits its intro, buttons, link labels and badges', async () => {
  const { host, sent } = await mountCard(section('sectionCards', 'c', { intro: 'Pick one.', cards: [{ title: 'A', href: '/a/' }, { title: 'B' }] }));
  expect(host.querySelector<HTMLTextAreaElement>('[data-field="intro"]')?.value).toBe('Pick one.');
  await type(fieldInput(host, 'cards.0.linkLabel'), 'See A');
  await type(fieldInput(host, 'cards.1.badge'), 'New');
  await click(button(host, 'Add button'));
  expect(sent.at(-1)).toMatchObject({ cards: [{ title: 'A', href: '/a/', linkLabel: 'See A' }, { title: 'B', badge: 'New' }], buttons: [{ text: 'Learn more', href: '/' }] });
  await type(fieldInput(host, 'cards.1.badge'), '');
  expect(sent.at(-1)?.cards).toEqual([{ title: 'A', href: '/a/', linkLabel: 'See A' }, { title: 'B' }]);
  await type(fieldInput(host, 'cards.1.badge'), 'x'.repeat(31));
  expect(host.textContent).toContain('Badge must be at most 30 characters.');
});

const labelled = (host: HTMLElement, label: string) => {
  const found = [...host.querySelectorAll('label')].find((l) => l.textContent === label);
  const input = found && host.ownerDocument.getElementById(found.htmlFor);
  if (!(input instanceof HTMLInputElement)) throw new Error(`no input ${label}`);
  return input;
};

test('the link of a button, card and logo takes a phone number and leaves out its spaces', async () => {
  const cta = await mountCard(section('sectionCta', 'c'));
  await type(labelled(cta.host, 'Button link'), 'tel:+1 555 0100');
  expect(cta.sent.at(-1)).toMatchObject({ button: { href: 'tel:+15550100' } });
  expect(cta.host.textContent).not.toContain('Use a site path');

  const cards = await mountCard(section('sectionCards', 'd', { cards: [{ title: 'A', text: '' }, { title: 'B', text: '' }] }));
  await type(labelled(cards.host, 'Link'), 'tel:+1 555 0101');
  expect(cards.sent.at(-1)).toMatchObject({ cards: [{ title: 'A', href: 'tel:+15550101' }, { title: 'B' }] });

  const logos = await mountCard(section('sectionLogos', 'l', { logos: [{ src: '/media/a.png', alt: 'A', width: 1, height: 1 }] }));
  await type(labelled(logos.host, 'Link'), 'tel:+1 555 0102');
  expect(logos.sent.at(-1)).toMatchObject({ logos: [{ src: '/media/a.png', href: 'tel:+15550102' }] });
});

test('a section says which addresses a link can have', async () => {
  const { host } = await mountCard(section('sectionCta', 'c'));
  const rule = 'Use a site path like /about/, an http(s) address, mailto: or tel:, without spaces or backslashes. Write a lone % as %25.';
  for (const refused of ['about', 'javascript:alert(1)', '//evil.example/', ' /about/']) {
    await type(labelled(host, 'Button link'), refused);
    expect(host.textContent).toContain(rule);
  }
  for (const fine of ['/about/', 'https://example.com/', 'mailto:ann@example.com', 'tel:+15550100']) {
    await type(labelled(host, 'Button link'), fine);
    expect(host.textContent).not.toContain(rule);
  }
  await type(labelled(host, 'Button link'), '');
  expect(host.textContent).toContain('Button link is required.');
});

test('an FAQ section edits its intro, buttons and badges', async () => {
  const { host, sent } = await mountCard(section('sectionFaq', 'f'));
  expect(host.querySelector('[data-field="intro"]')).not.toBeNull();
  await type(fieldInput(host, 'items.0.badge'), 'Default');
  await click(button(host, 'Add button'));
  expect(sent.at(-1)).toMatchObject({ items: [{ badge: 'Default' }], buttons: [{ text: 'Learn more', href: '/' }] });
});

async function choose(host: HTMLElement, label: string, option: string) {
  const field = [...host.querySelectorAll('.ui-field')].find((f) => f.querySelector('.ui-label')?.textContent === label);
  const trigger = field?.querySelector('button');
  if (!trigger) throw new Error(`no ${label} select`);
  await click(trigger);
  const choice = [...document.querySelectorAll<HTMLElement>('[role="option"]')].find((el) => el.closest('[data-open]') !== null && el.textContent?.trim() === option);
  if (!choice) throw new Error(`no ${option} option`);
  await click(choice);
}

test("a section label's limit counts the text after surrounding space is trimmed", async () => {
  const inside = await mountCard(section('sectionHero', 'h', { label: ` ${'a'.repeat(80)} ` }));
  expect(inside.host.textContent).not.toContain('Label must be at most 80 characters.');
  const over = await mountCard(section('sectionHero', 'h2', { label: ` ${'a'.repeat(81)} ` }));
  expect(over.host.textContent).toContain('Label must be at most 80 characters.');
  // Go's strings.TrimSpace trims U+0085 but not U+FEFF; JavaScript's trim does the reverse.
  const nextLine = await mountCard(section('sectionHero', 'h3', { label: `\u0085${'a'.repeat(80)}` }));
  expect(nextLine.host.textContent).not.toContain('Label must be at most 80 characters.');
  const byteOrderMark = await mountCard(section('sectionHero', 'h4', { label: `\uFEFF${'a'.repeat(80)}` }));
  expect(byteOrderMark.host.textContent).toContain('Label must be at most 80 characters.');
});

test('the CTA names its two style controls apart: CTA appearance and the theme Style', async () => {
  const { host } = await mountCard(section('sectionCta', 'c', { style: 'accent' }));
  await click(button(host, 'Call to action settings'));
  const labels = [...host.querySelectorAll('.ui-label')].map((l) => l.textContent);
  expect(labels.filter((l) => l === 'Style')).toHaveLength(1);
  expect(labels.filter((l) => l === 'CTA appearance')).toHaveLength(1);
});

test('the CTA appearance and theme style selectors each keep the other setting', async () => {
  const { host, sent, client } = await mountCard(section('sectionCta', 'c', { style: 'accent' }));
  client.setQueryData(sectionStylesQuery.queryKey, { theme: 'starter', styles: { sectionCta: [{ key: 'split', label: 'Split', description: '' }] } });
  await click(button(host, 'Call to action settings'));
  await choose(host, 'Style', 'Split');
  let last = sent.at(-1);
  expect(last?.style).toBe('accent');
  expect(last?.settings).toMatchObject({ style: 'split' });
  await choose(host, 'CTA appearance', 'Default');
  last = sent.at(-1);
  expect(last?.style).toBe('default');
  expect(last?.settings).toMatchObject({ style: 'split' });
  await choose(host, 'Style', 'Default');
  last = sent.at(-1);
  expect(last?.style).toBe('default');
  expect(last?.settings).toEqual({ anchorId: 'cta-c' });
});

test('leaving a lifted handle cancels the move and says so', async () => {
  const { host, editor } = await mount(page());
  const handle = handles(host)[0];
  if (!handle) throw new Error('no handle');
  handle.focus();
  await press(handle, ' ');
  await press(handle, 'ArrowDown');
  await act(async () => button(host, 'Duplicate Hero').focus());
  expect(host.querySelector('[aria-live]')?.textContent).toBe('Move cancelled. Hero is back at position 1 of 3.');
  expect(keysOf(editor)).toEqual(['hero', 'text:between', 'cards', 'cta']);
});

test('the same message twice in a row changes the live region, so it is read again', async () => {
  const { host } = await mount([section('sectionCta', 'a'), section('sectionCta', 'b'), para('after')]);
  await click(button(host, 'Delete Call to action'));
  const first = host.querySelector('[aria-live]')?.textContent;
  await click(button(host, 'Delete Call to action'));
  const second = host.querySelector('[aria-live]')?.textContent;
  expect(first).toBe('Call to action section deleted.');
  expect(second).not.toBe(first);
  expect(second?.trim()).toBe(first);
});

test('a second delete closes the first one’s Undo toast and keeps its own', async () => {
  const { host, editor } = await mount([section('sectionCta', 'a'), section('sectionCta', 'b'), para('after')]);
  await click(button(host, 'Delete Call to action'));
  await click(button(host, 'Delete Call to action'));
  expect(closed).toEqual(['section-deleted-a']);
  await toastUndo('section-deleted-b');
  expect(keysOf(editor)).toEqual(['b', 'text:after']);
});

test('going from three columns to two asks first when the third has content', async () => {
  const column = (text: string) => ({ blocks: text ? [para(text)] : [] });
  const { host, sent } = await mountCard(section('sectionColumns', 'c', { columns: [column('one'), column('two'), column('three')] }));
  await choose(host, 'Columns', '2 columns');
  expect(sent).toEqual([]);
  expect(document.body.textContent).toContain('Remove column 3?');
  await click(button(document.body, 'Keep it'));
  expect(sent).toEqual([]);
  await choose(host, 'Columns', '2 columns');
  await click(button(document.body, 'Remove column'));
  expect(sent.at(-1)?.columns).toEqual([column('one'), column('two')]);
  await choose(host, 'Columns', '3 columns');
  await choose(host, 'Columns', '2 columns');
  expect(sent.at(-1)?.columns).toEqual([column('one'), column('two')]);
});

const anchorInput = (host: HTMLElement) => {
  const label = [...host.querySelectorAll('.sec-settings label')].find((l) => l.textContent === 'Anchor id');
  const id = label?.getAttribute('for');
  const input = id ? host.querySelector<HTMLInputElement>(`[id="${id}"]`) : null;
  if (!input) throw new Error('no anchor input');
  return input;
};

test('the anchor field follows the stored anchor when the document changes under it', async () => {
  const { host, replace } = await mountCard(section('sectionCta', 'c', { settings: { anchorId: 'first' } }));
  await click(button(host, 'Call to action settings'));
  await type(anchorInput(host), 'second');
  expect(anchorInput(host).value).toBe('second');
  // Undo in the body puts the old anchor back.
  await replace(section('sectionCta', 'c', { settings: { anchorId: 'first' } }));
  expect(anchorInput(host).value).toBe('first');
  // An invalid draft also gives way to a replaced document.
  await type(anchorInput(host), '1bad');
  await replace(section('sectionCta', 'c', { settings: { anchorId: 'third' } }));
  expect(anchorInput(host).value).toBe('third');
});

test('Done keeps the settings open while the anchor field shows an error', async () => {
  const { host } = await mountCard(section('sectionCta', 'c', { settings: { anchorId: 'first' } }));
  await click(button(host, 'Call to action settings'));
  await type(anchorInput(host), 'taken');
  expect(host.textContent).toContain('Another section uses this anchor id.');
  await click(button(host, 'Done'));
  expect(host.querySelector('.sec-settings') !== null).toBe(true);
  expect(document.activeElement === anchorInput(host)).toBe(true);
  await type(anchorInput(host), 'free');
  await click(button(host, 'Done'));
  expect(host.querySelector('.sec-settings') === null).toBe(true);
  expect(document.activeElement === button(host, 'Call to action settings')).toBe(true);
});

test('Done stores an anchor draft that was taken when typed and is free by then', async () => {
  const anchorOf = (b: Record<string, unknown> | undefined) => {
    const settings = b?.settings;
    return settings && typeof settings === 'object' && 'anchorId' in settings ? settings.anchorId : undefined;
  };
  const block = section('sectionCta', 'c', { settings: { anchorId: 'first' } });
  const { host, sent, replace, setTaken } = await mountCard(block);
  await click(button(host, 'Call to action settings'));
  await type(anchorInput(host), 'taken');
  expect(host.textContent).toContain('Another section uses this anchor id.');
  expect(anchorOf(sent.at(-1))).not.toBe('taken');
  // Another change frees the id; this section's stored anchor is still 'first'.
  setTaken([]);
  await replace({ ...block });
  expect(host.textContent).not.toContain('Another section uses this anchor id.');
  expect(anchorInput(host).value).toBe('taken');
  await click(button(host, 'Done'));
  expect(host.querySelector('.sec-settings') === null).toBe(true);
  expect(anchorOf(sent.at(-1))).toBe('taken');
});

test('loading a document of keyless sections changes nothing: no change, not dirty, no undo; the first edit saves their keys', async () => {
  const keyless = (heading: string): PTObject => {
    const { _key, ...rest } = section('sectionCta', 'x');
    return { ...rest, heading };
  };
  const emit = spyOn(Editor.prototype, 'emit');
  cleanups.push(async () => emit.mockRestore());
  const { editor, changes } = await mount([keyless('One'), para('between'), keyless('Two')]);
  await act(async () => new Promise((resolve) => setTimeout(resolve, 50)));
  const transactions = emit.mock.calls.flatMap(([, props]) => (props && 'transaction' in props ? [props.transaction] : []));
  expect(transactions.length).toBeGreaterThan(0);
  expect(transactions.filter((tr) => tr.docChanged)).toHaveLength(0);
  expect(changes.length).toBe(0);
  expect(editor.can().undo()).toBe(false);
  const keys: unknown[] = [];
  editor.state.doc.forEach((n) => {
    if (n.attrs.block) keys.push(n.attrs.block._key);
  });
  expect(keys.length).toBe(2);
  expect(keys.every((k) => typeof k === 'string' && k !== '')).toBe(true);
  expect(new Set(keys).size).toBe(2);
  // One real edit: type into the paragraph between the sections.
  await act(async () => {
    editor.chain().focus('end').insertContentAt(editor.state.doc.child(0).nodeSize + 1, 'z').run();
  });
  await settle();
  expect(changes.length).toBeGreaterThan(0);
  const saved = changes[changes.length - 1] ?? [];
  const savedKeys = saved.filter((b) => b._type === 'sectionCta').map((b) => b._key);
  expect(savedKeys).toEqual(keys);
});

test('Add section lists Comparison table; a column and a row go in, and the saved body keeps one cell per column', async () => {
  const { host, changes } = await mount([para('intro')]);
  const add = host.querySelector<HTMLElement>('.sec-add');
  if (!add) throw new Error('no add');
  await click(add);
  const item = [...document.querySelectorAll<HTMLElement>('.global-pick-item')].find((el) => el.firstElementChild?.textContent === 'Comparison table');
  if (!item) throw new Error('no Comparison table item');
  await click(item);
  await click(button(host, 'Add column'));
  await click(button(host, 'Add row'));
  const last = changes.at(-1)?.find((b) => b._type === 'sectionComparison');
  if (!last) throw new Error('no comparison saved');
  const columns = Array.isArray(last.columns) ? last.columns : [];
  const rows = Array.isArray(last.rows) ? last.rows : [];
  expect(columns).toHaveLength(3);
  expect(rows).toHaveLength(2);
  for (const row of rows) expect(row.cells).toHaveLength(3);
});

test('moving a comparison column in the editor moves its cells in every row', async () => {
  const cell = (text: string) => ({ value: 'text', text });
  const table = section('sectionComparison', 'c', {
    columns: [{ heading: 'A' }, { heading: 'B', highlighted: true }, { heading: 'C' }],
    rows: [
      { label: 'One', cells: [cell('a1'), cell('b1'), cell('c1')] },
      { label: 'Two', cells: [cell('a2'), cell('b2'), cell('c2')] },
    ],
  });
  const { host, changes } = await mount([table]);
  await click(button(host, 'Move column 1 down'));
  expect(changes.at(-1)?.[0]).toMatchObject({
    columns: [{ heading: 'B', highlighted: true }, { heading: 'A' }, { heading: 'C' }],
    rows: [{ cells: [cell('b1'), cell('a1'), cell('c1')] }, { cells: [cell('b2'), cell('a2'), cell('c2')] }],
  });
});

test('a reader without edit rights sees the comparison content and no edit controls', async () => {
  const table = section('sectionComparison', 'c', {
    heading: 'Sill vs others',
    rows: [{ label: 'Free to use', cells: [{ value: 'yes' }, { value: 'text', text: 'Paid plans' }] }],
  });
  const { host, changes, setEditable } = await mount([table]);
  await setEditable(false);
  const controls = [...host.querySelectorAll<HTMLElement>('.sec-cell .ui-field button, .sec-card [role="switch"]')];
  expect(controls).toHaveLength(4);
  for (const control of controls) {
    expect(control.hasAttribute('disabled') || control.getAttribute('aria-disabled') === 'true').toBe(true);
    await click(control);
  }
  expect(document.querySelector('[role="listbox"][data-open], [role="option"]')).toBeNull();
  expect(changes).toHaveLength(0);
  const values = [...host.querySelectorAll<HTMLInputElement>('.sec-card input')].map((i) => i.value);
  expect(values).toEqual(expect.arrayContaining(['Sill vs others', 'Us', 'Them', 'Free to use', 'Paid plans']));
  expect([...host.querySelectorAll<HTMLInputElement>('.sec-card input')].every((i) => i.readOnly || i.disabled)).toBe(true);
  for (const label of ['Add column', 'Add row', 'Remove row 1', 'Move column 1 up', 'Delete Comparison table']) expect(byLabel(host, label)).toBeNull();
});

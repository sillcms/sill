/// <reference types="bun" />
import '../test-dom';
import { afterEach, expect, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { Editor } from '@tiptap/core';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { BLOCK_TYPES } from '../pt/blocks';
import type { PTObject } from '../pt/convert';
import columnBlocks from '../pt/fixtures/column-blocks.json';
import { BodyEditor } from './BodyEditor';
import { installEditorKeys } from './focus-mode';

// The blocks inside a Columns section, edited through the real body editor in happy-dom.

const noop = () => {};
const cleanups: (() => Promise<void>)[] = [];
afterEach(async () => {
  for (const c of cleanups.splice(0)) await c();
});
const settle = () => act(async () => new Promise((resolve) => setTimeout(resolve, 20)));

const para = (text: string): PTObject => ({ _type: 'block', _key: `p-${text}`, style: 'normal', markDefs: [], children: [{ _type: 'span', _key: `s-${text}`, text, marks: [] }] });
const columns = (...blocks: PTObject[][]): PTObject => ({ _type: 'sectionColumns', _key: 'cols', columns: blocks.map((b) => ({ blocks: b })), settings: { anchorId: 'columns' } });
const picture = { _type: 'image', src: '/media/a.png', alt: 'A boat', width: 640, height: 480 };

async function mount(body: PTObject[], selected: string | null = null) {
  const host = document.createElement('div');
  document.body.append(host);
  const root = createRoot(host);
  const saved: PTObject[][] = [body];
  await act(async () =>
    root.render(
      <QueryClientProvider client={new QueryClient()}>
        <BodyEditor
          initial={body}
          language={{ code: 'en', direction: 'ltr' }}
          defaultLanguage={{ code: 'en', direction: 'ltr' }}
          onChange={(b) => saved.push(b)}
          labelledBy="l"
          marks={[]}
          activeMark={null}
          onComment={noop}
          onMarkSelect={noop}
          selected={selected}
        />
      </QueryClientProvider>,
    ),
  );
  await settle();
  cleanups.push(async () => {
    await act(async () => root.unmount());
    host.remove();
  });
  return { host, body: () => saved.at(-1) ?? [] };
}

// The text box a label names, as assistive technology finds it.
function textbox(host: HTMLElement, label: string): { dom: HTMLElement; editor: Editor } {
  const dom = [...host.querySelectorAll<HTMLElement>('.sec-host [role="textbox"]')].find(
    (el) => document.getElementById(el.getAttribute('aria-labelledby') ?? '')?.textContent === label,
  );
  const editor = dom && 'editor' in dom ? dom.editor : null;
  if (!dom || !(editor instanceof Editor)) throw new Error(`no ${label} text box`);
  return { dom, editor };
}

const blocksIn = (body: PTObject[], column: number): PTObject[] => {
  const section = body.find((b) => b._type === 'sectionColumns');
  const all = Array.isArray(section?.columns) ? section.columns : [];
  return all[column]?.blocks ?? [];
};
const withoutKeys = (value: unknown): unknown => JSON.parse(JSON.stringify(value, (k, v) => (k === '_key' ? undefined : v)));

const lists = () => [...document.querySelectorAll<HTMLElement>('[role="listbox"][aria-label="Block types"]')];
const listed = () => [...(lists()[0]?.querySelectorAll('[role="option"]') ?? [])].map((o) => o.textContent);

async function typeText(editor: Editor, text: string) {
  await act(async () => {
    editor.view.focus();
    editor.view.dispatch(editor.state.tr.insertText(text));
  });
  await settle();
}
// ProseMirror reads keyCode for some keys, as browsers send it.
async function press(dom: HTMLElement, key: string, keyCode = 0) {
  await act(async () => {
    dom.dispatchEvent(new KeyboardEvent('keydown', { key, keyCode, bubbles: true, cancelable: true }));
  });
  await settle();
}
async function click(el: Element | null | undefined) {
  if (!(el instanceof HTMLElement)) throw new Error('nothing to click');
  await act(async () => el.click());
  await settle();
}
const button = (label: string) => [...document.querySelectorAll('button')].find((b) => (b.getAttribute('aria-label') ?? b.textContent?.trim()) === label);

async function fillImage(values: Record<string, string>, submit: string) {
  for (const [name, value] of Object.entries(values)) {
    const input = document.querySelector<HTMLInputElement>(`#image-${name}`);
    if (!input) throw new Error(`no ${name} field`);
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(input, value);
      input.dispatchEvent(new Event('input', { bubbles: true }));
    });
  }
  await click(button(submit));
}
const pictureFields = { src: picture.src, alt: picture.alt, width: '640', height: '480' };

test('an image added to column 2 of 3 from the slash list is saved there and shows after a reload', async () => {
  const { host, body } = await mount([columns([para('one')], [], [para('three')])]);
  const column = textbox(host, 'Column 2');
  await typeText(column.editor, '/ima');
  expect(listed()).toEqual(['Image']);
  await press(column.dom, 'Enter', 13);
  expect(document.querySelector('[role="dialog"]')?.textContent).toContain('Insert image');
  await fillImage(pictureFields, 'Insert');
  expect(withoutKeys(blocksIn(body(), 1))).toEqual([picture]);
  expect(blocksIn(body(), 0)).toEqual([para('one')]);
  expect(blocksIn(body(), 2)).toEqual([para('three')]);
  expect(document.activeElement === column.dom).toBe(true);

  const reloaded = await mount(JSON.parse(JSON.stringify(body())));
  expect(textbox(reloaded.host, 'Column 2').dom.querySelector('img')?.getAttribute('src')).toBe('/media/a.png');
  expect(reloaded.host.querySelectorAll('.sec-host img')).toHaveLength(1);
});

test('a column offers the blocks the body offers, in its list and its select, and no section', async () => {
  const { host } = await mount([columns([], []), para('body')]);
  await typeText(textbox(host, 'Column 1').editor, '/');
  expect(listed()).toEqual(BLOCK_TYPES.map((t) => t.label));
  await click([...host.querySelectorAll('.sec-blocks .ui-field')].find((f) => f.textContent?.includes('Column 1 block type'))?.querySelector('button'));
  const options = [...document.querySelectorAll('[data-open] [role="option"]')].map((o) => o.textContent?.trim());
  expect(options).toEqual(BLOCK_TYPES.map((t) => (t.kind === 'image' ? 'Insert image…' : t.label)));
});

// api/internal/content/sections_test.go saves the same blocks in a column.
test('every block the list makes in a column is one the API is tested to accept there', async () => {
  const made: Record<string, unknown> = {};
  for (const type of BLOCK_TYPES) {
    const { host, body } = await mount([columns([], [])]);
    const column = textbox(host, 'Column 1');
    await typeText(column.editor, `/${type.label.toLowerCase()}`);
    await press(column.dom, 'Enter', 13);
    if (type.kind === 'image') await fillImage(pictureFields, 'Insert');
    else await typeText(column.editor, 'Text');
    made[type.id] = withoutKeys(blocksIn(body(), 0)[0]);
  }
  expect(made).toEqual(columnBlocks);
});

test('the arrow keys choose from the list, and Escape closes it without leaving focus mode', async () => {
  const exits: unknown[] = [];
  const stop = installEditorKeys({ focusMode: () => true, toggleFocusMode: (next) => exits.push(next), save: noop });
  cleanups.push(async () => stop());
  const { host, body } = await mount([columns([], [])]);
  const column = textbox(host, 'Column 2');
  await typeText(column.editor, '/');
  await press(column.dom, 'Escape', 27);
  expect(lists()).toHaveLength(0);
  expect(exits).toEqual([]);
  // With no list open the key is not the column's, as in the body.
  await press(column.dom, 'Escape', 27);
  expect(exits).toEqual([false]);
  await typeText(column.editor, 'head');
  expect(listed()).toEqual(['Heading 2', 'Heading 3', 'Heading 4']);
  await press(column.dom, 'ArrowDown', 40);
  expect(lists()[0]?.querySelector('[aria-selected="true"]')?.textContent).toBe('Heading 3');
  expect(host.textContent).toContain('Heading 3, 2 of 3. Enter to choose, Escape to close.');
  await press(column.dom, 'Enter', 13);
  await typeText(column.editor, 'Prices');
  expect(withoutKeys(blocksIn(body(), 1))).toMatchObject([{ style: 'h3', children: [{ text: 'Prices' }] }]);
});

test('moving to another column closes the first one’s list', async () => {
  const { host } = await mount([columns([], [])]);
  await typeText(textbox(host, 'Column 1').editor, '/');
  expect(lists()).toHaveLength(1);
  await typeText(textbox(host, 'Column 2').editor, '/');
  expect(lists()).toHaveLength(1);
  expect(textbox(host, 'Column 2').dom.closest('.sec-blocks')?.contains(lists()[0] ?? null)).toBe(true);
});

test('a selected image in a column can be edited, and Backspace removes it', async () => {
  const { host, body } = await mount([columns([], [para('before'), { ...picture, _key: 'i' }])]);
  const column = textbox(host, 'Column 2');
  // Selected without focus: happy-dom puts the caret back in text once the editor has focus.
  const selectImage = async () => {
    await act(async () => {
      column.dom.blur();
      column.editor.commands.setNodeSelection(column.editor.state.doc.child(0).nodeSize);
    });
    await settle();
  };
  expect(button('Edit image, Column 2')).toBeUndefined();
  await selectImage();
  await click(button('Edit image, Column 2'));
  await fillImage({ alt: 'A red boat' }, 'Update');
  expect(blocksIn(body(), 1)).toEqual([para('before'), { ...picture, _key: 'i', alt: 'A red boat' }]);
  expect(document.activeElement === column.dom).toBe(true);
  await selectImage();
  await press(column.dom, 'Backspace', 8);
  expect(blocksIn(body(), 1)).toEqual([para('before')]);
});

test('Visual shows the blocks inside the selected section’s columns and hides the rest of the body', async () => {
  const style = document.createElement('style');
  style.textContent = await Bun.file(new URL('editor.css', import.meta.url)).text();
  document.head.append(style);
  cleanups.push(async () => style.remove());
  const { host } = await mount([para('outside'), columns([para('inside')], [{ ...picture, _key: 'i' }])], 'cols');
  host.className = 'ed';
  host.dataset.view = 'visual';
  const shown = (el: Element | null | undefined) => (el ? getComputedStyle(el).display !== 'none' : null);
  expect(shown(textbox(host, 'Column 1').dom.firstElementChild)).toBe(true);
  expect(shown(textbox(host, 'Column 2').dom.querySelector('.pt-image'))).toBe(true);
  expect(shown(host.querySelector('.body-editor .pt-editor > p'))).toBe(false);
});

test('an FAQ answer, where the API takes text only, opens no list', async () => {
  const { host } = await mount([{ _type: 'sectionFaq', _key: 'faq', items: [{ question: 'Why?', answer: [] }] }]);
  await typeText(textbox(host, 'Answer').editor, '/');
  expect(lists()).toHaveLength(0);
});

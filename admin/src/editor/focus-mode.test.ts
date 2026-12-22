/// <reference types="bun" />
import '../test-dom';
import { afterEach, expect, test } from 'bun:test';
import {
  escapeUnused,
  FOCUS_MODE_EVENT,
  focusModeEscapeOwned,
  installEditorKeys,
  latestValueWriter,
  moveFocusForFocusMode,
  withEditorFocusMode,
  wordCount,
} from './focus-mode';

afterEach(() => {
  document.body.replaceChildren();
});

test('an Escape another editor control handled does not exit focus mode', () => {
  const exits: Array<boolean | undefined> = [];
  const stop = installEditorKeys({ focusMode: () => true, toggleFocusMode: (next) => exits.push(next), save: () => {} });
  const inner = document.createElement('div');
  inner.addEventListener('keydown', (event) => event.preventDefault());
  document.body.append(inner);

  inner.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true }));

  expect(exits).toEqual([]);
  stop();
});

test('a prevented Escape inside the body editor does not exit focus mode', () => {
  const exits: Array<boolean | undefined> = [];
  const stop = installEditorKeys({ focusMode: () => true, toggleFocusMode: (next) => exits.push(next), save: () => {} });
  const editor = document.createElement('div');
  editor.className = 'pt-editor';
  editor.addEventListener('keydown', (event) => event.preventDefault());
  document.body.append(editor);

  editor.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true }));

  expect(exits).toEqual([]);
  stop();
});

test('ProseMirror is told to leave an Escape alone only when no editor control is open', () => {
  const escape = () => new KeyboardEvent('keydown', { key: 'Escape', cancelable: true });
  expect(escapeUnused(escape(), false)).toBe(true);
  expect(escapeUnused(escape(), true)).toBe(false);
  const used = escape();
  used.preventDefault();
  expect(escapeUnused(used, false)).toBe(false);
  expect(escapeUnused(new KeyboardEvent('keydown', { key: 'Enter' }), false)).toBe(false);
});

test('Escape inside a dialog or open menu does not exit focus mode', () => {
  for (const role of ['dialog', 'alertdialog', 'menu', 'listbox']) {
    const owner = document.createElement('div');
    owner.setAttribute('role', role);
    const field = document.createElement('textarea');
    owner.append(field);
    document.body.append(owner);
    const event = new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true });
    field.dispatchEvent(event);
    expect(focusModeEscapeOwned(event)).toBe(true);
    owner.remove();
  }

  const plain = document.createElement('div');
  document.body.append(plain);
  const event = new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true });
  plain.dispatchEvent(event);
  expect(focusModeEscapeOwned(event)).toBe(false);
});

test('an unowned Escape exits focus mode and Ctrl+Shift+F toggles it', async () => {
  const toggles: Array<boolean | undefined> = [];
  const stop = installEditorKeys({ focusMode: () => true, toggleFocusMode: (next) => toggles.push(next), save: () => {} });

  document.body.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true }));
  await Promise.resolve();
  document.body.dispatchEvent(new KeyboardEvent('keydown', { key: 'F', ctrlKey: true, shiftKey: true, bubbles: true, cancelable: true }));

  expect(toggles).toEqual([false, undefined]);
  stop();
});

test('entering focus mode leaves an active editor field alone and otherwise focuses the title; leaving restores the toggle', () => {
  const toggle = document.createElement('button');
  const title = document.createElement('textarea');
  const main = document.createElement('div');
  main.className = 'ed-main';
  const body = document.createElement('div');
  body.tabIndex = 0;
  main.append(body);
  document.body.append(toggle, title, main);

  toggle.focus();
  moveFocusForFocusMode(true, title, toggle);
  expect(document.activeElement).toBe(title);

  moveFocusForFocusMode(false, title, toggle);
  expect(document.activeElement).toBe(toggle);

  body.focus();
  moveFocusForFocusMode(true, title, toggle);
  expect(document.activeElement).toBe(body);
});

test('saving the focus mode preference keeps the other admin preferences', () => {
  const previous = {
    admin_locale: 'he',
    home_sections: [{ id: 'drafts', visible: false }],
    editor_focus_mode: false,
  };
  expect(withEditorFocusMode(previous, true)).toEqual({
    admin_locale: 'he',
    home_sections: [{ id: 'drafts', visible: false }],
    editor_focus_mode: true,
  });
});

test('word count includes title and rich body text but not structural values', () => {
  expect(wordCount(['A short title', [{ _type: 'block', children: [{ _type: 'span', text: 'Three more words' }] }]])).toBe(6);
});

test('the command palette event name is stable', () => {
  expect(FOCUS_MODE_EVENT).toBe('sill:focus-mode');
});

const flush = () => new Promise((resolve) => setTimeout(resolve, 0));

test('latestValueWriter stores the last value when the first write finishes late', async () => {
  const stored: string[] = [];
  const cache: string[] = [];
  const releases: Array<() => void> = [];
  const write = (value: string) =>
    new Promise<string>((resolve) => {
      releases.push(() => {
        stored.push(value);
        resolve(value);
      });
    });
  const send = latestValueWriter(write, (saved) => cache.push(saved));
  send('on');
  send('off');
  send('on-again');
  send('off-last');
  expect(releases).toHaveLength(1);
  releases[0]?.();
  await flush();
  expect(releases).toHaveLength(2);
  releases[1]?.();
  await flush();
  expect(stored).toEqual(['on', 'off-last']);
  expect(cache).toEqual(['off-last']);
});

test('latestValueWriter keeps sending after a failed write', async () => {
  const sent: string[] = [];
  const cache: string[] = [];
  const send = latestValueWriter(
    async (value: string) => {
      sent.push(value);
      if (value === 'a') throw new Error('down');
      return value;
    },
    (saved) => cache.push(saved),
  );
  send('a');
  send('b');
  await flush();
  expect(sent).toEqual(['a', 'b']);
  expect(cache).toEqual(['b']);
});

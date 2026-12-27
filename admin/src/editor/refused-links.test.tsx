/// <reference types="bun" />
import '../test-dom';
import { afterEach, expect, spyOn, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { Editor } from '@tiptap/core';
import { closeHistory } from '@tiptap/pm/history';
import { act, createRef } from 'react';
import { createRoot } from 'react-dom/client';
import type { PTObject } from '../pt/convert';
import { toastManager } from '../toast';
import { BodyEditor, type BodyEditorHandle } from './BodyEditor';

// The notice about links the site leaves out, in the real body editor in happy-dom.

const noop = () => {};
const cleanups: (() => Promise<void>)[] = [];
afterEach(async () => {
  for (const c of cleanups.splice(0)) await c();
});
const settle = () => act(async () => new Promise((resolve) => setTimeout(resolve, 20)));

const BAD = 'https://example.com/100%';
const linked = (href: string, text: string, key = 'b'): PTObject => ({
  _type: 'block',
  _key: key,
  style: 'normal',
  markDefs: [{ _type: 'link', _key: `l-${key}`, href }],
  children: [
    { _type: 'span', _key: `s1-${key}`, text: 'Read ', marks: [] },
    { _type: 'span', _key: `s2-${key}`, text, marks: [`l-${key}`] },
  ],
});

async function mount(body: PTObject[], { editable = true, selected = [] }: { editable?: boolean; selected?: string[] } = {}) {
  const host = document.createElement('div');
  document.body.append(host);
  const root = createRoot(host);
  const saved: PTObject[][] = [body];
  const handle = createRef<BodyEditorHandle>();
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
          editable={editable}
          onSelect={(key) => selected.push(key)}
          ref={handle}
        />
      </QueryClientProvider>,
    ),
  );
  await settle();
  cleanups.push(async () => {
    await act(async () => root.unmount());
    host.remove();
  });
  const dom = host.querySelector('.pt-editor');
  const editor = dom && 'editor' in dom ? dom.editor : null;
  if (!(editor instanceof Editor)) throw new Error('no editor');
  return { host, editor, handle, body: () => saved.at(-1) ?? [] };
}

// The editor of the first text in a section.
function innerEditor(host: HTMLElement): Editor {
  const dom = host.querySelector('.sec-blocks-editor');
  const editor = dom && 'editor' in dom ? dom.editor : null;
  if (!(editor instanceof Editor)) throw new Error('no editor in the section');
  return editor;
}

const status = (host: HTMLElement) => host.querySelector('[role="status"]')?.textContent ?? '';
const listed = (host: HTMLElement) => [...host.querySelectorAll('[aria-label="Links to correct"] li')].map((li) => li.textContent);

function addressField(): HTMLInputElement {
  const input = document.querySelector<HTMLInputElement>('[role="dialog"] #link-href');
  if (!input) throw new Error('no address field');
  return input;
}

async function open(host: HTMLElement) {
  const item = host.querySelector<HTMLElement>('[aria-label="Links to correct"] button');
  if (!item) throw new Error('no link in the notice');
  await act(async () => item.click());
  await settle();
  return addressField();
}

async function apply(href: string) {
  const input = addressField();
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(input, href);
    input.dispatchEvent(new Event('input', { bubbles: true }));
  });
  await act(async () => {
    input.form?.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }));
  });
  await settle();
}

test('a stored link the site leaves out is named until its address is corrected', async () => {
  const { host, editor, body } = await mount([linked('/fine/', 'this', 'a'), linked(BAD, 'our offer')]);
  expect(status(host)).toBe("A link won't work on the site");
  expect(listed(host)).toEqual([`our offer ${BAD}`]);

  const input = await open(host);
  const { from, to } = editor.state.selection;
  expect(editor.state.doc.textBetween(from, to)).toBe('our offer');
  expect(input.value).toBe(BAD);
  expect(document.querySelector('[role="dialog"] [role="alert"]')?.textContent).toContain('Write a lone % as %25.');

  await apply('https://example.com/100%25');
  expect(body()).toEqual([linked('/fine/', 'this', 'a'), linked('https://example.com/100%25', 'our offer')]);
  expect(status(host)).toBe('');
  expect(listed(host)).toEqual([]);
});

test('a pasted link is named too', async () => {
  const { host, editor } = await mount([linked('/fine/', 'this')]);
  expect(listed(host)).toEqual([]);
  await act(async () => void editor.view.pasteHTML(`<p>See <a href="${BAD}">the <strong>big</strong> sale</a> or <a href="https://example.com/">this</a></p>`));
  await settle();
  expect(listed(host)).toEqual([`the big sale ${BAD}`]);
  await open(host);
  await apply('');
  expect(listed(host)).toEqual([]);
});

test('a phone number stored with spaces is named, and needs only Apply', async () => {
  const { host, body } = await mount([linked('tel:+1 555 0100', 'call us')]);
  expect(listed(host)).toEqual(['call us tel:+1 555 0100']);
  await open(host);
  await apply('tel:+1 555 0100');
  expect(body()).toEqual([linked('tel:+15550100', 'call us')]);
  expect(listed(host)).toEqual([]);
});

test('an address the editor removes is named with its text, and can be corrected or left out', async () => {
  const removed = 'Removed here. Saving stores the text without it.';
  const { host, body } = await mount([linked('/a\\b/', 'the plan', 'a'), linked('javascript:alert(1)', 'a script', 'b')]);
  expect(status(host)).toBe("2 links won't work on the site");
  expect(listed(host)).toEqual([`the plan /a\\b/${removed}`, `a script javascript:alert(1)${removed}`]);
  expect(host.querySelector('.pt-editor a')).toBeNull();

  expect((await open(host)).value).toBe('/a\\b/');
  await apply('/a/b/');
  expect(host.querySelector('.pt-editor a')?.getAttribute('href')).toBe('/a/b/');
  expect(listed(host)).toEqual([`a script javascript:alert(1)${removed}`]);

  await open(host);
  await apply('');
  expect(listed(host)).toEqual([]);
  expect(JSON.stringify(body())).not.toContain('javascript');
  expect(JSON.stringify(body())).toContain('a script');
});

test('a link in an FAQ answer or a column is corrected from the notice', async () => {
  const faq: PTObject = { _type: 'sectionFaq', _key: 'faq', items: [{ question: 'One?', answer: [] }, { question: 'Two?', answer: [linked(BAD, 'the terms')] }] };
  const columns: PTObject = { _type: 'sectionColumns', _key: 'cols', columns: [{ blocks: [linked(BAD, 'the prices')] }, { blocks: [] }] };
  const selected: string[] = [];
  const { host, body } = await mount([faq, columns], { selected });
  expect(listed(host)).toEqual([`the terms ${BAD}`, `the prices ${BAD}`]);

  expect((await open(host)).value).toBe(BAD);
  expect(selected).toContain('faq');
  await apply('/terms/');
  expect(body()[0]).toEqual({ ...faq, items: [{ question: 'One?', answer: [] }, { question: 'Two?', answer: [linked('/terms/', 'the terms')] }] });
  await open(host);
  await apply('/prices/');
  expect(body()[1]).toEqual({ ...columns, columns: [{ blocks: [linked('/prices/', 'the prices')] }, { blocks: [] }] });
  expect(listed(host)).toEqual([]);
});

const REMOVED = 'Removed here. Saving stores the text without it.';
const PLANS = `the plans /plans\\old/${REMOVED}`;
const PRICING = `the prices /pricing\\old/${REMOVED}`;

for (const [name, section] of [
  ['a column', (blocks: PTObject[]): PTObject => ({ _type: 'sectionColumns', _key: 'sec', columns: [{ blocks }, { blocks: [linked('/other\\old/', 'the rest', 'o')] }] })],
  ['an FAQ answer', (answer: PTObject[]): PTObject => ({ _type: 'sectionFaq', _key: 'sec', items: [{ question: 'One?', answer }, { question: 'Two?', answer: [linked('/other\\old/', 'the rest', 'o')] }] })],
] as const) {
  test(`a link removed on load in ${name} stays in the notice while the text around it is edited`, async () => {
    const rest = `the rest /other\\old/${REMOVED}`;
    const { host, editor, body } = await mount([section([linked('/plans\\old/', 'the plans', 'a'), linked('/pricing\\old/', 'the prices', 'b')])]);
    const saved = () => JSON.stringify(body());
    const inner = () => innerEditor(host);
    const step = async (run: () => void) => {
      await act(async () => run());
      await settle();
    };
    expect(listed(host)).toEqual([PLANS, PRICING, rest]);

    await step(() => inner().commands.insertContentAt(1, 'Please '));
    expect(listed(host)).toEqual([PLANS, PRICING, rest]);
    expect(saved()).toContain('Please ');
    expect(saved()).not.toMatch(/plans\\\\old|pricing\\\\old/);
    // The other text of the section was not edited, so it is stored as it was.
    expect(saved()).toContain('/other\\\\old/');

    await open(host);
    await apply('/plans/');
    expect(listed(host)).toEqual([PRICING, rest]);
    expect(saved()).toContain('"/plans/"');

    await step(() => editor.commands.undo());
    expect(listed(host)[1]).toBe(PRICING);
    await step(() => editor.commands.redo());
    expect(listed(host)).toEqual([PRICING, rest]);
    await step(() => inner().commands.insertContentAt(1, 'So: '));
    expect(listed(host)).toEqual([PRICING, rest]);
    expect(saved()).not.toMatch(/plans\\\\old|pricing\\\\old/);

    expect((await open(host)).value).toBe('/pricing\\old/');
    await apply('/pricing/');
    expect(listed(host)).toEqual([rest]);
    expect(saved()).toContain('"/pricing/"');
  });
}

test('undoing the removal of a link in an edited answer brings it back to be corrected', async () => {
  const { host, editor, body } = await mount([{ _type: 'sectionFaq', _key: 'faq', items: [{ question: 'One?', answer: [linked('/plans\\old/', 'the plans')] }] }]);
  await act(async () => void innerEditor(host).commands.insertContentAt(1, 'Please '));
  await settle();
  // A new undo step, and not one with the typing.
  await act(async () => void editor.view.dispatch(closeHistory(editor.state.tr)));
  await open(host);
  await apply('');
  expect(listed(host)).toEqual([]);
  await act(async () => void editor.commands.undo());
  await settle();
  expect(listed(host)).toEqual([PLANS]);
  await act(async () => void innerEditor(host).commands.insertContentAt(1, 'So: '));
  await settle();
  expect(listed(host)).toEqual([PLANS]);
  await open(host);
  await apply('/plans/');
  expect(listed(host)).toEqual([]);
  expect(JSON.stringify(body())).toContain('"/plans/"');
});

test('typing in the preview and duplicating a section keep the links removed on load in its edited texts', async () => {
  const { host, handle } = await mount([{ _type: 'sectionFaq', _key: 'faq', items: [{ question: 'One?', answer: [linked('/plans\\old/', 'the plans')] }, { question: 'Two?', answer: [] }] }]);
  await act(async () => void innerEditor(host).commands.insertContentAt(1, 'Please '));
  await settle();
  await act(async () => void handle.current?.writeText('faq', 'items.1.question', 'Second?', 'typing'));
  await settle();
  expect(listed(host)).toEqual([PLANS]);
  await act(async () => void handle.current?.liveEdit({ type: 'action', action: 'duplicate', key: 'faq' }));
  await settle();
  expect(listed(host)).toEqual([PLANS, PLANS]);
});

test('a link removed on load is forgotten once it is corrected, also when that link is removed later', async () => {
  const { host, editor, body } = await mount([linked('/plans\\old/', 'the plans')]);
  await open(host);
  await apply('/plans/');
  expect(listed(host)).toEqual([]);
  const link = [...host.querySelectorAll<HTMLElement>('.toolbar button')].find((b) => b.textContent === 'Link');
  await act(async () => link?.click());
  await settle();
  expect(addressField().value).toBe('/plans/');
  await apply('');
  expect(listed(host)).toEqual([]);
  expect(JSON.stringify(body())).not.toContain('href');

  await act(async () => void (editor.commands.undo() && editor.commands.undo()));
  await settle();
  expect(listed(host)).toEqual([PLANS]);
});

test('a link in a collapsed section leads to its card', async () => {
  const { host } = await mount([{ _type: 'sectionFaq', _key: 'faq', collapsed: true, items: [{ question: 'One?', answer: [linked(BAD, 'the terms')] }] }]);
  await act(async () => host.querySelector<HTMLElement>('[aria-label="Links to correct"] button')?.click());
  await settle();
  expect(document.querySelector('[role="dialog"]')).toBeNull();
  expect(document.activeElement?.className).toBe('sec-handle');
});

test('someone who cannot edit gets no notice', async () => {
  const { host } = await mount([linked(BAD, 'our offer')], { editable: false });
  expect(listed(host)).toEqual([]);
  expect(status(host)).toBe('');
});

test('a notice out of view is pointed to by a message, until its links are corrected', async () => {
  const add = spyOn(toastManager, 'add');
  const close = spyOn(toastManager, 'close');
  const rect = spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockReturnValue(new DOMRect(0, 100, 300, 80));
  try {
    const { host, editor } = await mount([linked(BAD, 'our offer')]);
    expect(add).not.toHaveBeenCalled();
    rect.mockReturnValue(new DOMRect(0, -500, 300, 80));
    await act(async () => void editor.view.pasteHTML(`<p><a href="${BAD}">the sale</a></p>`));
    await settle();
    expect(add.mock.calls.map(([toast]) => toast.description)).toEqual(["2 links won't work on the site"]);
    const { id } = add.mock.calls[0]?.[0] ?? {};
    close.mockClear();
    await open(host);
    await apply('/sale/');
    expect(listed(host)).toHaveLength(1);
    expect(close).toHaveBeenCalledWith(id);
  } finally {
    for (const spy of [add, close, rect]) spy.mockRestore();
  }
});

/// <reference types="bun" />
import '../test-dom';
import { afterEach, expect, spyOn, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { Editor } from '@tiptap/core';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import type { PTObject } from '../pt/convert';
import { toastManager } from '../toast';
import { BodyEditor } from './BodyEditor';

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
  return { host, editor, body: () => saved.at(-1) ?? [] };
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

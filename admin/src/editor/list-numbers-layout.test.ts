/// <reference types="bun" />
import '../test-dom';
import { expect, test } from 'bun:test';
import { Editor } from '@tiptap/core';
import { type PTObject, toEditor } from '../pt/convert';
import { ptExtensions } from '../pt/extensions';

// A marker's number is in no DOM API, so both sides draw it as that many marks
// inside the line, and a real engine measures where the text then starts.

const block = (text: string, extra: Record<string, unknown> = {}): PTObject => ({ _type: 'block', _key: text, style: 'normal', markDefs: [], children: [{ _type: 'span', _key: `s-${text}`, text, marks: [] }], ...extra });
const bullet = (text: string, level = 1) => block(text, { listItem: 'bullet', level });
const number = (text: string, level = 1, extra: Record<string, unknown> = {}) => block(text, { listItem: 'number', level, ...extra });

const body: PTObject[] = [
  bullet('b1'), bullet('b2'),
  number('after-bullets'), number('nested', 2), number('nested-2', 2), number('back'), number('nested-again', 2),
  bullet('nested-bullet', 2), number('after-nested-bullet'),
  bullet('b3'), number('restart'),
  block('paragraph'),
  number('after-paragraph', 3, { itemKind: 'check' }), number('one-deeper', 3),
  { _type: 'sectionCta', _key: 'cta', heading: 'Go' },
  number('after-section'),
  { _type: 'image', _key: 'img', src: '/media/a.png', alt: '', width: 1, height: 1 },
  number('after-image'),
  // Shown as a raw box in the editor, listed by the page all the same.
  number('raw', 1, { style: 1 }),
  number('after-raw'),
];

// The raw box draws no number.
const expected = {
  'after-bullets': 1, nested: 1, 'nested-2': 2, back: 2, 'nested-again': 1, 'after-nested-bullet': 3, restart: 1,
  'after-paragraph': 1, 'one-deeper': 1, 'after-section': 1, 'after-image': 1, 'after-raw': 3,
};

function read(css: string, html: string, items: string): string {
  document.head.innerHTML = '';
  document.head.appendChild(document.createElement('style')).textContent = css;
  document.body.innerHTML = html;
  const numbers: Record<string, number> = {};
  for (const item of document.querySelectorAll(items)) {
    const range = document.createRange();
    const words = document.createTreeWalker(item, NodeFilter.SHOW_TEXT).nextNode();
    if (!words) continue;
    range.selectNodeContents(words);
    const ruler = item.appendChild(document.createElement('span'));
    ruler.textContent = 'x'.repeat(10);
    const mark = ruler.getBoundingClientRect().width / 10;
    ruler.remove();
    // The marker is one x per count, then ". ".
    numbers[words.textContent ?? ''] = Math.round((range.getBoundingClientRect().left - item.getBoundingClientRect().left) / mark) - 2;
  }
  return JSON.stringify(numbers);
}

test('the editor numbers its lists as the published page does', async () => {
  const text = async (path: string) => Bun.file(new URL(path, import.meta.url)).text();
  const marks = `@counter-style marks { system: symbolic; symbols: "x"; }
    li, .pt-li { list-style-position: inside !important; font: 16px/1.5 monospace !important; margin: 0 !important; padding: 0 !important; }
    ol > li, .pt-li-number { list-style-type: marks !important; }`;
  const css = `${await text('../styles.css')}\n${await text('editor.css')}\n${marks}`;
  const { toHTML }: { toHTML: (blocks: PTObject[]) => string } = await import(new URL('../../../web/src/lib/portabletext.ts', import.meta.url).pathname);

  const editor = new Editor({ element: document.createElement('div'), extensions: ptExtensions(), content: toEditor(body) });
  const typed = `<div class="ed"><div class="body-editor"><div class="pt-editor">${editor.view.dom.innerHTML}</div></div></div>`;
  editor.destroy();

  await using view = new Bun.WebView({ backend: process.platform === 'darwin' ? 'webkit' : { type: 'chrome', url: false } });
  await view.navigate('data:text/html,<!doctype html><title>Numbers</title>');
  const measure = async (html: string, items: string): Promise<unknown> =>
    JSON.parse(String(await view.evaluate(`(${read.toString()})(${JSON.stringify(css)}, ${JSON.stringify(html)}, ${JSON.stringify(items)})`)));

  // The page leaves the section and the image to other components, so only its
  // text runs are rendered here, one at a time as PortableText.astro does.
  const runs: PTObject[][] = [[]];
  for (const b of body) b._type === 'block' ? runs.at(-1)?.push(b) : runs.push([]);
  const page = await measure(runs.map(toHTML).join('<hr>'), 'ol > li');

  expect(page).toEqual({ ...expected, raw: 2 });
  expect(await measure(typed, '.pt-li-number')).toEqual(expected);
}, 30_000);

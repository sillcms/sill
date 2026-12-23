/// <reference types="bun" />
import '../test-dom';
import { expect, test } from 'bun:test';
import { Editor } from '@tiptap/core';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import type { PTObject } from '../pt/convert';
import { BodyEditor } from './BodyEditor';

const paragraph: PTObject = {
  _type: 'block',
  _key: 'b1',
  style: 'normal',
  markDefs: [],
  children: [{ _type: 'span', _key: 's1', text: 'Say first words', marks: [] }],
};

test('clicking a comment mark selects its thread', async () => {
  const host = document.createElement('div');
  document.body.append(host);
  const root = createRoot(host);
  const selected: string[] = [];
  await act(async () =>
    root.render(
      <BodyEditor
        initial={[paragraph]}
        language={{ code: 'en', direction: 'ltr' }}
        defaultLanguage={{ code: 'en', direction: 'ltr' }}
        onChange={() => {}}
        labelledBy="l"
        marks={[{ id: 'thread-1', anchor: { block_id: 'b1', quote: 'first', start: 4, end: 9 } }]}
        activeMark={null}
        onComment={() => {}}
        onMarkSelect={(id) => selected.push(id)}
      />,
    ),
  );
  await act(async () => new Promise((resolve) => setTimeout(resolve, 0)));
  const dom = host.querySelector('.ProseMirror');
  const editor = dom && 'editor' in dom ? dom.editor : null;
  if (!(editor instanceof Editor)) throw new Error('no editor');

  const mark = host.querySelector('.ed-cmark');
  if (!(mark instanceof HTMLElement)) throw new Error('no comment mark');
  await act(async () => {
    mark.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true, clientX: 4, clientY: 4 }));
  });

  expect(selected).toEqual(['thread-1']);
  await act(async () => root.unmount());
  host.remove();
});

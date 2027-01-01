/// <reference types="bun" />
import './test-dom';
import { afterEach, expect, test } from 'bun:test';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { holdTabAtDialogEdge } from './focus-guard';
import { Dialog } from './ui/Overlay';

let cleanUp = () => {};
afterEach(async () => {
  await act(async () => cleanUp());
  document.body.innerHTML = '';
});

// Whether the browser would act on the key where the focus is.
function pressed(key: string, shiftKey = false): boolean {
  const event = new KeyboardEvent('keydown', { key, shiftKey, bubbles: true, cancelable: true });
  (document.activeElement ?? document.body).dispatchEvent(event);
  return !event.defaultPrevented;
}

test('Tab waits at the edge of an open dialog until focus is back inside', async () => {
  const release = holdTabAtDialogEdge(document);
  const root = createRoot(document.body.appendChild(document.createElement('div')));
  cleanUp = () => {
    root.unmount();
    release();
  };
  await act(async () =>
    root.render(
      <Dialog open title="Delete the page?">
        <button type="button" id="first">Delete</button>
        <button type="button" id="last">Cancel</button>
      </Dialog>,
    ),
  );
  const edges = [...document.querySelectorAll<HTMLElement>('[data-base-ui-focus-guard]')];
  expect(edges).toHaveLength(2);
  for (const edge of edges) {
    edge.focus();
    expect(document.activeElement).toBe(edge);
    expect(pressed('Tab')).toBe(false);
    expect(pressed('Tab', true)).toBe(false);
    expect(pressed('a')).toBe(true);
  }
  document.querySelector<HTMLElement>('#last')?.focus();
  expect(pressed('Tab')).toBe(true);
});

/// <reference types="bun" />
import './test-dom';
import { afterEach, expect, test } from 'bun:test';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { showToast } from './toast';
import { Toasts } from './Toasts';
import { Dialog } from './ui/Overlay';

let unmount = async () => {};
afterEach(async () => {
  await unmount();
  unmount = async () => {};
  document.body.innerHTML = '';
});

const settle = () => act(async () => new Promise((resolve) => setTimeout(resolve, 30)));
const messages = () => [...document.querySelectorAll('.ui-toast-text')].map((t) => t.textContent);

async function mount(keepMessages: boolean) {
  const root = createRoot(document.body.appendChild(document.createElement('div')));
  const render = (open: boolean) =>
    act(async () =>
      root.render(
        <>
          <Dialog open={open} title="New topic" keepMessages={keepMessages} />
          <Toasts />
        </>,
      ),
    );
  unmount = () => act(async () => root.unmount());
  await render(false);
  await act(async () => {
    showToast('Saved “Climate”.');
    showToast('Text section deleted.', { label: 'Undo', onClick: () => {} });
  });
  expect(messages().sort()).toEqual(['Saved “Climate”.', 'Text section deleted.']);
  await render(true);
  await settle();
}

test('opening a dialog closes the messages that offer nothing, and later ones show', async () => {
  await mount(false);
  expect(messages()).toEqual(['Text section deleted.']);
  await act(async () => showToast('Could not save.'));
  await settle();
  expect(messages()).toContain('Could not save.');
});

test('a dialog that opens by itself leaves the messages', async () => {
  await mount(true);
  expect(messages().sort()).toEqual(['Saved “Climate”.', 'Text section deleted.']);
});

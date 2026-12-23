/// <reference types="bun" />
import './test-dom';
import { afterEach, expect, jest, test } from 'bun:test';
import { initCopyButtons } from '../../web/src/scripts/copy-command';

// The site's Copy buttons (web/src/scripts/copy-command.ts), run here because this package has a DOM for tests.

const realClipboard = Object.getOwnPropertyDescriptor(navigator, 'clipboard');
afterEach(() => {
  jest.useRealTimers();
  document.body.innerHTML = '';
  if (realClipboard) Object.defineProperty(navigator, 'clipboard', realClipboard);
  else Reflect.deleteProperty(navigator, 'clipboard');
});

function setUp(writeText: (text: string) => Promise<void>) {
  Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText } });
  jest.useFakeTimers();
  document.body.innerHTML = ['go install a\n', 'go install b\n'].map((c) => `<div data-copy-command><pre><code>${c}</code></pre></div>`).join('');
  initCopyButtons();
  return [...document.querySelectorAll('[data-copy-command]')].map((box) => {
    const button = box.querySelector('button');
    const status = box.querySelector('[role="status"]');
    if (!button || !status) throw new Error('no copy button');
    return {
      button,
      status,
      copy: async () => {
        button.click();
        for (let i = 0; i < 4; i++) await Promise.resolve();
      },
    };
  });
}

test('each box copies its own command, says so and resets', async () => {
  const copied: string[] = [];
  const [a, b] = setUp(async (text) => void copied.push(text));
  if (!a || !b) throw new Error('no boxes');
  await b.copy();
  expect(copied).toEqual(['go install b']);
  expect([a.button.textContent, b.button.textContent]).toEqual(['Copy', 'Copied']);
  expect([a.status.textContent, b.status.textContent]).toEqual(['', 'Copied']);
  await a.copy();
  expect(copied).toEqual(['go install b', 'go install a']);
  jest.advanceTimersByTime(3000);
  expect([a.button.textContent, b.button.textContent]).toEqual(['Copy', 'Copy']);
  expect([a.status.textContent, b.status.textContent]).toEqual(['', '']);
});

test('copying A, B, then A again changes the text of A’s live region', async () => {
  const [a, b] = setUp(async () => {});
  if (!a || !b) throw new Error('no boxes');
  await a.copy();
  const first = a.status.textContent;
  await b.copy();
  await a.copy();
  expect(a.status.textContent).not.toBe(first);
  expect(a.status.textContent?.trim()).toBe('Copied');
});

test('a refused clipboard says the copy failed', async () => {
  const [a] = setUp(() => Promise.reject(new Error('denied')));
  if (!a) throw new Error('no box');
  await a.copy();
  expect([a.button.textContent, a.status.textContent]).toEqual(['Copy failed', 'Copy failed']);
});

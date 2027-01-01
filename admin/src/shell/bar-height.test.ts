/// <reference types="bun" />
import '../test-dom';
import { expect, test } from 'bun:test';
import { shareBarHeight } from './bar-height';

test('what sticks below the top bar learns its height, also when its buttons wrap to another row', () => {
  let resized: () => void = () => {};
  const watched: Element[] = [];
  const before = Object.getOwnPropertyDescriptor(globalThis, 'ResizeObserver');
  Object.defineProperty(globalThis, 'ResizeObserver', {
    configurable: true,
    writable: true,
    value: class {
      constructor(run: () => void) {
        resized = run;
      }
      observe(el: Element) {
        watched.push(el);
      }
      disconnect() {
        watched.length = 0;
      }
    },
  });
  try {
    const bar = document.createElement('header');
    let height = 56;
    Object.defineProperty(bar, 'offsetHeight', { get: () => height });
    const shared = () => document.documentElement.style.getPropertyValue('--shell-top-h');

    const stop = shareBarHeight(bar);
    expect(watched).toEqual([bar]);
    expect(shared()).toBe('56px');
    height = 97;
    resized();
    expect(shared()).toBe('97px');
    stop();
    expect(watched).toEqual([]);
    expect(shared()).toBe('');
  } finally {
    if (before) Object.defineProperty(globalThis, 'ResizeObserver', before);
    else Reflect.deleteProperty(globalThis, 'ResizeObserver');
  }
});

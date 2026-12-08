/// <reference types="bun" />
import { expect, test } from 'bun:test';
import { runLimited } from './bulk';

test('runs at most the limit at once and returns failures in order', async () => {
  let active = 0;
  let peak = 0;
  const items = Array.from({ length: 12 }, (_, i) => i);
  const failed = await runLimited(items, 5, async (i) => {
    active++;
    peak = Math.max(peak, active);
    await new Promise((r) => setTimeout(r, 5 + (i % 3)));
    active--;
    if (i % 4 === 1) throw new Error('nope');
  });
  expect(peak).toBe(5);
  expect(failed).toEqual([1, 5, 9]);
});

test('an empty list runs nothing', async () => {
  expect(await runLimited([], 5, async () => {})).toEqual([]);
});

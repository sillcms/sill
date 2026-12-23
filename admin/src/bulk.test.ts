/// <reference types="bun" />
import { expect, test } from 'bun:test';
import { bulkRefusalText, runLimited } from './bulk';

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

test('a refusal names each entry with its reason in plain words', () => {
  expect(
    bulkRefusalText('publish', 'you can’t publish this entry', [
      { title: 'Winter menu', reason: 'forbidden' },
      { title: '', reason: 'approval required' },
      { title: 'Carte', reason: 'the tag is in another language than the entry' },
    ]),
  ).toBe(
    'Could not publish 3 entries:\n“Winter menu”: you can’t publish this entry\n“Untitled”: it needs an approval first\n“Carte”: the tag is in another language than the entry',
  );
});

test('a long list of refusals names the first few and counts the rest', () => {
  const refused = Array.from({ length: 7 }, (_, i) => ({ title: `Entry ${i + 1}`, reason: 'not found' }));
  const lines = bulkRefusalText('trash', '', refused).split('\n');
  expect(lines).toHaveLength(6);
  expect(lines[0]).toBe('Could not trash 7 entries:');
  expect(lines[4]).toBe('“Entry 4”: it no longer exists');
  expect(lines[5]).toBe('and 3 more');
});

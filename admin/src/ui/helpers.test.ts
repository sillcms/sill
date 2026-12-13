import { describe, expect, test } from 'bun:test';
import { avatarTone, charCount, initials, isCreateRow, pageItems, rangeText, withCreateRow } from './helpers';

describe('initials', () => {
  test('takes the first and last word', () => {
    expect(initials('Noa Ben Ami')).toBe('NA');
    expect(initials('  dana   levi ')).toBe('DL');
  });
  test('one word gives one letter, nothing gives nothing', () => {
    expect(initials('Omer')).toBe('O');
    expect(initials('   ')).toBe('');
  });
  test('keeps a letter outside the BMP whole', () => {
    expect(initials('𝒜da Lovelace')).toBe('𝒜L');
  });
});

describe('avatarTone', () => {
  test('is stable for a name and spreads across tones', () => {
    expect(avatarTone('Dana Levi')).toBe(avatarTone('Dana Levi'));
    const tones = new Set(
      ['Dana Levi', 'Omer Katz', 'Noa Ben Ami', 'Yael Cohen', 'Itai', 'Ruth', 'Ari'].map(avatarTone),
    );
    expect(tones.size).toBeGreaterThan(1);
    for (const t of tones) expect(t >= 1 && t <= 5).toBe(true);
  });
});

test('charCount', () => {
  expect(charCount(58, 160)).toBe('58 of 160 characters');
});

describe('pageItems', () => {
  test('matches the kit: page 2 of 6', () => {
    expect(pageItems(2, 6)).toEqual([1, 2, 3, 'gap', 6]);
  });
  test('gaps on both sides in the middle', () => {
    expect(pageItems(10, 20)).toEqual([1, 'gap', 9, 10, 11, 'gap', 20]);
  });
  test('shows a single hidden page instead of a gap', () => {
    expect(pageItems(4, 7)).toEqual([1, 2, 3, 4, 5, 6, 7]);
  });
  test('one page, and the last page', () => {
    expect(pageItems(1, 1)).toEqual([1]);
    expect(pageItems(6, 6)).toEqual([1, 'gap', 5, 6]);
  });
});

describe('rangeText', () => {
  test('clamps the last page to the total', () => {
    expect(rangeText(2, 50, 284)).toBe('Showing 51–100 of 284');
    expect(rangeText(6, 50, 284)).toBe('Showing 251–284 of 284');
  });
  test('empty list', () => {
    expect(rangeText(1, 50, 0)).toBe('Showing 0 of 0');
  });
});

describe('withCreateRow', () => {
  const tags = ['Seasonal', 'Seafood'];
  const label = (t: string) => t;
  test('adds a create row when nothing matches exactly', () => {
    const items = withCreateRow(tags, ' sea ', label);
    expect(items).toEqual(['Seasonal', 'Seafood', { create: 'sea' }]);
    expect(isCreateRow(items[2])).toBe(true);
    expect(isCreateRow(items[0])).toBe(false);
  });
  test('no create row for an exact match in another case, or an empty query', () => {
    expect(withCreateRow(tags, 'seafood', label)).toEqual(tags);
    expect(withCreateRow(tags, '  ', label)).toEqual(tags);
  });
});

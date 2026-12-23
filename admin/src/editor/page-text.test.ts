/// <reference types="bun" />
import { expect, test } from 'bun:test';
import { pageTexts, readPageText, rebased, writePageText } from './page-text';

const cards = { _type: 'sectionCards', _key: 'c', heading: 'Cards', cards: [{ title: 'A', text: 'x', href: '/a' }, { title: 'B' }] };
const table = {
  _type: 'sectionComparison',
  heading: 'T',
  columns: [{ heading: 'One' }, { heading: 'Two' }],
  rows: [{ label: 'R', note: 'n', cells: [{ value: 'text', text: 'Free' }, { value: 'no', text: 'left over' }] }],
};

test('reads the text fields a section has, and no button, image, unknown or missing one', () => {
  expect(readPageText(cards, 'cards.1.title')).toBe('B');
  expect(readPageText(cards, 'label')).toBe('');
  expect(readPageText(table, 'rows.0.cells.0.text')).toBe('Free');
  expect(readPageText(table, 'rows.0.cells.1.text')).toBeNull();
  for (const field of ['cards.2.title', 'cards.0.href', 'cards.0.image.alt', 'quote', '__proto__.title', '']) {
    expect(readPageText(cards, field)).toBeNull();
    expect(writePageText(cards, field, 'x')).toBeNull();
  }
  expect(readPageText({ _type: 'sectionCta', button: { text: 'Go', href: '/' } }, 'button.text')).toBeNull();
});

test('a write changes only that field, and drops what the form drops when it is empty', () => {
  expect(writePageText(cards, 'cards.0.title', 'New')).toEqual({ text: 'New', block: { ...cards, cards: [{ title: 'New', text: 'x', href: '/a' }, { title: 'B' }] } });
  expect(writePageText(cards, 'heading', '')?.block).toEqual({ ...cards, heading: '' });
  expect(writePageText({ ...cards, label: 'L' }, 'label', '')?.block).toEqual(cards);
  expect(writePageText(table, 'rows.0.note', '')?.block).toEqual({ ...table, rows: [{ label: 'R', cells: table.rows[0]?.cells }] });
});

test('a badge and a link label typed on the page keep their limits and go when emptied', () => {
  const block = { ...cards, cards: [{ title: 'A', href: '/a', badge: 'New', linkLabel: 'See' }] };
  expect(writePageText(block, 'cards.0.badge', 'x'.repeat(40))?.text).toBe('x'.repeat(30));
  expect(writePageText(block, 'cards.0.linkLabel', 'x'.repeat(90))?.text).toBe('x'.repeat(80));
  expect(writePageText(block, 'cards.0.badge', '')?.block).toEqual({ ...cards, cards: [{ title: 'A', href: '/a', linkLabel: 'See' }] });
});

test('a single-line field takes no line breaks; a multi-line one keeps them', () => {
  expect(writePageText(cards, 'heading', 'a\r\nb')?.text).toBe('a b');
  expect(writePageText(cards, 'cards.0.text', 'a\r\nb')?.text).toBe('a\nb');
});

test('text past the limit is cut from what was inserted, counted in characters', () => {
  const at = (label: string, next: string) => writePageText({ ...cards, label }, 'label', next)?.text;
  const full = 'a'.repeat(79) + 'z';
  expect(at(full, `aaXY${full.slice(2)}`)).toBe(full);
  expect(at('ab', `a${'😀'.repeat(90)}b`)).toBe(`a${'😀'.repeat(78)}b`);
  // A text the form already let past the limit can only shrink.
  expect(at('b'.repeat(90), 'b'.repeat(89))).toBe('b'.repeat(89));
  expect(at('b'.repeat(90), 'b'.repeat(91))).toBe('b'.repeat(90));
});

test('spaces around a label, badge or link label do not count; those in a comparison cell do', () => {
  const label = ` ${'a'.repeat(79)}`;
  const at = (was: string, next: string) => writePageText({ ...cards, label: was }, 'label', next)?.text;
  expect(at(label, `${label}b`)).toBe(`${label}b`);
  expect(at(`${label}b`, `${label}bc`)).toBe(`${label}b`);
  expect(at(label, `${label}bc  `)).toBe(`${label}b`);
  const badge = { ...cards, cards: [{ title: 'A', badge: ` ${'a'.repeat(29)}` }] };
  expect(writePageText(badge, 'cards.0.badge', ` ${'a'.repeat(29)}b`)?.text).toBe(` ${'a'.repeat(29)}b`);
  expect(writePageText(table, 'rows.0.cells.0.text', ` ${'a'.repeat(120)}`)?.text).toBe(` ${'a'.repeat(119)}`);
});

test('a long run of spaces in a pasted label is cut without freezing the editor', () => {
  const at = (next: string) => writePageText({ ...cards, label: '' }, 'label', next)?.text;
  const spaces = ' '.repeat(50_000);
  const started = performance.now();
  expect(at('x'.repeat(81) + spaces)).toBe('x'.repeat(80));
  expect(at(`x${spaces}y`)).toBe(`x${' '.repeat(79)}`);
  expect(performance.now() - started).toBeLessThan(1000);
});

test('a change made on the text from before an undo is made on the restored text', () => {
  for (const [from, to, onto, text] of [
    ['AB', 'ABC', 'A', 'AC'],
    ['AB', 'XAB', 'A', 'XA'],
    ['AB', 'A', 'AB', 'A'],
    // Redo brought B back; the caret was after it.
    ['A', 'AC', 'AB', 'ABC'],
    ['one two', 'one 2', 'one', 'one2'],
    ['one two three', 'One two three', 'one three', 'One three'],
    ['aa', 'aaa', 'a', 'aa'],
    ['a😀', 'a😀b', 'a', 'ab'],
    ['AB', '', 'A', ''],
    ['AB', 'AB', 'xyz', 'xyz'],
  ] as const) {
    expect(rebased(from, to, onto)).toBe(text);
  }
});

test('pageTexts lists what the page draws, button texts included', () => {
  const hero = { _type: 'sectionHero', _key: 'h', heading: 'H', alignment: 'left', image: { src: '/a', alt: 'no' }, buttons: [{ text: 'Go', href: '/' }] };
  expect([...pageTexts(hero)]).toEqual([['heading', 'H'], ['buttons.0.text', 'Go']]);
});

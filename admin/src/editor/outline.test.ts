/// <reference types="bun" />
import { expect, test } from 'bun:test';
import { getSchema } from '@tiptap/core';
import { Node as ProseMirrorNode } from '@tiptap/pm/model';
import { EditorState } from '@tiptap/pm/state';
import { type PTObject, toEditor } from '../pt/convert';
import { ptExtensions } from '../pt/extensions';
import { mustAt } from '../test-utils';
import { buildOutline, resolveOutlineSelection, sameOutline } from './outline';

const schema = getSchema(ptExtensions());

function docFrom(body: readonly PTObject[]): ProseMirrorNode {
  return ProseMirrorNode.fromJSON(schema, toEditor(body));
}

function block(style: string, text: string, extra?: Record<string, unknown>): PTObject {
  return {
    _type: 'block',
    style,
    children: [{ _type: 'span', text }],
    ...extra,
  };
}

test('buildOutline returns empty list when body has no headings', () => {
  const doc = docFrom([
    block('normal', 'Opening paragraph'),
    block('blockquote', 'A quote'),
    block('h2', 'Not a heading when listItem is set', { listItem: 'bullet', level: 1 }),
    { _type: 'image', src: '/media/photo.png', alt: 'Photo', width: 800, height: 600 },
  ]);
  expect(buildOutline(doc)).toEqual([]);
  expect(buildOutline(docFrom([]))).toEqual([]);
});

test('buildOutline lists headings in order with indentation depths and positions', () => {
  const doc = docFrom([
    block('normal', 'Lead paragraph'),
    block('h2', 'Overview'),
    block('normal', 'Details'),
    block('h3', 'Architecture\nNotes'),
    block('h4', 'Storage'),
    block('h2', '   '),
  ]);
  const outline = buildOutline(doc);
  expect(outline).toEqual([
    { level: 2, depth: 0, text: 'Overview', pos: 17, skipped: false },
    { level: 3, depth: 1, text: 'Architecture Notes', pos: 36, skipped: false },
    { level: 4, depth: 2, text: 'Storage', pos: 56, skipped: false },
    { level: 2, depth: 0, text: '', pos: 65, skipped: false },
  ]);

  for (const item of outline) {
    const state = EditorState.create({ doc, selection: resolveOutlineSelection(doc, item.pos) });
    expect(state.selection.from).toBe(item.pos);
    expect(state.selection.$from.parent.attrs.style).toBe(`h${item.level}`);
  }
});

test('buildOutline marks skipped heading levels including missing initial H2', () => {
  const missingH2 = buildOutline(docFrom([block('h3', 'Starts at H3'), block('h4', 'Follows H3')]));
  expect(missingH2.map((h) => ({ level: h.level, depth: h.depth, skipped: h.skipped }))).toEqual([
    { level: 3, depth: 1, skipped: true },
    { level: 4, depth: 2, skipped: false },
  ]);

  const jumped = buildOutline(
    docFrom([
      block('h2', 'First section'),
      block('h4', 'Jumped over H3'),
      block('h4', 'Sibling H4'),
      block('h2', 'Second section'),
      block('h5', 'Jumped over H3 and H4'),
    ]),
  );
  expect(jumped.map((h) => ({ text: h.text, depth: h.depth, skipped: h.skipped }))).toEqual([
    { text: 'First section', depth: 0, skipped: false },
    { text: 'Jumped over H3', depth: 2, skipped: true },
    { text: 'Sibling H4', depth: 2, skipped: false },
    { text: 'Second section', depth: 0, skipped: false },
    { text: 'Jumped over H3 and H4', depth: 3, skipped: true },
  ]);
});

test('buildOutline shifts depth base when an imported body contains H1', () => {
  const outline = buildOutline(docFrom([block('h1', 'Imported title'), block('h2', 'Section'), block('h4', 'Skipped H3')]));
  expect(outline.map((h) => ({ level: h.level, depth: h.depth, skipped: h.skipped }))).toEqual([
    { level: 1, depth: 0, skipped: false },
    { level: 2, depth: 1, skipped: false },
    { level: 4, depth: 3, skipped: true },
  ]);
});

test('resolveOutlineSelection clamps out-of-range positions to valid cursor positions', () => {
  const doc = docFrom([block('h2', 'First'), block('normal', 'Last')]);
  const first = mustAt(buildOutline(doc), 0);
  expect(resolveOutlineSelection(doc, -10).from).toBe(first.pos);
  expect(resolveOutlineSelection(doc, 0).from).toBe(first.pos);
  expect(resolveOutlineSelection(doc, 9999).from).toBe(doc.content.size - 1);
});

test('sameOutline detects structural, text and position changes', () => {
  const a = buildOutline(docFrom([block('normal', 'Hi'), block('h2', 'Section')]));
  const b = buildOutline(docFrom([block('normal', 'Hi'), block('h2', 'Section')]));
  const shifted = buildOutline(docFrom([block('normal', 'Hello'), block('h2', 'Section')]));
  expect(sameOutline(a, b)).toBe(true);
  expect(sameOutline(a, shifted)).toBe(false);
  expect(sameOutline(a, [])).toBe(false);
});

const section = (type: string, key: string, extra: Record<string, unknown>): PTObject => ({ _type: type, _key: key, settings: {}, ...extra });
const brief = (body: PTObject[]) => buildOutline(docFrom(body)).map((h) => `${'  '.repeat(h.depth)}H${h.level} ${h.text}${h.skipped ? ' (skipped)' : ''}`);

test('the outline lists page section headings among the body headings, in page order and at the site levels', () => {
  const body = [
    section('sectionHero', 's1', { heading: 'Welcome\n home' }),
    block('h3', 'In the text'),
    section('sectionCards', 's2', { heading: 'Plans', cards: [{ title: 'Free' }, { title: ' ' }, { title: 'Paid' }] }),
    section('sectionCards', 's3', { cards: [{ title: 'Alone' }] }),
    section('sectionColumns', 's4', { columns: [{ blocks: [block('normal', 'Text'), block('h2', 'Left')] }, { blocks: [block('h3', 'Right'), block('h4', 'Deeper')] }] }),
    section('sectionQuote', 's5', { quote: 'Said', name: 'Someone' }),
    section('sectionFaq', 's6', { heading: '', items: [] }),
    section('sectionCta', 's7', { heading: 'Not shown', settings: { hidden: true } }),
  ];
  expect(brief(body)).toEqual(['H2 Welcome home', '  H3 In the text', 'H2 Plans', '  H3 Free', '  H3 Paid', 'H2 Alone', 'H2 Left', '  H3 Right', '    H4 Deeper']);
  expect(buildOutline(docFrom(body)).map((h) => h.section)).toEqual([
    { key: 's1', field: 'heading' },
    undefined,
    { key: 's2', field: 'heading' },
    { key: 's2', field: 'cards.0.title' },
    { key: 's2', field: 'cards.2.title' },
    { key: 's3', field: 'cards.0.title' },
    { key: 's4', field: 'columns.0', nth: 0 },
    { key: 's4', field: 'columns.1', nth: 0 },
    { key: 's4', field: 'columns.1', nth: 1 },
  ]);
});

test('a level is skipped or not by the heading before it on the page, in a section or not', () => {
  expect(brief([section('sectionHero', 's1', { heading: 'Top' }), block('h3', 'Under it')])).toEqual(['H2 Top', '  H3 Under it']);
  expect(brief([section('sectionHero', 's1', { heading: 'Top' }), block('h4', 'Too deep')])).toEqual(['H2 Top', '    H4 Too deep (skipped)']);
  expect(brief([section('sectionHero', 's1', { heading: '' }), block('h3', 'First')])).toEqual(['  H3 First (skipped)']);
});

test('sameOutline sees a heading move to another field of its section', () => {
  const cards = (...titles: string[]) => buildOutline(docFrom([section('sectionCards', 's1', { cards: titles.map((title) => ({ title })) })]));
  expect(sameOutline(cards('A', ''), cards('A', ''))).toBe(true);
  expect(sameOutline(cards('A', ''), cards('', 'A'))).toBe(false);
});

/// <reference types="bun" />
import { getSchema } from '@tiptap/core';
import { Transform } from '@tiptap/pm/transform';
import { describe, expect, test } from 'bun:test';
import { fromEditor, MARK, NODE, type PMNode, setKeySource, toEditor } from './convert';
import { ptExtensions } from './extensions';
import { must, mustAt } from '../test-utils';
import bodies from './fixtures/bodies.json';

const schema = getSchema(ptExtensions());

// The document as the editor holds it: parsed by the real schema and written
// back, the way TipTap's getJSON() returns it.
const throughEditor = (body: unknown[]) => schema.nodeFromJSON(toEditor(body)).toJSON() as PMNode;

function hasStringType(value: object): value is { _type: string } {
  return '_type' in value && typeof value._type === 'string';
}

let n = 0;
setKeySource(() => `k${++n}`);

describe('round trip', () => {
  for (const [name, body] of Object.entries(bodies)) {
    test(`${name} comes back byte-identical`, () => {
      expect(JSON.stringify(fromEditor(throughEditor(body)))).toBe(JSON.stringify(body));
    });
  }

  // Names every object has, which a lookup in a plain object finds.
  for (const name of ['constructor', 'toString', '__proto__'])
    test(`a mark or a block named ${name} comes back unchanged`, () => {
      const span = { _type: 'span', _key: 's', text: 'Kept', marks: [name] };
      const body = [
        { _type: 'block', _key: 'a', style: 'normal', markDefs: [], children: [span] },
        { _type: name, _key: 'b', text: 'Kept too' },
      ];
      expect(fromEditor(throughEditor(body))).toEqual(body);
    });

  test('a link stored without an address comes back without one', () => {
    const body = [
      {
        _type: 'block',
        _key: 'a',
        markDefs: [{ _type: 'link', _key: 'l' }],
        children: [{ _type: 'span', _key: 's', text: 'Later', marks: ['l'] }],
      },
    ];
    expect(fromEditor(throughEditor(body))).toStrictEqual(body);
  });

  test('an empty body stays empty', () => {
    expect(fromEditor(throughEditor([]))).toEqual([]);
  });
});

test('a text is drawn by its style, and as a paragraph when the editor does not know it', () => {
  const type = must(schema.nodes[NODE.text], 'text node');
  const toDOM = must(type.spec.toDOM, 'text toDOM');
  const drawn = (style: string) => toDOM(type.create({ style }));
  expect(drawn('h2')).toEqual(['h2', {}, 0]);
  for (const style of ['intro', 'constructor', 'toString', '__proto__']) expect(drawn(style)).toEqual(['p', {}, 0]);
});

describe('blocks the editor cannot edit', () => {
  test('become raw nodes holding the stored object', () => {
    const body = bodies['blocks of types the editor does not edit'];
    const doc = throughEditor(body);
    expect(doc.content?.map((c) => c.type)).toEqual([NODE.raw, NODE.raw, NODE.image]);
    expect(mustAt(doc.content, 0).attrs?.block).toEqual(mustAt(body, 0));
  });
});

describe('images', () => {
  test('the decorative flag stays an editable image attribute', () => {
    const body = [{ _type: 'image', src: '/media/a.png', alt: '', decorative: true, width: 10, height: 20 }];
    const doc = throughEditor(body);
    expect(mustAt(doc.content, 0).attrs?.decorative).toBe(true);
    expect(fromEditor(doc)).toEqual(body);
  });

  test('an absent decorative flag stays absent', () => {
    const body = [{ _type: 'image', src: '/media/a.png', alt: 'A', width: 10, height: 20 }];
    const doc = throughEditor(body);
    expect(mustAt(doc.content, 0).attrs?.decorative).toBeNull();
    expect(fromEditor(doc)).toEqual(body);
  });
});

describe('edits', () => {
  test('text typed into an existing span stays in it', () => {
    const body = bodies['seed home (scripts/link-check-seed.ts)'];
    const doc = throughEditor(body);
    const text = mustAt(mustAt(doc.content, 0).content, 0);
    text.text = 'About our team';
    const out = fromEditor(doc);
    const originalBlock = mustAt(body, 0);
    if (!hasStringType(originalBlock)) throw new Error('fixture block has no _type');
    const originalSpan = mustAt(originalBlock.children, 0);
    if (!hasStringType(originalSpan)) throw new Error('fixture span has no _type');
    expect(mustAt(out, 0)).toEqual({ ...originalBlock, children: [{ ...originalSpan, text: 'About our team' }] });
  });

  test('a new paragraph gets keys, a normal style and an empty markDefs', () => {
    n = 0;
    const doc = throughEditor(bodies['api content_test: span without keys']);
    doc.content!.push({ type: NODE.text, content: [{ type: 'text', text: 'New', marks: [{ type: 'bold' }] }] });
    expect(mustAt(fromEditor(schema.nodeFromJSON(doc).toJSON()), 1)).toEqual({
      _type: 'block',
      _key: 'k2',
      style: 'normal',
      markDefs: [],
      children: [{ _type: 'span', _key: 'k1', text: 'New', marks: ['strong'] }],
    });
  });

  test('a link added in the editor gets a definition; a removed one loses it', () => {
    n = 0;
    const body = bodies['seed home (scripts/link-check-seed.ts)'];
    const doc = throughEditor(body);
    const first = mustAt(mustAt(doc.content, 0).content, 0);
    first.marks = must(first.marks, 'first marks').filter((m) => m.type !== MARK.link);
    const second = mustAt(mustAt(doc.content, 1).content, 0);
    second.marks = [...must(second.marks, 'second marks').filter((m) => m.type !== MARK.link), { type: MARK.link, attrs: { key: null, href: '/news/' } }];
    const out = fromEditor(schema.nodeFromJSON(doc).toJSON());
    expect(mustAt(out, 0).markDefs).toEqual([]);
    expect(mustAt(out, 0).children).toEqual([{ _type: 'span', _key: 's1', text: 'About us', marks: [] }]);
    expect(mustAt(out, 1).markDefs).toEqual([{ _type: 'link', _key: 'k1', href: '/news/' }]);
    expect(mustAt(out, 1).children).toEqual([{ _type: 'span', _key: 's1', text: 'Blog', marks: ['k1'] }]);
  });

  test('a span split by a new mark keeps unique keys', () => {
    n = 0;
    const doc = throughEditor(bodies['seed contact, as stored by jsonb (keys by length)']);
    const firstBlock = mustAt(doc.content, 0);
    const span = mustAt(firstBlock.content, 0);
    firstBlock.content = [
      { ...span, text: 'Write ' },
      { ...span, text: 'to', marks: [...must(span.marks, 'span marks'), { type: 'italic' }] },
      { ...span, text: ' us.' },
    ];
    const children = mustAt(fromEditor(schema.nodeFromJSON(doc).toJSON()), 0).children as { _key: string; marks: string[] }[];
    expect(children.map((c) => c._key)).toEqual(['s1', 'k1', 'k2']);
    expect(children.map((c) => c.marks)).toEqual([[], ['em'], []]);
  });

  test("a list item's kind is an editable attribute that comes back in its place", () => {
    const item = { _type: 'block', _key: 'a', listItem: 'bullet', itemKind: 'check', level: 1, children: [{ _type: 'span', _key: 's', text: 'Fast', marks: [] }] };
    const doc = toEditor([item]);
    expect(doc.content?.[0]?.attrs?.itemKind).toBe('check');
    expect(JSON.stringify(fromEditor(doc))).toBe(JSON.stringify([item]));
  });

  test('changing a block style keeps its key and position', () => {
    const body = bodies['decorators, nested list levels, line breaks and headings'];
    const doc = throughEditor(body);
    const block = mustAt(doc.content, 4);
    block.attrs = { ...block.attrs, style: 'h3' };
    const out = fromEditor(schema.nodeFromJSON(doc).toJSON());
    const originalBlock = mustAt(body, 4);
    if (!hasStringType(originalBlock)) throw new Error('fixture block has no _type');
    expect(mustAt(out, 4)).toEqual({ ...originalBlock, style: 'h3' });
  });
});

// A converted block's children, as objects.
function childrenOf(block: Record<string, unknown>): Record<string, unknown>[] {
  const children = Array.isArray(block.children) ? block.children : [];
  return children.filter((c): c is Record<string, unknown> => typeof c === 'object' && c !== null);
}

describe('global values', () => {
  const withGlobal = [
    {
      _type: 'block',
      _key: 'b1',
      style: 'normal',
      markDefs: [],
      children: [
        { _type: 'span', _key: 's1', text: 'Call ', marks: [] },
        { _type: 'global', _key: 'g1', key: 'phone' },
        { _type: 'span', _key: 's2', text: ' today.', marks: [] },
      ],
    },
  ];

  test('a stored global opens as one atomic node and comes back byte-identical', () => {
    const doc = throughEditor(withGlobal);
    const inserted = mustAt(mustAt(doc.content, 0).content, 1);
    expect(inserted.type).toBe(NODE.global);
    expect(inserted.attrs?.global).toBe('phone');
    expect(schema.nodes[NODE.global]?.isAtom).toBe(true);
    expect(JSON.stringify(fromEditor(doc))).toBe(JSON.stringify(withGlobal));
  });

  test('a global inserted in the editor is stored as its key, never its value', () => {
    n = 0;
    const doc = throughEditor([]);
    doc.content = [
      {
        type: NODE.text,
        content: [
          { type: 'text', text: 'Call ' },
          { type: NODE.global, attrs: { key: null, global: 'phone' } },
        ],
      },
    ];
    const block = mustAt(fromEditor(schema.nodeFromJSON(doc).toJSON()), 0);
    expect(block.children).toEqual([
      { _type: 'span', _key: 'k1', text: 'Call ', marks: [] },
      { _type: 'global', _key: 'k2', key: 'phone' },
    ]);
    expect(block.markDefs).toEqual([]);
  });

  test('bold across a global formats the text around it and leaves the global whole', () => {
    const doc = schema.nodeFromJSON(throughEditor(withGlobal));
    const bold = must(schema.marks.bold, 'bold mark').create();
    const formatted = new Transform(doc).addMark(1, doc.content.size - 1, bold).doc;
    const children = childrenOf(mustAt(fromEditor(formatted.toJSON()), 0));
    expect(children.filter((c) => c._type === 'global')).toEqual([{ _type: 'global', _key: 'g1', key: 'phone' }]);
    expect(children.filter((c) => c._type === 'span').every((c) => Array.isArray(c.marks) && c.marks.includes('strong'))).toBe(true);
  });

  test('two inserts of the same global stay two references, and a copy gets its own key', () => {
    const doc = throughEditor(withGlobal);
    const block = mustAt(doc.content, 0);
    const ref = mustAt(block.content, 1);
    block.content = [ref, ref];
    const children = childrenOf(mustAt(fromEditor(schema.nodeFromJSON(doc).toJSON()), 0));
    expect(children.map((c) => c._type)).toEqual(['global', 'global']);
    expect(new Set(children.map((c) => c._key)).size).toBe(2);
  });

  test('deleting the global removes it from the body', () => {
    const doc = throughEditor(withGlobal);
    const block = mustAt(doc.content, 0);
    block.content = [mustAt(block.content, 0)];
    expect(JSON.stringify(fromEditor(schema.nodeFromJSON(doc).toJSON()))).not.toContain('global');
  });
});

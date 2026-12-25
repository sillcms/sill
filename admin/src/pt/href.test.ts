/// <reference types="bun" />
import { getSchema } from '@tiptap/core';
import { describe, expect, test } from 'bun:test';
import { fromEditor, MARK, type PMNode, setKeySource, toEditor } from './convert';
import { ptExtensions } from './extensions';
import { countUnsafeLinks, safeHref, sectionHref, textHref } from './href';
import { must, mustAt } from '../test-utils';

describe('safeHref', () => {
  for (const ok of [
    '/about/',
    '/de/blog/hallo/?a=1#top',
    'http://example.test/',
    'HTTPS://example.test/?a=1&b=2',
    'mailto:hello@example.test',
    'tel:+491234',
  ])
    test(`keeps ${ok}`, () => expect(safeHref(ok)).toBe(ok));

  test('takes the spaces out of a phone number, which the site refuses', () => expect(safeHref('tel:+1 555 0100')).toBe('tel:+15550100'));
  test('trims surrounding spaces', () => expect(safeHref('  /about/ ')).toBe('/about/'));

  for (const bad of [
    'javascript:alert(1)',
    'JaVaScRiPt:alert(1)',
    ' javascript:alert(1)',
    '\tjavascript:alert(1)',
    '\x01javascript:alert(1)',
    'java\nscript:alert(1)',
    'java\tscript:alert(1)',
    '\x00/about/',
    'data:text/html,<script>alert(1)</script>',
    'vbscript:msgbox(1)',
    '//evil.example/',
    '/\\evil.example/',
    '\\\\evil.example/',
    'about.html',
    '../secret',
    '#top',
    'javascript&#58;alert(1)',
    '&#106;avascript:alert(1)',
    'https:evil.example',
    '',
  ])
    test(`refuses ${JSON.stringify(bad)}`, () => expect(safeHref(bad)).toBeNull());
});

// The API's test reads the same file.
describe('addresses the API takes', async () => {
  const hrefs: { accepted: string[]; refused: string[] } = await Bun.file(
    new URL('../../../api/internal/content/testdata/link-hrefs.json', import.meta.url),
  ).json();

  test('a section keeps what the API accepts, and nothing else', () => {
    expect(hrefs.accepted.filter((href) => sectionHref(href) !== href)).toEqual([]);
    expect(hrefs.refused.filter((href) => sectionHref(href) !== null)).toEqual([]);
  });

  test('a text does too, except that it refuses a backslash', () => {
    expect(hrefs.accepted.filter((href) => textHref(href) !== href)).toEqual(hrefs.accepted.filter((href) => href.includes('\\')));
    expect(hrefs.refused.filter((href) => textHref(href) !== null)).toEqual([]);
  });

  test('a phone number loses its spaces', () => {
    expect(sectionHref('tel:+1 555 0100')).toBe('tel:+15550100');
    expect(textHref(' tel:+1 555 0100 ')).toBe('tel:+15550100');
  });
});

const schema = getSchema(ptExtensions());

function block(href: string) {
  return {
    _type: 'block',
    _key: 'b1',
    style: 'normal',
    markDefs: [{ _type: 'link', _key: 'l1', href }],
    children: [{ _type: 'span', _key: 's1', text: 'click me', marks: ['l1'] }],
  };
}

describe('stored links', () => {
  setKeySource(() => 'k');

  test('an unsafe stored href is dropped and its text kept', () => {
    const doc = schema.nodeFromJSON(toEditor([block('javascript:alert(1)')]));
    expect(doc.textContent).toBe('click me');
    expect(doc.firstChild!.firstChild!.marks.map((m) => m.type.name)).toEqual([MARK.span]);
    const out = fromEditor(doc.toJSON() as PMNode);
    expect(mustAt(out, 0).markDefs).toEqual([]);
    expect(mustAt(out, 0).children).toEqual([{ _type: 'span', _key: 's1', text: 'click me', marks: [] }]);
  });

  test('a safe stored href comes back unchanged', () => {
    const body = [block('/about/')];
    expect(fromEditor(schema.nodeFromJSON(toEditor(body)).toJSON() as PMNode)).toEqual(body);
  });

  test('countUnsafeLinks counts unsafe links some text uses', () => {
    const unused = { ...block('javascript:x'), children: [{ _type: 'span', _key: 's1', text: 'a', marks: [] }] };
    expect(countUnsafeLinks([block('javascript:x'), block(' vbscript:x'), block('/ok/'), unused, { _type: 'image' }])).toBe(2);
  });
});

describe('pasted links', () => {
  test('the link mark refuses an unsafe href when parsing HTML', () => {
    const linkMark = must(schema.marks.ptLink, 'ptLink mark');
    const rule = mustAt(linkMark.spec.parseDOM, 0);
    const getAttrs = must(rule.getAttrs, 'ptLink parseDOM getAttrs');
    const el = (href: string) => ({ getAttribute: (name: string) => (name === 'href' ? href : null) }) as unknown as HTMLElement & string;
    expect(getAttrs(el('JaVaScRiPt:alert(1)'))).toBe(false);
    expect(getAttrs(el('/about/'))).toMatchObject({ href: '/about/' });
  });

  test('rendering never writes an unsafe href', () => {
    const linkMark = must(schema.marks.ptLink, 'ptLink mark');
    const toDOM = must(linkMark.spec.toDOM, 'ptLink toDOM');
    const spec = toDOM(linkMark.create({ href: 'javascript:alert(1)' }), true) as [
      string,
      Record<string, unknown>,
    ];
    expect(spec[1].href).toBeNull();
  });
});

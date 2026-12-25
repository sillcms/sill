import type { Node as ProseMirrorNode } from '@tiptap/pm/model';
import { MARK, NODE, toEditor } from '../pt/convert';
import { linkHref, safeHref } from '../pt/href';
import { oneLine, type SectionTarget } from './headings';
import { isObject, type Json, list, objects, str } from './sections';

// A link in a text that visitors don't get, because the public API leaves out
// its address.
export type RefusedLink = {
  text: string;
  href: string;
  // Where its text is: in the body, or in the text of a section.
  from: number;
  to: number;
  section?: SectionTarget;
  // The editor holds the text without the link, since safeHref refuses the address.
  removed: boolean;
};

export function refusedLinks(doc: ProseMirrorNode): RefusedLink[] {
  const found: RefusedLink[] = [];
  doc.forEach((node, pos) => {
    if (node.type.name === NODE.text) found.push(...textLinks(node, pos + 1));
    if (node.type.name !== NODE.section || !isObject(node.attrs.block)) return;
    const key = str(node.attrs.block._key);
    for (const { field, blocks } of sectionTexts(node.attrs.block)) {
      const text = doc.type.schema.nodeFromJSON(toEditor(blocks));
      text.forEach((block, at) => {
        if (block.type.name === NODE.text) found.push(...textLinks(block, at + 1).map((link) => ({ ...link, section: { key, field } })));
      });
    }
  });
  return found.map((link) => ({ ...link, text: oneLine(link.text) }));
}

// The texts of a section that can hold links, by the field that edits them.
function sectionTexts(section: Json): { field: string; blocks: unknown[] }[] {
  if (section._type === 'sectionColumns') return objects(section.columns).map((column, i) => ({ field: `columns.${i}`, blocks: list(column.blocks) }));
  if (section._type === 'sectionFaq') return objects(section.items).map((item, i) => ({ field: `items.${i}.answer`, blocks: list(item.answer) }));
  return [];
}

// start is the position of block's text.
function textLinks(block: ProseMirrorNode, start: number): RefusedLink[] {
  const found: RefusedLink[] = [];
  let last: { key: unknown; link: RefusedLink } | null = null;
  block.forEach((node, offset) => {
    const refused = refusedAddress(node, objects(block.attrs.markDefs));
    const text = node.text ?? ' ';
    const from = start + offset;
    const to = from + node.nodeSize;
    if (refused === null) last = null;
    // A link that is bold in part, or runs over a line break, is several nodes.
    else if (last && last.key === refused.key && last.link.href === refused.href) {
      last.link.text += text;
      last.link.to = to;
    } else {
      const link = { text, href: refused.href, from, to, removed: refused.removed };
      found.push(link);
      last = { key: refused.key, link };
    }
  });
  return found;
}

function refusedAddress(node: ProseMirrorNode, defs: Json[]): { key: unknown; href: string; removed: boolean } | null {
  const link = node.marks.find((mark) => mark.type.name === MARK.link);
  if (link) {
    const href = str(link.attrs.href);
    return linkHref(href) === href ? null : { key: link.attrs.key, href, removed: false };
  }
  const names = list(node.marks.find((mark) => mark.type.name === MARK.span)?.attrs.marks);
  const def = defs.find((d) => names.includes(d._key) && d._type === 'link' && typeof d.href === 'string' && safeHref(d.href) === null);
  return def ? { key: def._key, href: str(def.href), removed: true } : null;
}

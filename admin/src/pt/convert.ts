// Portable Text (the stored body) to and from the editor's ProseMirror JSON.
// Functions with no editor or DOM, so they run in tests as they run in
// the browser. Each block type has one converter pair; a block no converter
// accepts becomes a raw node that hands back the stored object untouched.
//
// An unchanged body must come back byte-identical: every node remembers the
// key order of its source object and any fields the editor does not edit, and
// the way back writes them in that order.

import { safeHref } from './href';

export type PTObject = { _type: string; [key: string]: unknown };
export type PMMark = { type: string; attrs?: Record<string, unknown> };
export type PMNode = {
  type: string;
  attrs?: Record<string, unknown>;
  content?: PMNode[];
  marks?: PMMark[];
  text?: string;
};

type Json = Record<string, unknown>;

export const NODE = { text: 'ptText', image: 'ptImage', raw: 'ptRaw', section: 'ptSection', global: 'ptGlobal' } as const;

// The page section types the editor edits (admin/src/editor/sections.ts); a
// section of another type stays a raw block.
export const SECTION_TYPES = new Set(['sectionHero', 'sectionColumns', 'sectionCards', 'sectionCta', 'sectionFaq', 'sectionQuote', 'sectionLogos', 'sectionInstall', 'sectionComparison']);
export const MARK = { span: 'ptSpan', link: 'ptLink', removedLink: 'ptRemovedLink', annotation: 'ptAnnotation', decorator: 'ptDecorator' } as const;

// Portable Text decorator name to the editor mark that shows it.
const DECORATORS = new Map([['strong', 'bold'], ['em', 'italic'], ['code', 'code'], ['underline', 'underline']]);
const DECORATOR_OF = new Map([...DECORATORS].map(([k, v]) => [v, k]));

let keySource = () => Math.random().toString(36).slice(2, 10);
// Tests pin generated keys.
export function setKeySource(next: () => string) {
  keySource = next;
}

const isObject = (v: unknown): v is Json => typeof v === 'object' && v !== null && !Array.isArray(v);
const isStringArray = (v: unknown): v is string[] => Array.isArray(v) && v.every((x) => typeof x === 'string');

function split(source: Json, managed: readonly string[]) {
  const rest: Json = {};
  for (const [k, v] of Object.entries(source)) if (!managed.includes(k)) rest[k] = v;
  return { rest, order: Object.keys(source) };
}

// Writes fields in the source's key order, then any new ones in the order
// given. Undefined fields are left out.
function assemble(order: unknown, fields: Json): Json {
  const out: Json = {};
  for (const k of Array.isArray(order) ? (order as string[]) : []) {
    if (fields[k] !== undefined) out[k] = fields[k];
  }
  for (const [k, v] of Object.entries(fields)) if (!(k in out) && v !== undefined) out[k] = v;
  return out;
}

type Converter = {
  toEditor(block: PTObject): PMNode | null;
  fromEditor(node: PMNode): PTObject;
};

// ---- text blocks: paragraphs, headings, quotes and list items --------------

const TEXT_MANAGED = ['_type', '_key', 'style', 'listItem', 'itemKind', 'level', 'markDefs', 'children'] as const;
const SPAN_MANAGED = ['_type', '_key', 'text', 'marks'] as const;
const GLOBAL_MANAGED = ['_type', '_key', 'key'] as const;

// An inserted global is an inline object that names the global by key and
// stores no value, so a hidden or later changed value never lands in the body.
// The site resolves the key when it renders the page (web/src/lib/globals.ts).
const isGlobalRef = (c: Json) => c._type === 'global' && typeof c.key === 'string' && (c._key === undefined || typeof c._key === 'string');

function textBlockUsable(b: PTObject): boolean {
  if (b.style !== undefined && typeof b.style !== 'string') return false;
  if (b.listItem !== undefined && typeof b.listItem !== 'string') return false;
  if (b.itemKind !== undefined && typeof b.itemKind !== 'string') return false;
  if (b.level !== undefined && !Number.isInteger(b.level)) return false;
  if (b._key !== undefined && typeof b._key !== 'string') return false;
  if (b.markDefs !== undefined) {
    if (!Array.isArray(b.markDefs)) return false;
    if (!b.markDefs.every((d) => isObject(d) && typeof d._key === 'string' && typeof d._type === 'string')) return false;
  }
  if (b.children !== undefined) {
    if (!Array.isArray(b.children)) return false;
    for (const c of b.children) {
      if (isObject(c) && isGlobalRef(c)) continue;
      if (!isObject(c) || c._type !== 'span' || typeof c.text !== 'string') return false;
      if (c.marks !== undefined && !isStringArray(c.marks)) return false;
      if (c._key !== undefined && typeof c._key !== 'string') return false;
    }
    // ProseMirror has no empty text nodes, so an empty span survives only as
    // the single child of an empty block.
    if (b.children.length > 1 && b.children.some((c) => (c as Json).text === '')) return false;
  }
  return true;
}

// The editor's node of each text block that has removed links. The block no
// longer names them, and a section's texts open again from their blocks.
const withRemovedLinks = new WeakMap<object, PMNode>();

const textBlock: Converter = {
  toEditor(b) {
    if (!textBlockUsable(b)) return null;
    const { rest, order } = split(b, TEXT_MANAGED);
    const defs = (b.markDefs as Json[] | undefined) ?? [];
    const children = (b.children as Json[] | undefined) ?? [];
    const content: PMNode[] = [];
    for (const span of children) {
      if (span._type === 'global') {
        const { rest: globalRest, order: globalOrder } = split(span, GLOBAL_MANAGED);
        content.push({ type: NODE.global, attrs: { key: span._key ?? null, global: span.key, rest: globalRest, order: globalOrder } });
        continue;
      }
      const text = span.text as string;
      if (text === '') continue;
      const spanRest = split(span, SPAN_MANAGED);
      const marks: PMMark[] = [
        {
          type: MARK.span,
          attrs: { key: span._key ?? null, marks: span.marks ?? null, rest: spanRest.rest, order: spanRest.order },
        },
      ];
      for (const name of (span.marks as string[] | undefined) ?? []) {
        const def = defs.find((d) => d._key === name);
        const decorator = DECORATORS.get(name);
        if (decorator && !def) marks.push({ type: decorator });
        else if (def?._type === 'link' && typeof def.href === 'string' && safeHref(def.href) === null) {
          // The way back ignores this mark, so the next save drops the
          // unsafe address with its definition and keeps the text.
          marks.push({ type: MARK.removedLink, attrs: { key: name, href: def.href } });
        } else if (def?._type === 'link' && (def.href === undefined || typeof def.href === 'string'))
          marks.push({ type: MARK.link, attrs: { key: name, href: def.href ?? null } });
        else if (def) marks.push({ type: MARK.annotation, attrs: { key: name, type: def._type } });
        else marks.push({ type: MARK.decorator, attrs: { name } });
      }
      text.split('\n').forEach((part, i) => {
        if (i > 0) content.push({ type: 'hardBreak', marks });
        if (part !== '') content.push({ type: 'text', text: part, marks });
      });
    }
    const firstChild = children.length === 1 ? children[0] : undefined;
    const emptySpan = firstChild?.text === '' ? firstChild : null;
    return {
      type: NODE.text,
      attrs: {
        key: b._key ?? null,
        style: b.style ?? null,
        listItem: b.listItem ?? null,
        itemKind: b.itemKind ?? null,
        level: b.level ?? null,
        markDefs: b.markDefs ?? null,
        referenced: [...new Set(children.flatMap((c) => (c.marks as string[] | undefined) ?? []))],
        hasChildren: b.children !== undefined,
        emptySpan,
        rest,
        order,
      },
      ...(content.length ? { content } : {}),
    };
  },

  fromEditor(node) {
    const a = node.attrs ?? {};
    const created = !Array.isArray(a.order);
    const origDefs = (a.markDefs as Json[] | null) ?? null;
    const links = new Map<string, string | null>();
    const newDefs: Json[] = [];

    type Group = { id: string; span: PMMark | undefined; names: string[]; text: string; global?: Json };
    const groups: Group[] = [];
    for (const child of node.content ?? []) {
      if (child.type === NODE.global) {
        // Never joins a neighbour: an empty id matches no other group.
        groups.push({ id: '', span: undefined, names: [], text: '', global: child.attrs ?? {} });
        continue;
      }
      const marks = child.marks ?? [];
      const span = marks.find((m) => m.type === MARK.span);
      const names: string[] = [];
      for (const m of marks) {
        if (m.type === MARK.span) continue;
        const decorator = DECORATOR_OF.get(m.type);
        if (decorator) names.push(decorator);
        else if (m.type === MARK.link) {
          let key = (m.attrs?.key as string | null) ?? null;
          const href = (m.attrs?.href as string | null) ?? null;
          if (!key) {
            // A link added in the editor: one definition per distinct href.
            const existing = newDefs.find((d) => d.href === (href ?? undefined));
            key = existing ? (existing._key as string) : keySource();
            if (!existing) newDefs.push({ _type: 'link', _key: key, href: href ?? undefined });
          }
          links.set(key, href);
          names.push(key);
        } else if (m.type === MARK.annotation) names.push(m.attrs?.key as string);
        else if (m.type === MARK.decorator) names.push(m.attrs?.name as string);
      }
      // ProseMirror splits one span into several nodes (around a hard break,
      // or by mark order); nodes with the same span and marks join again.
      const id = JSON.stringify([span?.attrs ?? null, [...names].sort()]);
      const text = child.type === 'hardBreak' ? '\n' : (child.text ?? '');
      const last = groups[groups.length - 1];
      if (last && !last.global && last.id === id) last.text += text;
      else groups.push({ id, span, names, text });
    }

    const seenKeys = new Set<string>();
    const children: Json[] = groups.map((g) => {
      if (g.global) {
        const stored = g.global.key;
        let key = typeof stored === 'string' ? stored : keySource();
        // A copied global keeps its key; the copy gets a new one.
        if (seenKeys.has(key)) key = keySource();
        seenKeys.add(key);
        const rest = isObject(g.global.rest) ? g.global.rest : {};
        return assemble(g.global.order, { _type: 'global', _key: key, key: g.global.global, ...rest });
      }
      const sa = g.span?.attrs;
      const origMarks = (sa?.marks as string[] | null | undefined) ?? null;
      let marks: string[] | undefined;
      if (g.span && origMarks === null && g.names.length === 0) marks = undefined;
      else {
        const kept = (origMarks ?? []).filter((m) => g.names.includes(m));
        marks = [...kept, ...g.names.filter((m) => !kept.includes(m))];
      }
      let key = g.span ? ((sa?.key as string | null) ?? undefined) : keySource();
      // Splitting a span in the editor copies its key to both halves.
      if (key !== undefined) {
        if (seenKeys.has(key)) key = keySource();
        seenKeys.add(key);
      }
      return assemble(sa?.order, { _type: 'span', _key: key, text: g.text, marks, ...((sa?.rest as Json) ?? {}) });
    });
    if (children.length === 0) {
      if (a.emptySpan) children.push(a.emptySpan as Json);
      else if (created) children.push({ _type: 'span', _key: keySource(), text: '', marks: [] });
    }

    const used = new Set(children.flatMap((c) => (c.marks as string[] | undefined) ?? []));
    let markDefs: Json[] | undefined;
    if (origDefs !== null || newDefs.length > 0 || created) {
      markDefs = [];
      for (const def of origDefs ?? []) {
        const key = def._key as string;
        // A link the editor removed goes; a definition nothing used stays.
        if (def._type !== 'link' || !(a.referenced as string[] | undefined)?.includes(key)) markDefs.push(def);
        else if (used.has(key)) {
          const href = links.get(key) ?? undefined;
          markDefs.push(href === undefined || href === def.href ? def : assemble(Object.keys(def), { ...def, href }));
        }
      }
      for (const def of newDefs) if (used.has(def._key as string)) markDefs.push(assemble(null, def));
    }

    const block = assemble(a.order, {
      _type: 'block',
      _key: created ? ((a.key as string | null) ?? keySource()) : ((a.key as string | null) ?? undefined),
      style: (a.style as string | null) ?? (created ? 'normal' : undefined),
      listItem: (a.listItem as string | null) ?? undefined,
      itemKind: typeof a.itemKind === 'string' ? a.itemKind : undefined,
      level: (a.level as number | null) ?? undefined,
      markDefs,
      children: a.hasChildren === false && children.length === 0 ? undefined : children,
      ...((a.rest as Json) ?? {}),
    });
    // Spread so _type keeps its stored place.
    const out: PTObject = { ...block, _type: 'block' };
    if (node.content?.some((child) => child.marks?.some((m) => m.type === MARK.removedLink))) withRemovedLinks.set(out, node);
    return out;
  },
};

// ---- images -----------------------------------------------------------------

const IMAGE_MANAGED = ['_type', '_key', 'src', 'alt', 'decorative', 'width', 'height'] as const;

const image: Converter = {
  toEditor(b) {
    const ok =
      typeof b.src === 'string' &&
      (b.alt === undefined || typeof b.alt === 'string') &&
      (b.decorative === undefined || typeof b.decorative === 'boolean') &&
      Number.isInteger(b.width) &&
      Number.isInteger(b.height) &&
      (b._key === undefined || typeof b._key === 'string');
    if (!ok) return null;
    const { rest, order } = split(b, IMAGE_MANAGED);
    return {
      type: NODE.image,
      attrs: { key: b._key ?? null, src: b.src, alt: b.alt ?? null, decorative: b.decorative ?? null, width: b.width, height: b.height, rest, order },
    };
  },
  fromEditor(node) {
    const a = node.attrs ?? {};
    const created = !Array.isArray(a.order);
    return assemble(a.order, {
      _type: 'image',
      _key: (a.key as string | null) ?? (created ? keySource() : undefined),
      src: a.src,
      alt: (a.alt as string | null) ?? (created ? '' : undefined),
      decorative: (a.decorative as boolean | null) ?? undefined,
      width: a.width,
      height: a.height,
      ...((a.rest as Json) ?? {}),
    }) as PTObject;
  },
};

// ---- the registry of converters ------------------------------------------------

export const converters = new Map<string, Converter>([['block', textBlock], ['image', image]]);
const byNode: Record<string, Converter> = { [NODE.text]: textBlock, [NODE.image]: image };

export function blockToEditor(block: unknown): PMNode {
  if (isObject(block) && typeof block._type === 'string') {
    // A section's _key is its identity in the editor, so one loaded without a
    // key gets one now. Nothing is saved until the next real edit.
    if (SECTION_TYPES.has(block._type)) return { type: NODE.section, attrs: { block: typeof block._key === 'string' ? block : { ...block, _key: keySource() } } };
    const node = withRemovedLinks.get(block) ?? converters.get(block._type)?.toEditor(block as PTObject);
    if (node) return node;
  }
  return { type: NODE.raw, attrs: { block } };
}

export function blockFromEditor(node: PMNode): PTObject {
  if (node.type === NODE.raw) return node.attrs?.block as PTObject;
  const section = node.attrs?.block;
  if (node.type === NODE.section && isObject(section) && typeof section._type === 'string') return { ...section, _type: section._type };
  const converter = byNode[node.type];
  if (!converter) throw new Error(`no converter for editor node ${node.type}`);
  return converter.fromEditor(node);
}

// The editor needs at least one block, so an empty body opens as one new empty
// paragraph and saves back as an empty body while nothing was typed in it.
export function toEditor(body: readonly unknown[]): PMNode {
  const content = body.length ? body.map(blockToEditor) : [{ type: NODE.text, attrs: {} }];
  return { type: 'doc', content };
}

export function fromEditor(doc: PMNode): PTObject[] {
  const nodes = doc.content ?? [];
  const only = nodes.length === 1 ? nodes[0] : undefined;
  if (only?.type === NODE.text && !Array.isArray(only.attrs?.order) && !only.content?.length) {
    return [];
  }
  return nodes.map(blockFromEditor);
}

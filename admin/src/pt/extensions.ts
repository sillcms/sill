import { type Extensions, Mark, mergeAttributes, Node, type NodeViewRenderer } from '@tiptap/core';
import StarterKit from '@tiptap/starter-kit';
import { MARK, NODE } from './convert';
import { safeHref } from './href';
import { PtListNumbers } from './list-numbers';

// Attributes that only carry stored data for the converter: never rendered as
// HTML attributes, and not copied to the new block when Enter splits one.
const stored = (defaultValue: unknown = null) => ({ default: defaultValue, rendered: false, keepOnSplit: false });

const TAGS: Record<string, string> = { h2: 'h2', h3: 'h3', h4: 'h4', blockquote: 'blockquote' };

// Paragraphs, headings, quotes and list items are one node type, as they are
// one block type in Portable Text: list items stay flat with a level, so the
// stored order and nesting come back exactly as they were.
const PtText = Node.create({
  name: NODE.text,
  group: 'block',
  content: 'inline*',
  priority: 1000,
  addAttributes() {
    return {
      key: stored(),
      style: { default: null, rendered: false, keepOnSplit: false },
      listItem: { default: null, rendered: false },
      itemKind: { default: null, rendered: false },
      level: { default: null, rendered: false },
      markDefs: stored(),
      referenced: stored([]),
      hasChildren: stored(true),
      emptySpan: stored(),
      rest: stored({}),
      order: stored(),
    };
  },
  parseHTML() {
    return [
      { tag: 'p' },
      ...['h2', 'h3', 'h4'].map((tag) => ({ tag, attrs: { style: tag } })),
      { tag: 'h1', attrs: { style: 'h2' } },
      { tag: 'blockquote', attrs: { style: 'blockquote' } },
      { tag: 'ul > li', attrs: { listItem: 'bullet', level: 1 } },
      { tag: 'ol > li', attrs: { listItem: 'number', level: 1 } },
    ];
  },
  renderHTML({ node, HTMLAttributes }) {
    const { style, listItem, level } = node.attrs as { style: string | null; listItem: string | null; level: number | null };
    const itemKind: unknown = node.attrs.itemKind;
    if (listItem) {
      return [
        'div',
        mergeAttributes(HTMLAttributes, {
          class: `pt-li pt-li-${listItem === 'number' ? 'number' : 'bullet'}${itemKind === 'check' || itemKind === 'caveat' ? ` pt-li-${itemKind}` : ''}`,
          style: `--pt-level: ${level ?? 1}`,
        }),
        0,
      ];
    }
    return [TAGS[style ?? ''] ?? 'p', HTMLAttributes, 0];
  },
});

const PtImage = Node.create({
  name: NODE.image,
  group: 'block',
  atom: true,
  draggable: true,
  addAttributes() {
    return {
      key: stored(),
      src: { default: '', rendered: false },
      alt: { default: null, rendered: false },
      decorative: stored(),
      width: { default: 0, rendered: false },
      height: { default: 0, rendered: false },
      rest: stored({}),
      order: stored(),
    };
  },
  renderHTML({ node }) {
    const { src, alt, width, height } = node.attrs;
    return ['figure', { class: 'pt-image' }, ['img', { src, alt: alt ?? '', width, height }]];
  },
});

// A block the editor cannot edit: shown as a box and saved back unchanged.
const PtRaw = Node.create({
  name: NODE.raw,
  group: 'block',
  atom: true,
  selectable: true,
  draggable: true,
  addAttributes() {
    return { block: { default: null, rendered: false } };
  },
  renderHTML({ node }) {
    const type = (node.attrs.block as { _type?: unknown } | null)?._type;
    return ['div', { class: 'pt-raw', contenteditable: 'false' }, `Block the editor cannot show: ${String(type ?? 'unknown')}`];
  },
});

// A page section: an atom holding its stored object. The body editor draws
// it through `view`; without one (tests, read-only copies) it is an empty box.
const PtSection = Node.create<{ view: NodeViewRenderer | null }>({
  name: NODE.section,
  group: 'block',
  atom: true,
  selectable: true,
  draggable: false,
  addOptions() {
    return { view: null };
  },
  addAttributes() {
    return { block: { default: null, rendered: false } };
  },
  renderHTML() {
    return ['div', { class: 'pt-section', contenteditable: 'false' }];
  },
  addNodeView() {
    return this.options.view;
  },
});

// The stored span a piece of text came from. Text typed next to it joins it.
const PtSpan = Mark.create({
  name: MARK.span,
  excludes: '',
  addAttributes() {
    return { key: stored(), marks: stored(), rest: stored({}), order: stored() };
  },
  renderHTML() {
    return ['span', 0];
  },
});

const PtLink = Mark.create({
  name: MARK.link,
  inclusive: false,
  // A new link takes the place of a removed one.
  excludes: `${MARK.link} ${MARK.removedLink}`,
  addAttributes() {
    return { key: stored(), href: { default: null, rendered: false } };
  },
  parseHTML() {
    // A pasted link with an unsafe address keeps its text and loses the link.
    return [
      {
        tag: 'a[href]',
        getAttrs: (el) => {
          const href = safeHref((el as HTMLElement).getAttribute('href') ?? '');
          return href === null ? false : { href };
        },
      },
    ];
  },
  renderHTML({ mark }) {
    const href = typeof mark.attrs.href === 'string' ? safeHref(mark.attrs.href) : null;
    return ['a', { href, rel: 'noopener noreferrer', target: '_blank' }, 0];
  },
});

// Where a stored link was whose address safeHref refuses. It looks like the
// text around it, is listed above the body, and is never saved.
const PtRemovedLink = Mark.create({
  name: MARK.removedLink,
  inclusive: false,
  addAttributes() {
    return { key: stored(), href: stored() };
  },
  renderHTML() {
    return ['span', 0];
  },
});

// A global value inserted in text: one atomic piece that names the global, so
// typing or formatting cannot split it or change its text. The editor shows
// the key; the site shows the current value.
const PtGlobal = Node.create({
  name: NODE.global,
  group: 'inline',
  inline: true,
  atom: true,
  selectable: true,
  marks: '',
  addAttributes() {
    return { key: stored(), global: { default: null, rendered: false }, rest: stored({}), order: stored() };
  },
  parseHTML() {
    return [{ tag: 'span[data-global]', getAttrs: (el) => ({ global: el.getAttribute('data-global') }) }];
  },
  renderHTML({ node }) {
    const key = String(node.attrs.global);
    return ['span', { class: 'pt-global', 'data-global': key, title: `Global value: ${key}` }, key];
  },
  renderText({ node }) {
    return `{${String(node.attrs.global)}}`;
  },
});

const PtAnnotation = Mark.create({
  name: MARK.annotation,
  excludes: '',
  addAttributes() {
    return { key: stored(), type: { default: null, rendered: false } };
  },
  renderHTML({ mark }) {
    return ['span', { class: 'pt-annotation', title: String(mark.attrs.type) }, 0];
  },
});

const PtDecorator = Mark.create({
  name: MARK.decorator,
  excludes: '',
  addAttributes() {
    return { name: { default: null, rendered: false } };
  },
  renderHTML({ mark }) {
    return ['span', { class: 'pt-decorator', title: String(mark.attrs.name) }, 0];
  },
});

// StarterKit's inline code mark excludes every other mark, which would drop
// the span and its link when code is applied.
const PtCode = Mark.create({
  name: 'code',
  excludes: '',
  code: true,
  parseHTML() {
    return [{ tag: 'code' }];
  },
  renderHTML({ HTMLAttributes }) {
    return ['code', HTMLAttributes, 0];
  },
  addKeyboardShortcuts() {
    return { 'Mod-e': () => this.editor.commands.toggleMark(this.name) };
  },
});

export function ptExtensions(sectionView: NodeViewRenderer | null = null): Extensions {
  return [
    PtText,
    PtListNumbers,
    PtImage,
    PtRaw,
    PtSection.configure({ view: sectionView }),
    StarterKit.configure({
      paragraph: false,
      heading: false,
      blockquote: false,
      bulletList: false,
      orderedList: false,
      listItem: false,
      listKeymap: false,
      codeBlock: false,
      code: false,
      horizontalRule: false,
      strike: false,
      link: false,
      trailingNode: false,
    }),
    PtCode,
    PtSpan,
    PtLink,
    PtRemovedLink,
    PtGlobal,
    PtAnnotation,
    PtDecorator,
  ];
}

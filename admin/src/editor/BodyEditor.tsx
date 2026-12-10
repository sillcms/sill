import type { Editor } from '@tiptap/core';
import { EditorContent, useEditor, useEditorState } from '@tiptap/react';
import {
  type KeyboardEvent as ReactKeyboardEvent,
  type Ref,
  useEffect,
  useId,
  useImperativeHandle,
  useRef,
  useState,
} from 'react';
import {
  activeBlockType,
  applyTextType,
  BLOCK_TYPES,
  type BlockType,
  type ImageAttrs,
  insertImage,
  matchBlockTypes,
} from '../pt/blocks';
import { fromEditor, MARK, NODE, type PMNode, type PTObject, toEditor } from '../pt/convert';
import { ptExtensions } from '../pt/extensions';
import { countUnsafeLinks, safeHref } from '../pt/href';
import { Dialog } from './Dialog';
import { buildOutline, type OutlineHeading, resolveOutlineSelection } from './outline';

export type BodyEditorHandle = {
  focusAt: (pos: number) => void;
};

type Slash = { query: string; from: number; to: number; index: number; top: number; left: number };

const MARK_BUTTONS = [
  { mark: 'bold', label: 'Bold', shortcut: 'Mod+B' },
  { mark: 'italic', label: 'Italic', shortcut: 'Mod+I' },
  { mark: 'underline', label: 'Underline', shortcut: 'Mod+U' },
  { mark: 'code', label: 'Code', shortcut: 'Mod+E' },
] as const;

export function BodyEditor({
  initial,
  onChange,
  onOutlineChange,
  labelledBy,
  ref,
}: {
  initial: readonly PTObject[];
  onChange: (body: PTObject[]) => void;
  onOutlineChange?: (headings: OutlineHeading[]) => void;
  labelledBy: string;
  ref?: Ref<BodyEditorHandle>;
}) {
  const [slash, setSlash] = useState<Slash | null>(null);
  const slashRef = useRef<Slash | null>(null);
  slashRef.current = slash;
  const dismissedAt = useRef<string | null>(null);
  const [linkOpen, setLinkOpen] = useState(false);
  const [imageDialog, setImageDialog] = useState<{ mode: 'insert' | 'edit'; attrs: ImageAttrs } | null>(null);
  const wrapRef = useRef<HTMLDivElement>(null);
  const menuId = useId();
  // The editor keeps the callbacks it was created with; these refs let them
  // reach the latest props.
  const onChangeRef = useRef(onChange);
  onChangeRef.current = onChange;
  const onOutlineChangeRef = useRef(onOutlineChange);
  onOutlineChangeRef.current = onOutlineChange;
  const editorRef = useRef<Editor | null>(null);
  const [unsafeLinks] = useState(() => countUnsafeLinks(initial));

  const editor = useEditor({
    extensions: ptExtensions(),
    content: toEditor(initial),
    editorProps: {
      attributes: { 'aria-labelledby': labelledBy, 'aria-multiline': 'true', role: 'textbox', class: 'pt-editor' },
      handleKeyDown: (_view, event) => handleSlashKey(event),
    },
    onUpdate: ({ editor }) => {
      onChangeRef.current(fromEditor(editor.getJSON() as PMNode));
      onOutlineChangeRef.current?.(buildOutline(editor.state.doc));
      updateSlash(editor);
    },
    onSelectionUpdate: ({ editor }) => updateSlash(editor),
  });

  editorRef.current = editor;

  const state = useEditorState({
    editor,
    selector: ({ editor }) =>
      editor
        ? {
            block: activeBlockType(editor),
            marks: Object.fromEntries(MARK_BUTTONS.map((b) => [b.mark, editor.isActive(b.mark)])),
            link: editor.isActive(MARK.link),
            image: editor.isActive(NODE.image),
            listItem: editor.state.selection.$from.parent.attrs.listItem as string | null,
          }
        : null,
  });

  function updateSlash(ed: Editor) {
    const { selection } = ed.state;
    const { $from } = selection;
    const parent = $from.parent;
    const text = parent.textContent;
    const match = /^\/([a-z0-9 ]{0,20})$/i.exec(text);
    if (!selection.empty || parent.type.name !== NODE.text || !match || $from.parentOffset !== text.length) {
      dismissedAt.current = null;
      setSlash(null);
      return;
    }
    if (dismissedAt.current === text) return;
    const from = $from.start();
    const coords = ed.view.coordsAtPos(from);
    const box = wrapRef.current?.getBoundingClientRect();
    const query = match[1] ?? '';
    setSlash((prev) => ({
      query,
      from,
      to: $from.pos,
      index: prev && prev.query === query ? prev.index : 0,
      top: coords.bottom - (box?.top ?? 0) + 4,
      left: coords.left - (box?.left ?? 0),
    }));
  }

  function chooseSlash(type: BlockType) {
    const current = slashRef.current;
    const editor = editorRef.current;
    if (!editor || !current) return;
    editor.chain().focus().deleteRange({ from: current.from, to: current.to }).run();
    setSlash(null);
    if (type.kind === 'image') setImageDialog({ mode: 'insert', attrs: { src: '/media/', alt: '', decorative: null, width: 0, height: 0 } });
    else applyTextType(editor, type);
  }

  function handleSlashKey(event: KeyboardEvent): boolean {
    const current = slashRef.current;
    if (!current) return false;
    const options = matchBlockTypes(current.query);
    if (event.key === 'Escape') {
      dismissedAt.current = `/${current.query}`;
      setSlash(null);
      return true;
    }
    if (options.length === 0) return false;
    if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
      const step = event.key === 'ArrowDown' ? 1 : -1;
      setSlash({ ...current, index: (current.index + step + options.length) % options.length });
      return true;
    }
    if (event.key === 'Enter' || event.key === 'Tab') {
      const choice = options[Math.min(current.index, options.length - 1)];
      if (choice) chooseSlash(choice);
      return true;
    }
    return false;
  }

  // A toolbar is one tab stop; arrow keys move between its controls.
  function toolbarKeys(e: ReactKeyboardEvent<HTMLDivElement>) {
    if (e.key !== 'ArrowRight' && e.key !== 'ArrowLeft' && e.key !== 'Home' && e.key !== 'End') return;
    if ((e.target as HTMLElement).tagName === 'SELECT' && (e.key === 'Home' || e.key === 'End')) return;
    const items = [...e.currentTarget.querySelectorAll<HTMLElement>('button:not(:disabled), select')];
    const at = items.indexOf(e.target as HTMLElement);
    if (at < 0) return;
    e.preventDefault();
    const next =
      e.key === 'Home' ? 0 : e.key === 'End' ? items.length - 1 : (at + (e.key === 'ArrowRight' ? 1 : -1) + items.length) % items.length;
    for (const item of items) item.tabIndex = -1;
    const item = items[next];
    if (!item) return;
    item.tabIndex = 0;
    item.focus();
  }

  useEffect(() => {
    const first = wrapRef.current?.querySelector<HTMLElement>('[role="toolbar"] select');
    if (first) first.tabIndex = 0;
  }, []);

  useEffect(() => {
    if (editor) onOutlineChangeRef.current?.(buildOutline(editor.state.doc));
  }, [editor]);

  useImperativeHandle(
    ref,
    () => ({
      focusAt(pos: number) {
        const current = editorRef.current;
        if (!current || current.isDestroyed) return;
        const selection = resolveOutlineSelection(current.state.doc, pos);
        if (current.view.dom instanceof HTMLElement) current.view.dom.focus({ preventScroll: true });
        current.view.dispatch(current.state.tr.setSelection(selection).scrollIntoView());
      },
    }),
    [],
  );

  if (!editor || !state) return null;
  const options = slash ? matchBlockTypes(slash.query) : [];
  const slashIndex = slash ? Math.min(slash.index, options.length - 1) : 0;
  const slashChoice = slash && options.length > 0 ? options[slashIndex] : undefined;
  const indentable = state.listItem !== null;

  return (
    <div className="body-editor" ref={wrapRef}>
      <div role="toolbar" aria-label="Formatting" className="toolbar" onKeyDown={toolbarKeys}>
        <select
          aria-label="Block type"
          tabIndex={0}
          value={state.block?.id ?? ''}
          onChange={(e) => {
            const type = BLOCK_TYPES.find((t) => t.id === e.target.value);
            if (!type) return;
            if (type.kind === 'image') setImageDialog({ mode: 'insert', attrs: { src: '/media/', alt: '', decorative: null, width: 0, height: 0 } });
            else applyTextType(editor, type);
          }}
        >
          {!state.block && <option value="">—</option>}
          {BLOCK_TYPES.map((t) => (
            <option key={t.id} value={t.id}>
              {t.kind === 'image' ? `Insert ${t.label.toLowerCase()}…` : t.label}
            </option>
          ))}
        </select>
        {MARK_BUTTONS.map((b) => (
          <button
            key={b.mark}
            type="button"
            tabIndex={-1}
            aria-pressed={state.marks[b.mark]}
            aria-keyshortcuts={b.shortcut.replace('Mod', 'Control')}
            onClick={() => editor.chain().focus().toggleMark(b.mark).run()}
          >
            {b.label}
          </button>
        ))}
        <button type="button" tabIndex={-1} aria-pressed={state.link} onClick={() => setLinkOpen(true)}>
          Link
        </button>
        <button
          type="button"
          tabIndex={-1}
          disabled={!indentable}
          onClick={() => {
            const level = (editor.getAttributes(NODE.text).level as number | null) ?? 1;
            editor.chain().focus().updateAttributes(NODE.text, { level: Math.max(1, level - 1) }).run();
          }}
        >
          Outdent
        </button>
        <button
          type="button"
          tabIndex={-1}
          disabled={!indentable}
          onClick={() => {
            const level = (editor.getAttributes(NODE.text).level as number | null) ?? 1;
            editor.chain().focus().updateAttributes(NODE.text, { level: Math.min(6, level + 1) }).run();
          }}
        >
          Indent
        </button>
        <button
          type="button"
          tabIndex={-1}
          disabled={!state.image}
          onClick={() => {
            const a = editor.getAttributes(NODE.image);
            setImageDialog({ mode: 'edit', attrs: { src: a.src, alt: a.alt ?? '', decorative: a.decorative ?? null, width: a.width, height: a.height } });
          }}
        >
          Edit image
        </button>
      </div>
      {unsafeLinks > 0 && (
        <p role="status" className="form-error">
          {unsafeLinks === 1 ? 'A link was' : `${unsafeLinks} links were`} removed because the address was not a site path,
          http(s), mailto: or tel:. The linked text is kept. Saving stores the body without {unsafeLinks === 1 ? 'it' : 'them'}.
        </p>
      )}
      <p className="hint" id={`${menuId}-hint`}>
        Type / at the start of an empty block for block types.
      </p>

      <EditorContent editor={editor} aria-describedby={`${menuId}-hint`} />

      {slash && options.length > 0 && (
        <ul id={menuId} role="listbox" aria-label="Block types" className="slash-menu" style={{ top: slash.top, left: slash.left }}>
          {options.map((t, i) => (
            <li
              key={t.id}
              role="option"
              aria-selected={i === slash.index}
              onMouseDown={(e) => {
                e.preventDefault();
                chooseSlash(t);
              }}
            >
              {t.label}
            </li>
          ))}
        </ul>
      )}
      <div className="visually-hidden" aria-live="polite">
        {slashChoice ? `${slashChoice.label}, ${slashIndex + 1} of ${options.length}. Enter to choose, Escape to close.` : ''}
      </div>

      <LinkDialog
        open={linkOpen}
        initial={(editor.getAttributes(MARK.link).href as string | undefined) ?? ''}
        onClose={() => {
          setLinkOpen(false);
          editor.commands.focus();
        }}
        onApply={(href) => {
          setLinkOpen(false);
          const chain = editor.chain().focus().extendMarkRange(MARK.link);
          if (!href) chain.unsetMark(MARK.link).run();
          else chain.setMark(MARK.link, { key: editor.getAttributes(MARK.link).key ?? null, href }).run();
        }}
      />
      <ImageDialog
        state={imageDialog}
        onClose={() => {
          setImageDialog(null);
          editor.commands.focus();
        }}
        onApply={(attrs) => {
          const mode = imageDialog?.mode;
          setImageDialog(null);
          if (mode === 'edit') editor.chain().focus().updateAttributes(NODE.image, attrs).run();
          else insertImage(editor, attrs);
        }}
      />
    </div>
  );
}

function LinkDialog({
  open,
  initial,
  onClose,
  onApply,
}: {
  open: boolean;
  initial: string;
  onClose: () => void;
  onApply: (href: string) => void;
}) {
  const [href, setHref] = useState(initial);
  const [error, setError] = useState('');
  useEffect(() => {
    if (open) {
      setHref(initial);
      setError('');
    }
  }, [open, initial]);
  return (
    <Dialog open={open} title="Link" onClose={onClose}>
      <form
        onSubmit={(e) => {
          e.preventDefault();
          const value = href.trim();
          const safe = value ? safeHref(value) : '';
          if (safe === null) {
            setError('Use a site path like /about/, an http(s) address, mailto: or tel:.');
            return;
          }
          onApply(safe);
        }}
        noValidate
      >
        <label htmlFor="link-href">Address</label>
        <input
          id="link-href"
          value={href}
          onChange={(e) => setHref(e.target.value)}
          aria-invalid={error ? true : undefined}
          aria-describedby="link-help link-error"
          autoFocus
        />
        <p id="link-help" className="hint">
          Leave empty to remove the link.
        </p>
        <p id="link-error" role="alert" className="form-error">
          {error}
        </p>
        <div className="dialog-actions">
          <button type="submit">Apply</button>
          <button type="button" className="secondary" onClick={onClose}>
            Cancel
          </button>
        </div>
      </form>
    </Dialog>
  );
}

function ImageDialog({
  state,
  onClose,
  onApply,
}: {
  state: { mode: 'insert' | 'edit'; attrs: ImageAttrs } | null;
  onClose: () => void;
  onApply: (attrs: ImageAttrs) => void;
}) {
  const [values, setValues] = useState({ src: '', alt: '', decorative: null as boolean | null, width: '', height: '' });
  const [error, setError] = useState('');
  useEffect(() => {
    if (!state) return;
    const a = state.attrs;
    setValues({ src: a.src, alt: a.alt, decorative: a.decorative, width: a.width ? String(a.width) : '', height: a.height ? String(a.height) : '' });
    setError('');
  }, [state]);
  const field = (name: 'src' | 'alt' | 'width' | 'height', label: string, type = 'text') => (
    <>
      <label htmlFor={`image-${name}`}>{label}</label>
      <input
        id={`image-${name}`}
        type={type}
        min={type === 'number' ? 1 : undefined}
        value={values[name]}
        disabled={name === 'alt' && values.decorative === true}
        onChange={(e) => setValues({ ...values, [name]: e.target.value })}
      />
    </>
  );
  return (
    <Dialog open={state !== null} title={state?.mode === 'edit' ? 'Edit image' : 'Insert image'} onClose={onClose}>
      <form
        onSubmit={(e) => {
          e.preventDefault();
          const width = Number(values.width);
          const height = Number(values.height);
          if (!values.src.startsWith('/media/') || values.src === '/media/') {
            setError('The image address must be a /media/ path from the media library.');
          } else if (!Number.isInteger(width) || width <= 0 || !Number.isInteger(height) || height <= 0) {
            setError('Width and height must be whole numbers of pixels.');
          } else onApply({ src: values.src, alt: values.decorative === true ? '' : values.alt, decorative: values.decorative, width, height });
        }}
        noValidate
      >
        {field('src', 'Address (/media/…)')}
        {field('alt', 'Alternative text')}
        <label htmlFor="image-decorative">Decorative image</label>
        <input
          id="image-decorative"
          type="checkbox"
          checked={values.decorative === true}
          onChange={(e) => setValues({ ...values, decorative: e.target.checked, alt: e.target.checked ? '' : values.alt })}
        />
        {field('width', 'Width (px)', 'number')}
        {field('height', 'Height (px)', 'number')}
        <p role="alert" className="form-error">
          {error}
        </p>
        <div className="dialog-actions">
          <button type="submit">{state?.mode === 'edit' ? 'Update' : 'Insert'}</button>
          <button type="button" className="secondary" onClick={onClose}>
            Cancel
          </button>
        </div>
      </form>
    </Dialog>
  );
}

import type { Editor } from '@tiptap/core';
import { useId, useRef, useState } from 'react';
import { applyTextType, BLOCK_TYPES, type BlockType, type ImageAttrs, insertImage, matchBlockTypes } from '../pt/blocks';
import { NODE } from '../pt/convert';
import { Button } from '../ui/Button';
import { Checkbox } from '../ui/Choice';
import { Dialog } from '../ui/Overlay';
import { Select } from '../ui/Select';
import { useEntryText } from './entry-text';

// Inserting a block: the list that opens on "/", the block type select and the
// image dialog. The body and every column of a Columns section use these, so a
// column offers what the body does. Sections are not block types: they come
// from Add section, which a column does not have.

// `x` is from the box's left edge, or from its right in right-to-left text.
type Slash = { editor: Editor; query: string; from: number; to: number; index: number; top: number; x: number; side: 'left' | 'right' };
type ImageEdit = { mode: 'insert' | 'edit'; attrs: ImageAttrs };

export type BlockInsert = ReturnType<typeof useBlockInsert>;

export function useBlockInsert() {
  const [slash, setSlash] = useState<Slash | null>(null);
  const [image, setImage] = useState<ImageEdit | null>(null);
  const dismissedAt = useRef<string | null>(null);

  // Opens or closes the list for the text before the caret.
  function update(editor: Editor) {
    const { selection } = editor.state;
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
    const coords = editor.view.coordsAtPos(from);
    // The list is a sibling of the text, so both are placed in the same box.
    const box = editor.view.dom.offsetParent?.getBoundingClientRect();
    const query = match[1] ?? '';
    const side = editor.view.dom.dir === 'rtl' ? 'right' : 'left';
    setSlash((prev) => ({
      editor,
      query,
      from,
      to: $from.pos,
      index: prev && prev.query === query ? prev.index : 0,
      top: coords.bottom - (box?.top ?? 0) + 4,
      x: side === 'right' ? (box?.right ?? 0) - coords.right : coords.left - (box?.left ?? 0),
      side,
    }));
  }

  function pick(editor: Editor, type: BlockType) {
    if (type.kind === 'image') setImage({ mode: 'insert', attrs: { src: '/media/', alt: '', decorative: null, width: 0, height: 0 } });
    else applyTextType(editor, type);
  }

  function choose(type: BlockType) {
    if (!slash) return;
    slash.editor.chain().focus().deleteRange({ from: slash.from, to: slash.to }).run();
    setSlash(null);
    pick(slash.editor, type);
  }

  function handleKey(event: KeyboardEvent): boolean {
    if (!slash) return false;
    const options = matchBlockTypes(slash.query);
    if (event.key === 'Escape') {
      event.stopPropagation();
      dismissedAt.current = `/${slash.query}`;
      setSlash(null);
      return true;
    }
    if (options.length === 0) return false;
    if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
      const step = event.key === 'ArrowDown' ? 1 : -1;
      setSlash({ ...slash, index: (slash.index + step + options.length) % options.length });
      return true;
    }
    if (event.key === 'Enter' || event.key === 'Tab') {
      const choice = options[Math.min(slash.index, options.length - 1)];
      if (choice) choose(choice);
      return true;
    }
    return false;
  }

  function editImage(editor: Editor) {
    const a = editor.getAttributes(NODE.image);
    setImage({ mode: 'edit', attrs: { src: a.src, alt: a.alt ?? '', decorative: a.decorative ?? null, width: a.width, height: a.height } });
  }

  return {
    slash,
    image,
    update,
    pick,
    choose,
    handleKey,
    editImage,
    // For an editor that lost focus: the page shows one list at a time.
    closeSlash: () => setSlash(null),
    closeImage: () => setImage(null),
  };
}

export function BlockTypeSelect({ editor, insert, label, current }: { editor: Editor; insert: BlockInsert; label: string; current: string | undefined }) {
  return (
    <Select
      label={label}
      hideLabel
      value={current ?? ''}
      options={[
        ...(current ? [] : [{ value: '', label: '—' }]),
        ...BLOCK_TYPES.map((t) => ({ value: t.id, label: t.kind === 'image' ? `Insert ${t.label.toLowerCase()}…` : t.label })),
      ]}
      onValueChange={(id) => {
        const type = BLOCK_TYPES.find((t) => t.id === id);
        if (type) insert.pick(editor, type);
      }}
    />
  );
}

// The list can open below the fold, most of all in the phone's section sheet.
const showList = (list: HTMLElement | null) => list?.scrollIntoView({ block: 'nearest' });

// The open list and dialog. Render it next to the editor's content.
export function BlockInsertMenus({ editor, insert }: { editor: Editor; insert: BlockInsert }) {
  const id = useId();
  const { slash, image } = insert;
  const options = slash ? matchBlockTypes(slash.query) : [];
  const index = slash ? Math.min(slash.index, options.length - 1) : 0;
  const choice = options[index];
  return (
    <>
      {slash && options.length > 0 && (
        <ul ref={showList} id={id} role="listbox" aria-label="Block types" className="slash-menu" style={{ top: slash.top, [slash.side]: `min(${slash.x}px, 100% - 13.5rem)` }}>
          {options.map((t, i) => (
            <li
              key={t.id}
              role="option"
              aria-selected={i === index}
              onMouseDown={(e) => {
                e.preventDefault();
                insert.choose(t);
              }}
            >
              {t.label}
            </li>
          ))}
        </ul>
      )}
      <div className="visually-hidden" aria-live="polite">
        {choice ? `${choice.label}, ${index + 1} of ${options.length}. Enter to choose, Escape to close.` : ''}
      </div>
      <ImageDialog
        state={image}
        // Into the text however it closes, not back to the select or button
        // that opened it. The editor's own focus command comes too early: the
        // closing dialog still holds focus.
        finalFocus={() => editor.view.dom}
        onClose={insert.closeImage}
        onApply={(attrs) => {
          insert.closeImage();
          if (image?.mode === 'edit') editor.chain().focus().updateAttributes(NODE.image, attrs).run();
          else insertImage(editor, attrs);
        }}
      />
    </>
  );
}

function ImageDialog({
  state,
  finalFocus,
  onClose,
  onApply,
}: {
  state: ImageEdit | null;
  finalFocus: () => HTMLElement;
  onClose: () => void;
  onApply: (attrs: ImageAttrs) => void;
}) {
  return (
    <Dialog
      open={state !== null}
      onOpenChange={(next) => {
        if (!next) onClose();
      }}
      finalFocus={finalFocus}
      size="sm"
      title={state?.mode === 'edit' ? 'Edit image' : 'Insert image'}
      footer={
        <>
          <Button onClick={onClose}>Cancel</Button>
          <Button type="submit" form="image-form" variant="primary">
            {state?.mode === 'edit' ? 'Update' : 'Insert'}
          </Button>
        </>
      }
    >
      {state && <ImageForm attrs={state.attrs} onApply={onApply} />}
    </Dialog>
  );
}

function ImageForm({ attrs: a, onApply }: { attrs: ImageAttrs; onApply: (attrs: ImageAttrs) => void }) {
  const [values, setValues] = useState({
    src: a.src,
    alt: a.alt,
    decorative: a.decorative,
    width: a.width ? String(a.width) : '',
    height: a.height ? String(a.height) : '',
  });
  const [error, setError] = useState('');
  const text = useEntryText();
  const field = (name: 'src' | 'alt' | 'width' | 'height', label: string, type = 'text') => (
    <div className="ui-field">
      <label className="ui-label" htmlFor={`image-${name}`}>
        {label}
      </label>
      <input
        id={`image-${name}`}
        className="ui-inp"
        {...(name === 'alt' ? text : name === 'src' && { dir: 'ltr' })}
        type={type}
        min={type === 'number' ? 1 : undefined}
        value={values[name]}
        disabled={name === 'alt' && values.decorative === true}
        onChange={(e) => setValues({ ...values, [name]: e.target.value })}
      />
    </div>
  );
  return (
    <form
      id="image-form"
      className="dialog-form"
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
      <Checkbox
        checked={values.decorative === true}
        onCheckedChange={(checked) => setValues({ ...values, decorative: checked, alt: checked ? '' : values.alt })}
      >
        Decorative image
      </Checkbox>
      {field('width', 'Width (px)', 'number')}
      {field('height', 'Height (px)', 'number')}
      <p role="alert" className="form-error">
        {error}
      </p>
    </form>
  );
}

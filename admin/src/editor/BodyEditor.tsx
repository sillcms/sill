import { useQuery } from '@tanstack/react-query';
import { type Editor, Extension } from '@tiptap/core';
import { redoDepth, undoDepth } from '@tiptap/pm/history';
import { TextSelection } from '@tiptap/pm/state';
import { EditorContent, useEditor, useEditorState } from '@tiptap/react';
import { type KeyboardEvent as ReactKeyboardEvent, type Ref, useEffect, useId, useImperativeHandle, useRef, useState, useSyncExternalStore } from 'react';
import { type Global, type GlobalValueLanguage, globalsQuery, pickableGlobals, pickerValue } from '../globals';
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
import type { ReviewThread, ThreadAnchor } from '../review';
import { Button } from '../ui/Button';
import { Checkbox } from '../ui/Choice';
import { Dialog, Tooltip } from '../ui/Overlay';
import { LoadError } from '../ui/Page';
import { Select } from '../ui/Select';
import { type AnchorResult, anchorRange, commentMarksKey, commentMarksPlugin, selectionAnchor } from './comments';
import { escapeUnused } from './focus-mode';
import type { HistoryStep } from './liveEditProtocol';
import type { DrawnSections } from './section-thumbs';
import { buildOutline, type OutlineHeading, resolveOutlineSelection } from './outline';
import { AddSectionButton, createSectionHosts, type InsertPlace, InsertSectionDialog, type LiveEditCommand, SectionLayer, type SectionLayerHandle } from './SectionEditor';

export type BodyEditorHandle = {
  focusAt: (pos: number) => void;
  commentAnchor: () => AnchorResult | null;
  // Gives a block added in the editor the _key its last save stored, so later
  // saves keep it and a thread anchored to it stays attached.
  pinKey: (index: number, key: string) => void;
  // Selects an anchor's text in the body; false when it is no longer there.
  selectAnchor: (anchor: ThreadAnchor) => boolean;
  // Runs a select or action from the live preview's page; false when the
  // section it names is not in the body, so nothing changed.
  liveEdit: (command: LiveEditCommand) => boolean;
  readShort: SectionLayerHandle['readShort'];
  writeShort: SectionLayerHandle['writeShort'];
  readText: SectionLayerHandle['readText'];
  writeText: SectionLayerHandle['writeText'];
  stepHistory: (step: HistoryStep) => void;
};

const CommentMarks = Extension.create({
  name: 'commentMarks',
  addProseMirrorPlugins: () => [commentMarksPlugin()],
});

const isCommentKey = (e: KeyboardEvent) => (e.metaKey || e.ctrlKey) && e.altKey && e.code === 'KeyM';

type Slash = { query: string; from: number; to: number; index: number; top: number; left: number };

const MARK_BUTTONS = [
  { mark: 'bold', label: 'Bold', shortcut: 'Mod+B' },
  { mark: 'italic', label: 'Italic', shortcut: 'Mod+I' },
  { mark: 'underline', label: 'Underline', shortcut: 'Mod+U' },
  { mark: 'code', label: 'Code', shortcut: 'Mod+E' },
] as const;

export function BodyEditor({
  initial,
  language,
  defaultLanguage,
  onChange,
  onOutlineChange,
  onHistoryChange,
  labelledBy,
  marks,
  activeMark,
  onComment,
  onMarkSelect,
  editable = true,
  selected = null,
  onSelect = () => {},
  previewUrl = null,
  loadPreviewUrl,
  drawn = null,
  onThumbVisible,
  ref,
}: {
  initial: readonly PTObject[];
  language: GlobalValueLanguage;
  defaultLanguage: GlobalValueLanguage | undefined;
  onChange: (body: PTObject[]) => void;
  onOutlineChange?: (headings: OutlineHeading[]) => void;
  // Whether there is a step to undo and one to redo.
  onHistoryChange?: (undo: boolean, redo: boolean) => void;
  labelledBy: string;
  // Open review threads, whose quotes are marked in the body.
  marks: readonly Pick<ReviewThread, 'id' | 'anchor'>[];
  activeMark: string | null;
  onComment: () => void;
  onMarkSelect: (threadId: string) => void;
  // False for a caller who may only read the entry: no typing and no section controls.
  editable?: boolean;
  // The selected section's _key, and where focus in a section card reports it.
  selected?: string | null;
  onSelect?: (key: string) => void;
  // The live preview's address, for the section picker's samples.
  previewUrl?: string | null;
  // Fetches a private sample address for the picker when no preview pane is open.
  loadPreviewUrl?: (() => Promise<string | null>) | undefined;
  // The sections of the draft the server holds, for the collapsed cards' thumbnails.
  drawn?: DrawnSections | null;
  onThumbVisible?: (() => void) | undefined;
  ref?: Ref<BodyEditorHandle>;
}) {
  const [slash, setSlash] = useState<Slash | null>(null);
  const dismissedAt = useRef<string | null>(null);
  const [linkOpen, setLinkOpen] = useState(false);
  const [globalOpen, setGlobalOpen] = useState(false);
  const [imageDialog, setImageDialog] = useState<{ mode: 'insert' | 'edit'; attrs: ImageAttrs } | null>(null);
  const wrapRef = useRef<HTMLDivElement>(null);
  const menuId = useId();
  const [unsafeLinks] = useState(() => countUnsafeLinks(initial));
  const [sectionHosts] = useState(createSectionHosts);
  const hosts = useSyncExternalStore(sectionHosts.subscribe, sectionHosts.snapshot);
  const [sectionFocus, setSectionFocus] = useState<number | null>(null);
  const sectionLayerRef = useRef<SectionLayerHandle>(null);
  // Where the new section goes, while the section picker is open.
  const [insertAt, setInsertAt] = useState<InsertPlace | null>(null);

  // useEditor hands each event to the options of the latest render, so these
  // callbacks see the current props and slash state without refs.
  const editor = useEditor({
    extensions: [...ptExtensions(sectionHosts.view), CommentMarks, sectionHosts.guard],
    content: toEditor(initial),
    editable,
    editorProps: {
      attributes: { 'aria-labelledby': labelledBy, 'aria-multiline': 'true', role: 'textbox', class: 'pt-editor' },
      handleKeyDown: (view, event) => {
        if (isCommentKey(event)) {
          event.preventDefault();
          const { from, to } = view.state.selection;
          if (selectionAnchor(view.state.doc, from, to).ok) onComment();
          return true;
        }
        return handleSlashKey(event);
      },
      handleDOMEvents: {
        keydown: (_view, event) => escapeUnused(event, slash !== null),
        click: (_view, event) => {
          const id = event.target instanceof Element ? event.target.closest('[data-thread]')?.getAttribute('data-thread') : null;
          if (id) onMarkSelect(id);
        },
      },
    },
    onCreate: ({ editor }) => {
      onOutlineChange?.(buildOutline(editor.state.doc));
      tellHistory(editor);
    },
    onUpdate: ({ editor }) => {
      onChange(fromEditor(editor.getJSON() as PMNode));
      onOutlineChange?.(buildOutline(editor.state.doc));
      tellHistory(editor);
      updateSlash(editor);
    },
    onSelectionUpdate: ({ editor }) => updateSlash(editor),
  });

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
            comment: selectionAnchor(editor.state.doc, editor.state.selection.from, editor.state.selection.to),
          }
        : null,
  });

  function tellHistory({ state }: Editor) {
    onHistoryChange?.(undoDepth(state) > 0, redoDepth(state) > 0);
  }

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
    if (!editor || !slash) return;
    editor.chain().focus().deleteRange({ from: slash.from, to: slash.to }).run();
    setSlash(null);
    if (type.kind === 'image') setImageDialog({ mode: 'insert', attrs: { src: '/media/', alt: '', decorative: null, width: 0, height: 0 } });
    else applyTextType(editor, type);
  }

  function handleSlashKey(event: KeyboardEvent): boolean {
    const current = slash;
    if (!current) return false;
    const options = matchBlockTypes(current.query);
    if (event.key === 'Escape') {
      event.stopPropagation();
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

  // The formatting controls are one tab stop; arrow keys move between them.
  // Comment is a tab stop of its own, so a reviewer reaches it with Tab.
  function toolbarKeys(e: ReactKeyboardEvent<HTMLDivElement>) {
    if (e.key !== 'ArrowRight' && e.key !== 'ArrowLeft' && e.key !== 'Home' && e.key !== 'End') return;
    const items = [...e.currentTarget.querySelectorAll<HTMLElement>('button:not(:disabled, .toolbar-comment)')];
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
    // No update event: a permission arriving with the session is not an edit.
    if (editor && !editor.isDestroyed && editor.isEditable !== editable) editor.setEditable(editable, false);
  }, [editor, editable]);

  useEffect(() => {
    if (!editor || editor.isDestroyed) return;
    editor.view.dispatch(editor.state.tr.setMeta(commentMarksKey, { threads: marks, active: activeMark }).setMeta('addToHistory', false));
  }, [editor, marks, activeMark]);

  useImperativeHandle(
    ref,
    () => ({
      focusAt(pos: number) {
        if (!editor || editor.isDestroyed) return;
        const selection = resolveOutlineSelection(editor.state.doc, pos);
        if (editor.view.dom instanceof HTMLElement) editor.view.dom.focus({ preventScroll: true });
        editor.view.dispatch(editor.state.tr.setSelection(selection).scrollIntoView());
      },
      commentAnchor() {
        if (!editor || editor.isDestroyed) return null;
        const { from, to } = editor.state.selection;
        return selectionAnchor(editor.state.doc, from, to);
      },
      pinKey(index: number, key: string) {
        if (!editor || editor.isDestroyed) return;
        const { doc } = editor.state;
        if (index >= doc.childCount) return;
        let pos = 0;
        for (let i = 0; i < index; i++) pos += doc.child(i).nodeSize;
        if (doc.child(index).attrs.key !== null) return;
        editor.view.dispatch(editor.state.tr.setNodeAttribute(pos, 'key', key).setMeta('addToHistory', false));
      },
      selectAnchor(anchor: ThreadAnchor) {
        if (!editor || editor.isDestroyed) return false;
        const range = anchorRange(editor.state.doc, anchor);
        if (!range) return false;
        if (editor.view.dom instanceof HTMLElement) editor.view.dom.focus({ preventScroll: true });
        editor.view.dispatch(editor.state.tr.setSelection(TextSelection.create(editor.state.doc, range.from, range.to)).scrollIntoView());
        return true;
      },
      liveEdit(command: LiveEditCommand) {
        return sectionLayerRef.current?.run(command) ?? false;
      },
      readShort: (key, field) => sectionLayerRef.current?.readShort(key, field) ?? null,
      writeShort: (key, field, patch) => sectionLayerRef.current?.writeShort(key, field, patch) ?? false,
      readText: (key, field) => sectionLayerRef.current?.readText(key, field) ?? null,
      writeText: (key, field, text, group) => sectionLayerRef.current?.writeText(key, field, text, group) ?? null,
      stepHistory(step) {
        if (!editor || editor.isDestroyed || !editor.isEditable) return;
        if (step === 'undo') editor.commands.undo();
        else editor.commands.redo();
      },
    }),
    [editor],
  );

  if (!editor || !state) return null;
  const options = slash ? matchBlockTypes(slash.query) : [];
  const slashIndex = slash ? Math.min(slash.index, options.length - 1) : 0;
  const slashChoice = slash && options.length > 0 ? options[slashIndex] : undefined;
  const indentable = state.listItem !== null;

  return (
    <div
      className="body-editor"
      ref={wrapRef}
      onFocus={(e) => {
        const key = e.target instanceof Element ? e.target.closest<HTMLElement>('.sec-host')?.dataset.key : undefined;
        if (key) onSelect(key);
      }}
    >
      <div role="toolbar" aria-label="Formatting" className="toolbar" onKeyDown={toolbarKeys} hidden={!editable}>
        <Select
          label="Block type"
          hideLabel
          value={state.block?.id ?? ''}
          options={[
            ...(state.block ? [] : [{ value: '', label: '—' }]),
            ...BLOCK_TYPES.map((t) => ({ value: t.id, label: t.kind === 'image' ? `Insert ${t.label.toLowerCase()}…` : t.label })),
          ]}
          onValueChange={(id) => {
            const type = BLOCK_TYPES.find((t) => t.id === id);
            if (!type) return;
            if (type.kind === 'image') setImageDialog({ mode: 'insert', attrs: { src: '/media/', alt: '', decorative: null, width: 0, height: 0 } });
            else applyTextType(editor, type);
          }}
        />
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
        <button type="button" tabIndex={-1} aria-haspopup="dialog" onClick={() => setGlobalOpen(true)}>
          Global value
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
        <Tooltip content={state.comment.ok ? 'Comment on the selected text (Ctrl+Alt+M, ⌘⌥M)' : state.comment.reason}>
          <button
            type="button"
            className="toolbar-comment"
            aria-disabled={!state.comment.ok || undefined}
            aria-keyshortcuts="Control+Alt+M Meta+Alt+M"
            aria-describedby={state.comment.ok ? undefined : `${menuId}-comment-why`}
            onMouseDown={(e) => e.preventDefault()}
            onClick={() => {
              if (state.comment.ok) onComment();
            }}
          >
            Comment
          </button>
        </Tooltip>
        <span id={`${menuId}-comment-why`} hidden>
          {state.comment.ok ? '' : state.comment.reason}
        </span>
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
      <SectionLayer
        editor={editor}
        hosts={hosts}
        editable={editable}
        focusRequest={sectionFocus}
        onFocused={() => setSectionFocus(null)}
        onDeleteRequest={sectionHosts.onDeleteRequest}
        focusAdd={() => wrapRef.current?.querySelector<HTMLElement>('.sec-add')?.focus()}
        onInsertRequest={setInsertAt}
        selected={selected}
        onSelect={onSelect}
        drawn={drawn}
        onThumbVisible={onThumbVisible}
        ref={sectionLayerRef}
      />
      {editable && (
        <div className="sec-inserter">
          <AddSectionButton onOpen={() => setInsertAt('end')} />
        </div>
      )}
      <InsertSectionDialog editor={editor} at={editable ? insertAt : null} previewUrl={previewUrl} loadPreviewUrl={loadPreviewUrl} onClose={() => setInsertAt(null)} onAdded={setSectionFocus} />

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
      {globalOpen && (
        <GlobalDialog
          language={language}
          defaultLanguage={defaultLanguage}
          onClose={() => {
            setGlobalOpen(false);
            editor.commands.focus();
          }}
          onPick={(global) => {
            setGlobalOpen(false);
            editor
              .chain()
              .focus()
              .insertContent({ type: NODE.global, attrs: { key: null, global: global.key } })
              .run();
          }}
        />
      )}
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

// Mounted only while open, so the globals list is fetched only when needed.
export function GlobalDialog({ language, defaultLanguage, onClose, onPick }: { language: GlobalValueLanguage; defaultLanguage: GlobalValueLanguage | undefined; onClose: () => void; onPick: (global: Global) => void }) {
  const { data: all, isPending, isError, refetch } = useQuery(globalsQuery);
  const data = all && pickableGlobals(all);
  return (
    <Dialog
      open
      onOpenChange={(next) => {
        if (!next) onClose();
      }}
      size="sm"
      title="Insert a global value"
      description="The page shows the global's current value, so a later change in Settings, Globals updates every page that uses it."
      footer={<Button onClick={onClose}>Cancel</Button>}
    >
      {isPending && <p className="ui-help">Loading globals…</p>}
      {isError && <LoadError what="globals" onRetry={() => void refetch()} />}
      {data && data.length === 0 && <p className="ui-help">No globals yet. An administrator adds them in Settings, Globals.</p>}
      {data && data.length > 0 && (
        <ul className="global-pick">
          {data.map((global) => {
            const shown = pickerValue(global, language, defaultLanguage);
            return (
              <li key={global.id}>
                <button type="button" className="global-pick-item" onClick={() => onPick(global)}>
                  <span>{global.label}</span>
                  {shown ? (
                    <bdi className="ui-help" lang={shown.lang} dir={shown.direction ?? 'auto'}>
                      {shown.text}
                    </bdi>
                  ) : (
                    <span className="ui-help">No value yet</span>
                  )}
                </button>
              </li>
            );
          })}
        </ul>
      )}
    </Dialog>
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
  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        if (!next) onClose();
      }}
      size="sm"
      title="Link"
      footer={
        <>
          <Button onClick={onClose}>Cancel</Button>
          <Button type="submit" form="link-form" variant="primary">
            Apply
          </Button>
        </>
      }
    >
      <LinkForm initial={initial} onApply={onApply} />
    </Dialog>
  );
}

// The dialog mounts its content only while open, so each opening starts from
// the current link with no error left over.
function LinkForm({ initial, onApply }: { initial: string; onApply: (href: string) => void }) {
  const [href, setHref] = useState(initial);
  const [error, setError] = useState('');
  return (
    <form
      id="link-form"
      className="ui-field"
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
      <label className="ui-label" htmlFor="link-href">
        Address
      </label>
      <input
        id="link-href"
        className="ui-inp"
        value={href}
        onChange={(e) => setHref(e.target.value)}
        aria-invalid={error ? true : undefined}
        aria-describedby="link-help link-error"
      />
      <p id="link-help" className="ui-help">
        Leave empty to remove the link.
      </p>
      <p id="link-error" role="alert" className="form-error">
        {error}
      </p>
    </form>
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
  return (
    <Dialog
      open={state !== null}
      onOpenChange={(next) => {
        if (!next) onClose();
      }}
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
  const field = (name: 'src' | 'alt' | 'width' | 'height', label: string, type = 'text') => (
    <div className="ui-field">
      <label className="ui-label" htmlFor={`image-${name}`}>
        {label}
      </label>
      <input
        id={`image-${name}`}
        className="ui-inp"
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

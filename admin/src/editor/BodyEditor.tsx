import { useQuery } from '@tanstack/react-query';
import { type Editor, Extension } from '@tiptap/core';
import { redoDepth, undoDepth } from '@tiptap/pm/history';
import { TextSelection } from '@tiptap/pm/state';
import { EditorContent, useEditor, useEditorState } from '@tiptap/react';
import { CircleAlert } from 'lucide-react';
import { type KeyboardEvent as ReactKeyboardEvent, type Ref, useEffect, useId, useImperativeHandle, useMemo, useRef, useState, useSyncExternalStore } from 'react';
import { type Global, type GlobalValueLanguage, globalsQuery, pickableGlobals, pickerValue } from '../globals';
import { activeBlockType } from '../pt/blocks';
import { fromEditor, MARK, NODE, type PMNode, type PTObject, toEditor } from '../pt/convert';
import { ptExtensions } from '../pt/extensions';
import { linkHref, LINK_RULE } from '../pt/href';
import type { ReviewThread, ThreadAnchor } from '../review';
import { closeToast, showToast } from '../toast';
import { Button } from '../ui/Button';
import { Dialog, Tooltip } from '../ui/Overlay';
import { LoadError } from '../ui/Page';
import { BlockInsertMenus, BlockTypeSelect, useBlockInsert } from './BlockInsert';
import { type AnchorResult, anchorRange, commentMarksKey, commentMarksPlugin, selectionAnchor } from './comments';
import { escapeUnused } from './focus-mode';
import type { HistoryStep } from './liveEditProtocol';
import type { DrawnSections } from './section-thumbs';
import { buildOutline, type OutlineHeading, putCursor } from './outline';
import { AddSectionButton, createSectionHosts, type InsertPlace, InsertSectionDialog, type LiveEditCommand, SectionLayer, type SectionLayerHandle } from './SectionEditor';
import { EntryTextContext } from './entry-text';
import { type RefusedLink, refusedLinks } from './refused-links';

export type BodyEditorHandle = {
  // Puts the cursor in a heading of the outline and scrolls it into view.
  focusHeading: (heading: OutlineHeading) => void;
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

const REFUSED_TOAST = 'refused-links';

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
  // Undefined for a caller who may not comment on the entry.
  onComment: (() => void) | undefined;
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
  const insert = useBlockInsert();
  // The link the dialog is open for, and the editor its text is in.
  const [linking, setLinking] = useState<{ at: Editor; href: string } | null>(null);
  const [globalOpen, setGlobalOpen] = useState(false);
  const wrapRef = useRef<HTMLDivElement>(null);
  const menuId = useId();
  const [sectionHosts] = useState(createSectionHosts);
  const hosts = useSyncExternalStore(sectionHosts.subscribe, sectionHosts.snapshot);
  const [sectionFocus, setSectionFocus] = useState<number | null>(null);
  const sectionLayerRef = useRef<SectionLayerHandle>(null);
  // Where the new section goes, while the section picker is open.
  const [insertAt, setInsertAt] = useState<InsertPlace | null>(null);

  const text = { lang: language.code, dir: language.direction };

  // useEditor hands each event to the options of the latest render, so these
  // callbacks see the current props and block menu without refs.
  const editor = useEditor({
    extensions: [...ptExtensions(sectionHosts.view), CommentMarks, sectionHosts.guard],
    content: toEditor(initial),
    editable,
    editorProps: {
      attributes: { 'aria-labelledby': labelledBy, 'aria-multiline': 'true', role: 'textbox', class: 'pt-editor', ...(text.dir && { dir: text.dir }), lang: language.code },
      handleKeyDown: (view, event) => {
        if (isCommentKey(event)) {
          event.preventDefault();
          const { from, to } = view.state.selection;
          if (selectionAnchor(view.state.doc, from, to).ok) onComment?.();
          return true;
        }
        return insert.handleKey(event);
      },
      handleDOMEvents: {
        keydown: (_view, event) => escapeUnused(event, insert.slash !== null),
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
      insert.update(editor);
    },
    onSelectionUpdate: ({ editor }) => insert.update(editor),
    onBlur: insert.closeSlash,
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

  const doc = useEditorState({ editor, selector: ({ editor }) => editor?.state.doc ?? null, equalityFn: (a, b) => a === b });
  const refused = useMemo(() => (doc && editable ? refusedLinks(doc) : []), [doc, editable]);
  const refusedTitle = refused.length === 1 ? "A link won't work on the site" : `${refused.length} links won't work on the site`;

  const noticeRef = useRef<HTMLElement>(null);
  const told = useRef(0);

  // The notice is above the text, and a link can be pasted far below it.
  useEffect(() => {
    const before = told.current;
    if (refused.length === before) return;
    told.current = refused.length;
    if (refused.length < before) {
      closeToast(REFUSED_TOAST);
      return;
    }
    const notice = noticeRef.current;
    const box = notice?.getBoundingClientRect();
    if (!notice || !box || (box.bottom > 0 && box.top < window.innerHeight)) return;
    const show = () => {
      notice.scrollIntoView({ block: 'center' });
      notice.querySelector('button')?.focus({ preventScroll: true });
    };
    showToast(refusedTitle, { label: 'Show', onClick: show }, { id: REFUSED_TOAST });
  }, [refused.length, refusedTitle]);
  useEffect(
    () => () => {
      if (told.current > 0) closeToast(REFUSED_TOAST);
    },
    [],
  );

  function correctLink({ section, from, to, href }: RefusedLink) {
    // Visual mode shows the selected section only.
    if (section) onSelect(section.key);
    const at = section ? sectionLayerRef.current?.textEditor(section) : editor;
    if (!at) return;
    putCursor(at, from);
    at.commands.setTextSelection({ from, to });
    setLinking({ at, href });
  }

  function tellHistory({ state }: Editor) {
    onHistoryChange?.(undoDepth(state) > 0, redoDepth(state) > 0);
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
      focusHeading(heading: OutlineHeading) {
        if (!editor || editor.isDestroyed) return;
        if (heading.section) sectionLayerRef.current?.focusHeading(heading.section);
        else putCursor(editor, heading.pos);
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
  const indentable = state.listItem !== null;

  return (
    <EntryTextContext.Provider value={text}>
    <div
      className="body-editor"
      data-dir={language.direction}
      ref={wrapRef}
      onFocus={(e) => {
        const key = e.target instanceof Element ? e.target.closest<HTMLElement>('.sec-host')?.dataset.key : undefined;
        if (key) onSelect(key);
      }}
    >
      <div role="toolbar" aria-label="Formatting" className="toolbar" onKeyDown={toolbarKeys} hidden={!editable}>
        <BlockTypeSelect editor={editor} insert={insert} label="Block type" current={state.block?.id} />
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
        <button type="button" tabIndex={-1} aria-pressed={state.link} onClick={() => setLinking({ at: editor, href: (editor.getAttributes(MARK.link).href as string | undefined) ?? '' })}>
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
          onClick={() => insert.editImage(editor)}
        >
          Edit image
        </button>
        {onComment && (
          <>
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
          </>
        )}
      </div>
      <div role="status" className="visually-hidden">
        {refused.length > 0 && refusedTitle}
      </div>
      {refused.length > 0 && (
        <section className="ed-draft-notice" aria-label="Links to correct" data-attention ref={noticeRef}>
          <CircleAlert size={18} aria-hidden />
          <div>
            <h2>{refusedTitle}</h2>
            <p>The site can't use the address, so visitors get the text without its link. Choose a link to correct it.</p>
            <ul className="outline">
              {refused.map((link) => (
                <li key={`${link.section?.key ?? ''} ${link.section?.field ?? ''} ${link.from}`}>
                  <button type="button" className="outline-button" onClick={() => correctLink(link)}>
                    <bdi className="outline-text" {...text}>{link.text}</bdi> <bdi dir="ltr">{link.href || 'No address'}</bdi>
                    {link.removed && <span className="outline-skip">Removed here. Saving stores the text without it.</span>}
                  </button>
                </li>
              ))}
            </ul>
          </div>
        </section>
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

      <BlockInsertMenus editor={editor} insert={insert} />

      <LinkDialog
        open={linking !== null}
        initial={linking?.href ?? ''}
        onClose={() => {
          setLinking(null);
          linking?.at.commands.focus();
        }}
        onApply={(href) => {
          if (!linking) return;
          const { at } = linking;
          setLinking(null);
          const chain = at.chain().focus().extendMarkRange(MARK.link);
          if (href) chain.setMark(MARK.link, { key: at.getAttributes(MARK.link).key ?? null, href }).run();
          else chain.unsetMark(MARK.link).unsetMark(MARK.removedLink).run();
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
    </div>
    </EntryTextContext.Provider>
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
// the current link, and says at once what is wrong with a stored address.
function LinkForm({ initial, onApply }: { initial: string; onApply: (href: string) => void }) {
  const [href, setHref] = useState(initial);
  const [error, setError] = useState(initial === '' || linkHref(initial) === initial ? '' : LINK_RULE);
  return (
    <form
      id="link-form"
      className="ui-field"
      onSubmit={(e) => {
        e.preventDefault();
        const value = href.trim();
        const safe = value ? linkHref(value) : '';
        if (safe === null) {
          setError(LINK_RULE);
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

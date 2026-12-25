import { Editor, Extension, type JSONContent, type NodeViewRenderer } from '@tiptap/core';
import type { Node as ProseMirrorNode } from '@tiptap/pm/model';
import { Plugin } from '@tiptap/pm/state';
import { EditorContent, useEditor, useEditorState } from '@tiptap/react';
import {
  ArrowDown,
  ArrowUp,
  ChevronDown,
  ChevronRight,
  Copy,
  EyeOff,
  GripVertical,
  type LucideIcon,
  Plus,
  Settings2,
  Trash2,
} from 'lucide-react';
import { useQuery } from '@tanstack/react-query';
import { type DragEvent, type KeyboardEvent, type ReactNode, type Ref, useEffect, useId, useImperativeHandle, useLayoutEffect, useRef, useState } from 'react';
import { createPortal } from 'react-dom';
import { activeBlockType, activeItemKind, itemKindChoices, applyItemKind } from '../pt/blocks';
import { fromEditor, NODE, type PMNode, type PTObject, toEditor } from '../pt/convert';
import { ptExtensions } from '../pt/extensions';
import { linkHref, LINK_RULE, phoneWithoutSpaces } from '../pt/href';
import { closeToast, showToast } from '../toast';
import { Badge } from '../ui/Badge';
import { Button, IconButton } from '../ui/Button';
import { Switch } from '../ui/Choice';
import { Field, Input, Textarea } from '../ui/Field';
import { Dialog } from '../ui/Overlay';
import { Select } from '../ui/Select';
import { BlockInsertMenus, BlockTypeSelect, useBlockInsert } from './BlockInsert';
import { escapeUnused } from './focus-mode';
import type { SectionTarget } from './headings';
import { knownField, type FrameMessage } from './liveEditProtocol';
import { MediaPicker } from './MediaPicker';
import { buildOutline, putCursor } from './outline';
import { SampleFrame, SectionPicker } from './SectionPicker';
import { type DrawnSections, thumbSrc } from './section-thumbs';
import { readShortField, type ShortField, type ShortFieldPatch, writeShortField } from './short-fields';
import { readPageText, writePageText } from './page-text';
import { DEFAULT_STYLE, sectionStylesQuery, styleOptions } from './section-styles';
import {
  anchorsIn,
  cancelledText,
  droppedText,
  duplicateAt,
  guardedRemoval,
  insertSection,
  isObject,
  rowsForColumns,
  type Json,
  liftedText,
  MAX_BADGE,
  MAX_CELL_TEXT,
  MAX_LINK_LABEL,
  MAX_SECTION_LABEL,
  list,
  movedText,
  moveSection,
  newSection,
  objects,
  positionOfSection,
  removeSection,
  restoreDeleted,
  restoreSection,
  sectionHasContent,
  sectionsIn,
  sectionSummary,
  sectionType,
  settingsOf,
  str,
  topIndex,
  trimSpace,
  typeInSection,
  updateSection,
  validAnchor,
} from './sections';
import { ADMIN_TEXT, useEntryText } from './entry-text';

type Host = { id: number; dom: HTMLElement; getPos: () => number | undefined };

// ProseMirror owns each section's host element; React draws the card into it
// through a portal, so the card keeps the admin's providers (queries, toasts).
// The host tells ProseMirror to leave every event and DOM change inside it
// alone: the card's inputs and the column editors manage themselves.
export function createSectionHosts() {
  let hosts: Host[] = [];
  let next = 0;
  const listeners = new Set<() => void>();
  const emit = () => listeners.forEach((l) => l());
  const view: NodeViewRenderer = ({ getPos }) => {
    const dom = document.createElement('div');
    dom.className = 'sec-host';
    dom.contentEditable = 'false';
    const host: Host = { id: ++next, dom, getPos };
    hosts = [...hosts, host];
    emit();
    return {
      dom,
      update: (node: ProseMirrorNode) => node.type.name === 'ptSection',
      stopEvent: () => true,
      ignoreMutation: () => true,
      // ProseMirror's default makes a selected atom draggable as a whole;
      // sections move only by their handle.
      selectNode: () => dom.classList.add('ProseMirror-selectednode'),
      deselectNode: () => dom.classList.remove('ProseMirror-selectednode'),
      destroy() {
        hosts = hosts.filter((h) => h !== host);
        emit();
      },
    };
  };
  // The editor's own delete keys, cut and typing over a selection would remove
  // a section with content without the card's confirmation: the guard stops
  // that transaction and asks the section layer to confirm instead.
  let askDelete: ((pos: number) => void) | null = null;
  const guard = Extension.create({
    name: 'sectionDeleteGuard',
    addProseMirrorPlugins: () => [
      new Plugin({
        filterTransaction(tr) {
          const pos = guardedRemoval(tr);
          if (pos === null) return true;
          const ask = askDelete;
          if (ask) queueMicrotask(() => ask(pos));
          return false;
        },
      }),
    ],
  });
  return {
    view,
    guard,
    onDeleteRequest(listener: (pos: number) => void) {
      askDelete = listener;
      return () => {
        if (askDelete === listener) askDelete = null;
      };
    },
    subscribe(listener: () => void) {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
    snapshot: () => hosts,
  };
}

// Where a new section goes: a top-level index, or the end of the body.
export type InsertPlace = number | 'end';

export function AddSectionButton({ onOpen }: { onOpen: () => void }) {
  return (
    <Button size="sm" className="sec-add" aria-haspopup="dialog" onClick={onOpen}>
      <Plus size={14} aria-hidden /> Add section
    </Button>
  );
}

// The section picker, opened by the form's Add section button or the live
// preview's add-section line with the place already set.
export function InsertSectionDialog({
  editor,
  at,
  previewUrl,
  loadPreviewUrl,
  onClose,
  onAdded,
}: {
  editor: Editor;
  at: InsertPlace | null;
  previewUrl: string | null;
  loadPreviewUrl?: (() => Promise<string | null>) | undefined;
  onClose: () => void;
  onAdded: (index: number) => void;
}) {
  if (at === null) return null;
  return (
    <SectionPicker
      title={at === 'end' ? 'Add a section' : 'Add a section here'}
      previewUrl={previewUrl}
      loadPreviewUrl={loadPreviewUrl}
      onClose={onClose}
      onPick={(t, style) => {
        const block = newSection(t, anchorsIn(editor.state.doc));
        if (style) block.settings = { ...settingsOf(block), style };
        editor.view.dispatch((at === 'end' ? insertSection(editor.state, block) : restoreSection(editor.state, block, at)).scrollIntoView());
        onClose();
        onAdded(sectionsIn(editor.state.doc).findIndex((s) => s.block._key === block._key));
      }}
    />
  );
}

// A keyboard lift: the section lifted from `from` would drop at `at`. The
// document does not change until it drops, so Escape leaves no trace in it,
// its history or the autosave.
type Lift = { from: number; at: number };
type Drag = { from: number; slot: number | null };
// The section to focus after a change (by index among sections), or the Add
// section button when none is left.
type FocusTarget = number | 'add';

// A select or action message from the live preview's edit layer.
export type LiveEditCommand = Extract<FrameMessage, { type: 'select' | 'action' }>;
export type SectionLayerHandle = {
  // Runs a command from the page; false when its section is not in the body or the action cannot apply, so nothing changed.
  run: (command: LiveEditCommand) => boolean;
  // A button or image field for the popover on the page; null when the section or field is unknown or may not change.
  readShort: (key: string, field: string) => ShortField | null;
  // Writes it as the card's own fields do; false when it is gone or may not change.
  writeShort: (key: string, field: string, patch: ShortFieldPatch) => boolean;
  // A text field typed on the page; null when the section or field is unknown or may not change.
  readText: (key: string, field: string) => string | null;
  // Stores the page's text and returns what the field now holds, or null when
  // nothing may change. Consecutive writes with one group undo in one step.
  writeText: (key: string, field: string, text: string, group: string) => string | null;
  // Puts the cursor in a section's heading, or on its card while that is collapsed.
  focusHeading: (target: SectionTarget) => void;
  // The editor of a text in a section. While its card is collapsed there is
  // none, and the card takes the focus.
  textEditor: (target: SectionTarget) => Editor | null;
};

export function SectionLayer({
  editor,
  hosts,
  editable,
  focusRequest,
  onFocused,
  onDeleteRequest,
  focusAdd,
  onInsertRequest,
  selected,
  onSelect,
  drawn,
  onThumbVisible,
  ref,
}: {
  editor: Editor;
  hosts: readonly Host[];
  editable: boolean;
  // A section the body editor wants focused after it changed (by index among sections).
  focusRequest: number | null;
  onFocused: () => void;
  // Where the editor's own delete keys ask to remove a section with content.
  onDeleteRequest: (listener: (pos: number) => void) => () => void;
  focusAdd: () => void;
  // Asks for the section picker, to insert at this top-level index.
  onInsertRequest: (index: number) => void;
  // The selected section's _key: its card is marked, and visual mode shows only that card.
  selected: string | null;
  // Selects a section whose card must show before it can take focus.
  onSelect: (key: string) => void;
  // The sections of the draft the server holds, for the collapsed cards' thumbnails.
  drawn: DrawnSections | null;
  onThumbVisible?: (() => void) | undefined;
  ref?: Ref<SectionLayerHandle>;
}) {
  const text = useEntryText();
  const doc = useEditorState({ editor, selector: ({ editor: e }) => e?.state.doc ?? null, equalityFn: (a, b) => a === b });
  const [lift, setLift] = useState<Lift | null>(null);
  const [drag, setDrag] = useState<Drag | null>(null);
  // The dragged section, set at once: a drop can arrive before the state above renders.
  const dragFrom = useRef<number | null>(null);
  const [focusAt, setFocusAt] = useState<FocusTarget | null>(null);
  const [announcement, setAnnouncement] = useState('');
  // A live region reads only a change of its text, so a repeated message gets a no-break space, which is not read aloud.
  const announce = (message: string) => setAnnouncement((last) => (last === message ? `${message}\u00A0` : message));
  // The section the confirmation asks about, by its stored value: the
  // document can change while the dialog is open, so the delete finds it again.
  const [confirming, setConfirming] = useState<{ block: Json; label: string } | null>(null);
  // Set when the confirmation deleted the section, so the dialog leaves focus to the layer.
  const deleted = useRef(false);
  // The last delete's Undo toast while it is open; the next delete replaces it.
  const openToast = useRef<string | null>(null);
  // Deferred callbacks (dialog, toast) read the current rights, not those of the render that made them.
  const canEdit = useRef(editable);
  const instructions = useId();
  // Set while a move re-creates the moved card, so the handle losing focus
  // then does not end a keyboard lift.
  const moving = useRef(false);
  const sections = doc ? sectionsIn(doc) : [];
  const total = sections.length;
  // The group of page writes whose first change is already in the undo history.
  const typedGroup = useRef('');
  const mayEdit = () => canEdit.current && editor.isEditable && !editor.isDestroyed;

  // The host of each section by its index among sections.
  const placed = hosts
    .map((host) => {
      const pos = host.getPos();
      const index = sections.findIndex((s) => s.pos === pos);
      return { host, index, section: sections[index] };
    })
    .filter((p) => p.section !== undefined);

  const wanted = focusAt ?? focusRequest;
  useEffect(() => {
    if (wanted === null) return;
    if (wanted === 'add' || wanted < 0 || wanted >= total) {
      // No section is left to focus, or the one asked for is gone: never keep a
      // request that would win over the next one.
      if (wanted === 'add') focusAdd();
      setFocusAt(null);
      onFocused();
      return;
    }
    const at = placed.find((p) => p.index === wanted);
    const target = at?.host.dom.querySelector<HTMLElement>('.sec-handle, .sec-head');
    if (!at || !target) return;
    // Visual mode shows the selected card only: a section added or moved
    // there is selected first and focused once its card shows.
    const key = str(at.section?.block._key);
    if (!at.host.dom.hasAttribute('data-selected') && !target.checkVisibility() && key) {
      onSelect(key);
      return;
    }
    target.focus();
    target.scrollIntoView({ block: 'nearest' });
    moving.current = false;
    setFocusAt(null);
    onFocused();
  });

  const closeUndo = () => {
    const id = openToast.current;
    openToast.current = null;
    if (id !== null) closeToast(id);
  };
  // Losing edit rights ends whatever was about to change the document.
  useEffect(() => {
    canEdit.current = editable;
    if (editable) return;
    setConfirming(null);
    setLift(null);
    setDrag(null);
    dragFrom.current = null;
    closeUndo();
  }, [editable]);

  // A layout effect, so a card the page just selected is shown before the
  // command focuses its field.
  useLayoutEffect(() => {
    for (const { host, section } of placed) {
      const key = str(section?.block._key);
      host.dom.dataset.key = key;
      host.dom.toggleAttribute('data-selected', key !== '' && key === selected);
    }
  });

  useEffect(
    () =>
      onDeleteRequest((pos) => {
        if (!mayEdit()) return;
        const node = editor.state.doc.nodeAt(pos);
        if (!node || !isObject(node.attrs.block)) return;
        setConfirming({ block: node.attrs.block, label: sectionType(node.attrs.block._type)?.label ?? 'Section' });
      }),
  );

  const labelOf = (index: number) => sectionType(sections[index]?.block._type)?.label ?? 'Section';

  // The card buttons and the live preview's section menu both run these, so
  // either way gives the same body.
  function duplicate(index: number, pos: number | undefined) {
    const tr = pos === undefined || !mayEdit() ? null : duplicateAt(editor.state, pos);
    if (!tr) return;
    editor.view.dispatch(tr);
    setFocusAt(index + 1);
    announce(`${labelOf(index)} section duplicated at position ${index + 2} of ${total + 1}.`);
  }

  function askDelete(index: number, block: Json, pos: number | undefined) {
    if (pos === undefined) return;
    if (sectionHasContent(block)) setConfirming({ block, label: labelOf(index) });
    else remove(pos);
  }

  function setHidden(block: Json, pos: number | undefined, hidden: boolean) {
    if (pos === undefined || !mayEdit()) return;
    const settings: Json = { ...settingsOf(block), hidden: true };
    if (!hidden) delete settings.hidden;
    editor.view.dispatch(updateSection(editor.state, pos, { ...block, settings }));
  }

  // Fills the card's focus target: the field asked for, or the card's handle.
  function focusCard(index: number, field: string | undefined): boolean {
    const dom = placed.find((p) => p.index === index)?.host.dom;
    const target = field ? dom?.querySelector<HTMLElement>(`[data-field="${CSS.escape(field)}"]`) : dom?.querySelector<HTMLElement>('.sec-handle, .sec-head');
    if (!target) return false;
    target.focus();
    target.scrollIntoView({ block: 'center' });
    return true;
  }

  function textEditor(index: number, field: string): Editor | null {
    const dom = placed.find((p) => p.index === index)?.host.dom.querySelector(`[data-field="${CSS.escape(field)}"] .pt-editor`);
    return dom && 'editor' in dom && dom.editor instanceof Editor ? dom.editor : null;
  }

  useImperativeHandle(ref, () => ({
    readShort(key, field) {
      const at = sections.find((s) => s.block._key === key);
      return at && mayEdit() ? readShortField(at.block, field) : null;
    },
    writeShort(key, field, patch) {
      const at = sections.find((s) => s.block._key === key);
      const next = at && mayEdit() ? writeShortField(at.block, field, patch) : null;
      if (!at || !next) return false;
      editor.view.dispatch(updateSection(editor.state, at.pos, next));
      return true;
    },
    readText(key, field) {
      const at = sectionsIn(editor.state.doc).find((s) => s.block._key === key);
      return at && mayEdit() ? readPageText(at.block, field) : null;
    },
    writeText(key, field, text, group) {
      const at = sectionsIn(editor.state.doc).find((s) => s.block._key === key);
      const next = at && mayEdit() ? writePageText(at.block, field, text) : null;
      if (!at || !next) return null;
      if (next.text !== readPageText(at.block, field)) {
        editor.view.dispatch(typeInSection(editor.state, at.pos, next.block, group, typedGroup.current !== group));
        typedGroup.current = group;
      }
      return next.text;
    },
    focusHeading({ key, field, nth }) {
      const index = sections.findIndex((s) => s.block._key === key);
      if (nth === undefined) {
        if (!focusCard(index, field)) focusCard(index, undefined);
        return;
      }
      const column = textEditor(index, field);
      const heading = column ? buildOutline(column.state.doc)[nth] : undefined;
      if (column && heading) putCursor(column, heading.pos);
      else focusCard(index, undefined);
    },
    textEditor({ key, field }) {
      const index = sections.findIndex((s) => s.block._key === key);
      const found = textEditor(index, field);
      if (!found) focusCard(index, undefined);
      return found;
    },
    run(command) {
      const index = sections.findIndex((s) => command.key !== null && s.block._key === command.key);
      const at = sections[index];
      if (command.type === 'select') {
        if (!at) return command.key === null;
        // A field the section lacks (unknown name, or an item past the end) changes nothing.
        if (command.field !== undefined && !knownField(at.block._type, command.field)) return false;
        return focusCard(index, command.field);
      }
      if (!at || !mayEdit()) return false;
      switch (command.action) {
        case 'up':
        case 'down': {
          const to = index + (command.action === 'up' ? -1 : 1);
          if (to < 0 || to >= total) return false;
          move(index, to, `${labelOf(index)} ${movedText(to, total)}`);
          return true;
        }
        case 'duplicate':
          duplicate(index, at.pos);
          return true;
        case 'hide':
          setHidden(at.block, at.pos, true);
          return true;
        case 'delete':
          askDelete(index, at.block, at.pos);
          return true;
        case 'add-before':
        case 'add-after': {
          const top = topIndex(editor.state.doc, at.pos);
          onInsertRequest(command.action === 'add-before' ? top : top + 1);
          return true;
        }
      }
    },
  }));

  if (!doc) return null;

  function move(from: number, to: number, say: string) {
    if (!mayEdit()) return;
    const tr = moveSection(editor.state, from, to);
    moving.current = true;
    if (tr) editor.view.dispatch(tr);
    setFocusAt(to);
    announce(say);
  }

  function handleKey(index: number, e: KeyboardEvent<HTMLButtonElement>) {
    const label = labelOf(index);
    if (e.key === ' ' || e.key === 'Enter') {
      e.preventDefault();
      if (lift) {
        setLift(null);
        if (lift.at === lift.from) announce(droppedText(label, lift.at, total));
        else move(lift.from, lift.at, droppedText(label, lift.at, total));
      } else {
        setLift({ from: index, at: index });
        announce(liftedText(label, index, total));
      }
      return;
    }
    if (!lift) return;
    if (e.key === 'Escape') {
      e.preventDefault();
      e.stopPropagation();
      setLift(null);
      announce(cancelledText(label, lift.from, total));
      return;
    }
    // The card's bar reads in the entry's direction, so forward is left there.
    const [forward, back] = text.dir === 'rtl' ? ['ArrowLeft', 'ArrowRight'] : ['ArrowRight', 'ArrowLeft'];
    const step = e.key === 'ArrowDown' || e.key === forward ? 1 : e.key === 'ArrowUp' || e.key === back ? -1 : 0;
    if (step === 0) return;
    e.preventDefault();
    const to = lift.at + step;
    if (to < 0 || to >= total) return;
    setLift({ ...lift, at: to });
    announce(`${label} ${movedText(to, total)}`);
  }

  // Where a keyboard lift would drop: a line before or after the section it would pass.
  function liftEdge(index: number): 'before' | 'after' | null {
    if (!lift || lift.at === lift.from || index !== lift.at) return null;
    return lift.at < lift.from ? 'before' : 'after';
  }

  function dropAt(slot: number) {
    const from = dragFrom.current;
    dragFrom.current = null;
    setDrag(null);
    if (from === null) return;
    const to = slot > from ? slot - 1 : slot;
    if (to !== from) move(from, to, `${labelOf(from)} ${movedText(to, total)}`);
  }

  function remove(pos: number) {
    if (!mayEdit()) return;
    const node = editor.state.doc.nodeAt(pos);
    if (!node || !isObject(node.attrs.block)) return;
    const block = node.attrs.block;
    const index = topIndex(editor.state.doc, pos);
    const ordinal = sectionsIn(editor.state.doc).findIndex((s) => s.pos === pos);
    const label = sectionType(block._type)?.label ?? 'Section';
    editor.view.dispatch(removeSection(editor.state, pos));
    const left = sectionsIn(editor.state.doc).length;
    setFocusAt(left === 0 ? 'add' : Math.min(ordinal, left - 1));
    announce(`${label} section deleted.`);
    const toastId = `section-deleted-${typeof block._key === 'string' ? block._key : index}`;
    if (openToast.current !== toastId) closeUndo();
    openToast.current = toastId;
    const forget = () => {
      if (openToast.current === toastId) openToast.current = null;
    };
    showToast(
      `${label} section deleted.`,
      {
        label: 'Undo',
        onClick: () => {
          forget();
          if (!mayEdit()) return;
          const tr = restoreDeleted(editor.state, block, index);
          if (!tr) return;
          editor.view.dispatch(tr);
          const at = positionOf(editor.state.doc, index);
          setFocusAt(sectionsIn(editor.state.doc).findIndex((s) => s.pos === at));
          announce(`${label} section restored.`);
        },
      },
      { id: toastId, onClose: forget },
    );
  }

  return (
    <>
      <p id={instructions} hidden>
        Press Space to lift the section, the arrow keys to move it and Space to drop it. Escape puts it back.
      </p>
      <div className="visually-hidden" aria-live="assertive">
        {announcement}
      </div>
      {placed.map(({ host, index, section }) =>
        section
          ? createPortal(
              <SectionCard
                block={section.block}
                index={index}
                total={total}
                editable={editable}
                thumb={thumbSrc(drawn, section.block)}
                onThumbVisible={onThumbVisible}
                lifted={lift?.from === index}
                dropEdge={
                  liftEdge(index) ?? (drag && drag.slot === index ? 'before' : drag && drag.slot === index + 1 && index === total - 1 ? 'after' : null)
                }
                instructionsId={instructions}
                onChange={(next) => {
                  const pos = host.getPos();
                  if (pos !== undefined && mayEdit()) editor.view.dispatch(updateSection(editor.state, pos, next));
                }}
                onAnchorTaken={(id) => {
                  const pos = host.getPos();
                  return anchorsIn(editor.state.doc, pos).has(id);
                }}
                onHandleKey={(e) => handleKey(index, e)}
                onHandleBlur={() => {
                  if (!lift || moving.current) return;
                  setLift(null);
                  announce(cancelledText(labelOf(lift.from), lift.from, total));
                }}
                onMove={(step) => move(index, index + step, `${labelOf(index)} ${movedText(index + step, total)}`)}
                onDuplicate={() => duplicate(index, host.getPos())}
                onDelete={() => askDelete(index, section.block, host.getPos())}
                onDragStart={(e) => {
                  e.dataTransfer.effectAllowed = 'move';
                  e.dataTransfer.setData('application/x-sill-section', String(index));
                  dragFrom.current = index;
                  setDrag({ from: index, slot: null });
                }}
                onDragEnd={() => {
                  dragFrom.current = null;
                  setDrag(null);
                }}
                onDragOver={(e) => {
                  const from = dragFrom.current;
                  if (from === null) return;
                  e.preventDefault();
                  e.dataTransfer.dropEffect = 'move';
                  const box = e.currentTarget.getBoundingClientRect();
                  const slot = e.clientY < box.top + box.height / 2 ? index : index + 1;
                  if (slot !== drag?.slot) setDrag({ from, slot });
                }}
                onDrop={(e) => {
                  if (dragFrom.current === null) return;
                  e.preventDefault();
                  const box = e.currentTarget.getBoundingClientRect();
                  dropAt(e.clientY < box.top + box.height / 2 ? index : index + 1);
                }}
              />,
              host.dom,
              String(host.id),
            )
          : null,
      )}
      <Dialog
        open={editable && confirming !== null}
        onOpenChange={(open) => {
          if (!open) setConfirming(null);
        }}
        size="sm"
        title={confirming ? `Delete this ${confirming.label} section?` : 'Delete this section?'}
        description="The section and everything in it leave the page. You can undo this right after."
        // After a delete the layer moves focus itself; Keep it returns it to where it was.
        finalFocus={() => {
          const keep = !deleted.current;
          deleted.current = false;
          return keep;
        }}
        footer={
          <>
            <Button onClick={() => setConfirming(null)}>Keep it</Button>
            <Button
              variant="danger"
              onClick={() => {
                const block = confirming?.block;
                setConfirming(null);
                const pos = block === undefined ? null : positionOfSection(editor.state.doc, block);
                if (pos === null || !mayEdit()) return;
                deleted.current = true;
                remove(pos);
              }}
            >
              Delete section
            </Button>
          </>
        }
        role="alertdialog"
      />
    </>
  );
}

// The document position of the top-level block at index.
function positionOf(doc: ProseMirrorNode, index: number): number {
  let pos = 0;
  for (let i = 0; i < Math.min(index, doc.childCount); i++) pos += doc.child(i).nodeSize;
  return pos;
}

function HeadButton({ icon: Icon, label, onClick, disabled, ...rest }: { icon: LucideIcon; label: string; onClick: () => void; disabled?: boolean; 'aria-expanded'?: boolean; 'aria-controls'?: string }) {
  return (
    <IconButton label={label} onClick={onClick} disabled={disabled} {...rest}>
      <Icon size={16} aria-hidden />
    </IconButton>
  );
}

export function SectionCard({
  block,
  index,
  total,
  editable,
  thumb = null,
  onThumbVisible,
  lifted,
  dropEdge,
  instructionsId,
  onChange,
  onAnchorTaken,
  onHandleKey,
  onHandleBlur,
  onMove,
  onDuplicate,
  onDelete,
  onDragStart,
  onDragEnd,
  onDragOver,
  onDrop,
}: {
  block: Json;
  index: number;
  total: number;
  editable: boolean;
  // The theme's drawing of this section, shown while the card is collapsed. version changes when the drawing does.
  thumb?: { src: string; version: string } | null;
  onThumbVisible?: (() => void) | undefined;
  lifted: boolean;
  dropEdge: 'before' | 'after' | null;
  instructionsId: string;
  onChange: (next: Json) => void;
  onAnchorTaken: (id: string) => boolean;
  onHandleKey: (e: KeyboardEvent<HTMLButtonElement>) => void;
  onHandleBlur: () => void;
  onMove: (step: number) => void;
  onDuplicate: () => void;
  onDelete: () => void;
  onDragStart: (e: DragEvent<HTMLButtonElement>) => void;
  onDragEnd: () => void;
  onDragOver: (e: DragEvent<HTMLDivElement>) => void;
  onDrop: (e: DragEvent<HTMLDivElement>) => void;
}) {
  const text = useEntryText();
  const [settingsOpen, setSettingsOpen] = useState(false);
  const id = useId();
  const type = sectionType(block._type);
  const label = type?.label ?? 'Section';
  const settings = settingsOf(block);
  const hidden = settings.hidden === true;
  // Collapse is the editor's own view; a reader who cannot expand sees everything.
  const collapsed = editable && block.collapsed === true;
  // A field set to undefined leaves the stored section, as a removed photo must.
  const set = (patch: Json) => {
    const next: Json = { ...block, ...patch };
    for (const [key, value] of Object.entries(patch)) if (value === undefined) delete next[key];
    onChange(next);
  };
  const setSetting = (key: string, value: unknown) => {
    const next: Json = { ...settings, [key]: value };
    if (value === undefined) delete next[key];
    set({ settings: next });
  };
  // The anchor field's text. It follows the stored anchor whenever that changes
  // (undo, another tab's save); while it is invalid the stored one stays.
  const stored = str(settings.anchorId);
  const [anchor, setAnchor] = useState(stored);
  const [seen, setSeen] = useState(stored);
  if (stored !== seen) {
    setSeen(stored);
    setAnchor(stored);
  }
  const anchorError =
    anchor === '' || validAnchor(anchor)
      ? anchor !== stored && onAnchorTaken(anchor)
        ? 'Another section uses this anchor id.'
        : undefined
      : 'Start with a letter; use letters, digits, - or _ (at most 64).';
  const settingsRef = useRef<HTMLElement>(null);
  const toggleCollapsed = () => {
    const next: Json = { ...block, collapsed: true };
    if (collapsed) delete next.collapsed;
    onChange(next);
  };

  return (
    <div
      role="group"
      aria-labelledby={`${id}-title`}
      className="sec-card"
      {...ADMIN_TEXT}
      data-lifted={lifted || undefined}
      data-hidden={hidden || undefined}
      data-collapsed={(collapsed && !settingsOpen) || undefined}
      data-drop={dropEdge ?? undefined}
      onDragOver={editable ? onDragOver : undefined}
      onDrop={editable ? onDrop : undefined}
    >
      <div className="sec-bar" dir={text.dir}>
        {editable && (
          <button
            type="button"
            className="sec-handle"
            draggable
            aria-label={`Move ${label} section, position ${index + 1} of ${total}`}
            aria-describedby={instructionsId}
            aria-pressed={lifted}
            onKeyDown={onHandleKey}
            onBlur={onHandleBlur}
            onDragStart={onDragStart}
            onDragEnd={onDragEnd}
          >
            <GripVertical size={16} aria-hidden />
          </button>
        )}
        {collapsed && thumb && <SampleFrame key={thumb.version} src={thumb.src} title={`${label} section`} className="sec-card-thumb" onVisible={onThumbVisible} />}
        <span id={`${id}-title`} className="sec-type" tabIndex={editable ? undefined : -1}>
          {label}
          <span className="visually-hidden"> section</span>
        </span>
        {hidden && (
          <Badge tone="warn" icon={<EyeOff size={12} aria-hidden />}>
            Hidden on site
          </Badge>
        )}
        {collapsed && <span className="sec-summary" {...text}>{sectionSummary(block).slice(label.length + 2)}</span>}
        {editable && (
          <div className="sec-actions">
            <HeadButton icon={ArrowUp} label={`Move ${label} up`} onClick={() => onMove(-1)} disabled={index === 0} />
            <HeadButton icon={ArrowDown} label={`Move ${label} down`} onClick={() => onMove(1)} disabled={index === total - 1} />
            <HeadButton icon={Copy} label={`Duplicate ${label}`} onClick={onDuplicate} />
            <HeadButton
              icon={collapsed ? ChevronRight : ChevronDown}
              label={collapsed ? `Expand ${label}` : `Collapse ${label}`}
              aria-expanded={!collapsed}
              aria-controls={`${id}-body`}
              onClick={toggleCollapsed}
            />
            <HeadButton
              icon={Settings2}
              label={`${label} settings`}
              aria-expanded={settingsOpen}
              aria-controls={`${id}-settings`}
              onClick={() => {
                if (!settingsOpen) setAnchor(stored);
                setSettingsOpen(!settingsOpen);
              }}
            />
            <HeadButton icon={Trash2} label={`Delete ${label}`} onClick={onDelete} />
          </div>
        )}
      </div>
      <div className="sec-main">
        <div id={`${id}-body`} className="sec-body" hidden={collapsed}>
          {!collapsed && (
            <>
              <TextField
                label="Label"
                field="label"
                value={block.label}
                editable={editable}
                max={MAX_SECTION_LABEL}
                maxCountsTrimmed
                description="A short line shown above the heading, such as “How it works”."
                onChange={(v) => set({ label: v === '' ? undefined : v })}
              />
              <SectionFields block={block} editable={editable} set={set} />
            </>
          )}
        </div>
        {editable && settingsOpen && (
          <aside ref={settingsRef} id={`${id}-settings`} className="sec-settings" aria-label={`${label} settings`}>
            <SettingsFields
              type={str(block._type)}
              settings={settings}
              setSetting={setSetting}
              anchor={anchor}
              anchorError={anchorError}
              onAnchor={(next) => {
                setAnchor(next);
                if (next === '') setSetting('anchorId', undefined);
                else if (validAnchor(next) && !onAnchorTaken(next)) setSetting('anchorId', next);
              }}
            />
            <Button
              size="sm"
              onClick={() => {
                // An anchor the page cannot store stays on screen until it is fixed.
                if (anchorError) {
                  settingsRef.current?.querySelector<HTMLElement>('[aria-invalid="true"]')?.focus();
                  return;
                }
                // A draft refused earlier (its id was taken then) may be free
                // now: what the field shows is what the section keeps.
                if (anchor !== stored) setSetting('anchorId', anchor === '' ? undefined : anchor);
                settingsRef.current?.closest('.sec-card')?.querySelector<HTMLElement>(`[aria-controls="${id}-settings"]`)?.focus();
                setSettingsOpen(false);
              }}
            >
              Done
            </Button>
          </aside>
        )}
      </div>
    </div>
  );
}

const choices = (values: readonly string[], labels: Record<string, string>) => values.map((v) => ({ value: v, label: labels[v] ?? v }));

// The theme's looks for this section type. The list is read only once the
// settings open, so a body full of sections costs one request.
export function StyleSelect({ type, value, onChange }: { type: string; value: string; onChange: (style: string | undefined) => void }) {
  const styles = useQuery(sectionStylesQuery);
  const options = styleOptions(type, value, styles.data);
  const chosen = options.find((o) => o.value === (value || DEFAULT_STYLE));
  const description = styles.isError
    ? 'The site’s styles could not be loaded.'
    : styles.data && options.length === 1
      ? 'The site’s theme offers no other styles for this section.'
      : chosen?.description || undefined;
  return (
    <Select
      label="Style"
      value={value || DEFAULT_STYLE}
      options={options.map(({ value: v, label }) => ({ value: v, label }))}
      description={description}
      onValueChange={(v) => onChange(v === DEFAULT_STYLE ? undefined : v)}
    />
  );
}

function SettingsFields({
  type,
  settings,
  setSetting,
  anchor,
  anchorError,
  onAnchor,
}: {
  type: string;
  settings: Json;
  setSetting: (key: string, value: unknown) => void;
  anchor: string;
  anchorError: string | undefined;
  onAnchor: (next: string) => void;
}) {
  return (
    <>
      <StyleSelect type={type} value={str(settings.style)} onChange={(style) => setSetting('style', style)} />
      <Select
        label="Background"
        value={str(settings.background) || 'default'}
        options={choices(['default', 'muted', 'accent', 'dark'], { default: 'Default', muted: 'Muted', accent: 'Accent', dark: 'Dark' })}
        onValueChange={(v) => setSetting('background', v === 'default' ? undefined : v)}
      />
      <Select
        label="Spacing"
        value={str(settings.spacing) || 'medium'}
        options={choices(['none', 'small', 'medium', 'large'], { none: 'None', small: 'Small', medium: 'Medium', large: 'Large' })}
        onValueChange={(v) => setSetting('spacing', v === 'medium' ? undefined : v)}
      />
      <Select
        label="Width"
        value={str(settings.width) || 'normal'}
        options={choices(['narrow', 'normal', 'wide', 'full'], { narrow: 'Narrow', normal: 'Normal', wide: 'Wide', full: 'Full width' })}
        onValueChange={(v) => setSetting('width', v === 'normal' ? undefined : v)}
      />
      <Field label="Anchor id" description="Links to #id jump to this section." error={anchorError}>
        <Input dir="ltr" value={anchor} onChange={(e) => onAnchor(e.target.value.trim())} />
      </Field>
      <Switch checked={settings.hidden === true} onCheckedChange={(on) => setSetting('hidden', on ? true : undefined)}>
        Hide on site
      </Switch>
    </>
  );
}

type Patch = (patch: Json) => void;

function TextField({
  label,
  value,
  onChange,
  editable,
  long,
  required,
  max,
  maxCountsTrimmed,
  description,
  field,
  code,
  problem,
}: {
  label: string;
  value: unknown;
  onChange: (v: string) => void;
  editable: boolean;
  long?: boolean;
  required?: boolean;
  max?: number;
  maxCountsTrimmed?: boolean;
  description?: string;
  // The section field's path, which a click on the live preview focuses.
  field?: string;
  // An address or a command: left to right in every language.
  code?: boolean;
  // What else is wrong with the value, shown when it is not missing or too long.
  problem?: string | undefined;
}) {
  const entryText = useEntryText();
  const direction = code ? ({ dir: 'ltr' } as const) : entryText;
  const text = str(value);
  const counted = maxCountsTrimmed ? trimSpace(text) : text;
  const tooLong = max !== undefined && editable && [...counted].length > max;
  const error = required && editable && text.trim() === '' ? `${label} is required.` : tooLong ? `${label} must be at most ${max} characters.` : problem;
  return (
    <Field label={label} description={description} error={error}>
      {long ? (
        <Textarea {...direction} rows={2} value={text} readOnly={!editable} data-field={field} onChange={(e) => onChange(e.target.value)} />
      ) : (
        <Input {...direction} value={text} readOnly={!editable} data-field={field} onChange={(e) => onChange(e.target.value)} />
      )}
    </Field>
  );
}

// Where a button, card or logo leads: any address a link in a text can have.
function AddressField({
  label,
  value,
  onChange,
  editable,
  required = false,
}: {
  label: string;
  value: unknown;
  onChange: (v: string) => void;
  editable: boolean;
  required?: boolean;
}) {
  const href = str(value);
  const refused = editable && href !== '' && linkHref(href) !== href;
  return (
    <TextField code label={label} required={required} value={href} editable={editable} problem={refused ? LINK_RULE : undefined} onChange={(v) => onChange(phoneWithoutSpaces(v))} />
  );
}

function SectionFields({ block, editable, set }: { block: Json; editable: boolean; set: Patch }) {
  const entryText = useEntryText();
  const text = (key: string, label: string, opts: { long?: boolean; required?: boolean } = {}) => (
    <TextField label={label} field={key} value={block[key]} editable={editable} onChange={(v) => set({ [key]: v })} {...opts} />
  );
  const buttonList = (
    <ItemList
      label="Buttons"
      noun="button"
      items={objects(block.buttons)}
      max={2}
      editable={editable}
      onChange={(buttons) => set({ buttons })}
      create={() => ({ text: 'Learn more', href: '/' })}
      render={(b, update, i) => <ButtonFields field={`buttons.${i}`} value={b} editable={editable} onChange={update} />}
    />
  );
  switch (block._type) {
    case 'sectionHero':
      return (
        <>
          {text('heading', 'Heading', { required: true })}
          {text('subheading', 'Subheading', { long: true })}
          <ImageField label="Image" field="image" value={block.image} editable={editable} onChange={(image) => set({ image })} />
          {buttonList}
          {editable && (
            <Select
              label="Alignment"
              value={str(block.alignment) || 'left'}
              options={choices(['left', 'center', 'right'], { left: 'Left', center: 'Centre', right: 'Right' })}
              onValueChange={(alignment) => set({ alignment })}
            />
          )}
        </>
      );
    case 'sectionColumns': {
      const columns = objects(block.columns);
      return (
        <>
          {editable && (
            <ColumnCount columns={columns} onChange={(next) => set({ columns: next })} />
          )}
          {/* The columns run as the page shows them; each one goes back to the admin's direction. */}
          <div className="sec-columns" data-count={columns.length} dir={entryText.dir}>
            {columns.map((c, i) => (
              <BlocksField
                key={i}
                label={`Column ${i + 1}`}
                field={`columns.${i}`}
                blocks={list(c.blocks)}
                editable={editable}
                onChange={(blocks) => set({ columns: columns.map((col, j) => (j === i ? { ...col, blocks } : col)) })}
              />
            ))}
          </div>
        </>
      );
    }
    case 'sectionCards':
      return (
        <>
          {text('heading', 'Heading')}
          {text('intro', 'Intro', { long: true })}
          <ItemList
            label="Cards"
            noun="card"
            items={objects(block.cards)}
            min={2}
            max={6}
            editable={editable}
            onChange={(cards) => set({ cards })}
            create={() => ({ title: 'New card', text: '' })}
            render={(c, update, i) => (
              <>
                <TextField label="Title" field={`cards.${i}.title`} required value={c.title} editable={editable} onChange={(title) => update({ ...c, title })} />
                <TextField label="Text" field={`cards.${i}.text`} long value={c.text} editable={editable} onChange={(t) => update({ ...c, text: t })} />
                <ImageField label="Image" field={`cards.${i}.image`} value={c.image} editable={editable} onChange={(image) => update(withOptional(c, 'image', image))} />
                <AddressField label="Link" value={c.href} editable={editable} onChange={(href) => update(withOptional(c, 'href', href || undefined))} />
                <TextField
                  label="Link label"
                  field={`cards.${i}.linkLabel`}
                  value={c.linkLabel}
                  editable={editable}
                  max={MAX_LINK_LABEL}
                  maxCountsTrimmed
                  description="The words of the link. Without one, the title is the link."
                  onChange={(linkLabel) => update(withOptional(c, 'linkLabel', linkLabel || undefined))}
                />
                <BadgeField field={`cards.${i}.badge`} item={c} editable={editable} onChange={update} />
              </>
            )}
          />
          {buttonList}
        </>
      );
    case 'sectionCta': {
      const button = isObject(block.button) ? block.button : {};
      return (
        <>
          {text('heading', 'Heading', { required: true })}
          {text('text', 'Text', { long: true })}
          <ButtonFields field="button" value={button} editable={editable} onChange={(next) => set({ button: next })} />
          {editable && (
            <Select
              label="CTA appearance"
              value={str(block.style) || 'default'}
              options={choices(['default', 'accent'], { default: 'Default', accent: 'Accent' })}
              onValueChange={(style) => set({ style })}
            />
          )}
        </>
      );
    }
    case 'sectionFaq':
      return (
        <>
          {text('heading', 'Heading')}
          {text('intro', 'Intro', { long: true })}
          <ItemList
            label="Questions"
            noun="question"
            items={objects(block.items)}
            min={1}
            max={100}
            editable={editable}
            onChange={(items) => set({ items })}
            create={() => ({ question: 'New question?', answer: [] })}
            render={(item, update, i) => (
              <>
                <TextField label="Question" field={`items.${i}.question`} required value={item.question} editable={editable} onChange={(question) => update({ ...item, question })} />
                <BadgeField field={`items.${i}.badge`} item={item} editable={editable} onChange={update} />
                <BlocksField label="Answer" field={`items.${i}.answer`} textOnly blocks={list(item.answer)} editable={editable} onChange={(answer) => update({ ...item, answer })} />
              </>
            )}
          />
          {buttonList}
        </>
      );
    case 'sectionQuote':
      return (
        <>
          {text('quote', 'Quote', { long: true, required: true })}
          {text('name', 'Name')}
          {text('role', 'Role')}
          <ImageField label="Photo" field="photo" value={block.photo} editable={editable} onChange={(photo) => set({ photo })} />
        </>
      );
    case 'sectionLogos':
      return (
        <>
          {text('heading', 'Heading')}
          <ItemList
            label="Logos"
            noun="logo"
            items={objects(block.logos)}
            min={1}
            max={100}
            editable={editable}
            onChange={(logos) => set({ logos })}
            render={(logo, update, i) => (
              <>
                <ImageField label="Logo" field={`logos.${i}`} required value={logo} editable={editable} onChange={(img) => img && update({ ...img, ...(logo.href !== undefined && { href: logo.href }) })} />
                <AddressField label="Link" value={logo.href} editable={editable} onChange={(href) => update(withOptional(logo, 'href', href || undefined))} />
              </>
            )}
            pick
          />
        </>
      );
    case 'sectionInstall':
      return (
        <>
          {text('heading', 'Heading')}
          {text('intro', 'Intro', { long: true })}
          <ItemList
            label="Commands"
            noun="command"
            items={objects(block.commands)}
            min={1}
            max={5}
            editable={editable}
            onChange={(commands) => set({ commands })}
            create={() => ({ label: '', command: '' })}
            render={(c, update) => (
              <>
                <TextField label="Label" value={c.label} editable={editable} onChange={(label) => update({ ...c, label })} />
                <TextField code label="Command" required max={300} value={c.command} editable={editable} onChange={(command) => update({ ...c, command })} />
              </>
            )}
          />
        </>
      );
    case 'sectionComparison':
      return (
        <>
          {text('heading', 'Heading', { required: true })}
          {text('intro', 'Intro', { long: true })}
          <ComparisonFields block={block} editable={editable} set={set} />
        </>
      );
    default:
      return null;
  }
}

function ColumnCount({ columns, onChange }: { columns: Json[]; onChange: (columns: Json[]) => void }) {
  const [confirming, setConfirming] = useState(false);
  return (
    <>
      <Select
        label="Columns"
        value={String(columns.length)}
        options={[
          { value: '2', label: '2 columns' },
          { value: '3', label: '3 columns' },
        ]}
        onValueChange={(n) => {
          const count = Number(n);
          if (sectionHasContent({ _type: 'sectionColumns', columns: columns.slice(count) })) {
            setConfirming(true);
            return;
          }
          const next = columns.slice(0, count);
          while (next.length < count) next.push({ blocks: [] });
          onChange(next);
        }}
      />
      <Dialog
        open={confirming}
        onOpenChange={setConfirming}
        size="sm"
        title="Remove column 3?"
        description="The column and everything in it leave the page. You can undo this right after."
        footer={
          <>
            <Button onClick={() => setConfirming(false)}>Keep it</Button>
            <Button
              variant="danger"
              onClick={() => {
                setConfirming(false);
                onChange(columns.slice(0, 2));
              }}
            >
              Remove column
            </Button>
          </>
        }
        role="alertdialog"
      />
    </>
  );
}

function BadgeField({ field, item, editable, onChange }: { field: string; item: Json; editable: boolean; onChange: (next: Json) => void }) {
  return (
    <TextField
      label="Badge"
      field={field}
      value={item.badge}
      editable={editable}
      max={MAX_BADGE}
      maxCountsTrimmed
      description="A short word, such as “New” or “Coming soon”."
      onChange={(badge) => onChange(withOptional(item, 'badge', badge || undefined))}
    />
  );
}

const COMPARISON_VALUES = [
  { value: 'yes', label: 'Yes' },
  { value: 'no', label: 'No' },
  { value: 'partial', label: 'Partial' },
  { value: 'text', label: 'Text' },
];

function ComparisonFields({ block, editable, set }: { block: Json; editable: boolean; set: Patch }) {
  const columns = objects(block.columns);
  const rows = objects(block.rows);
  const newCell = (): Json => ({ value: 'no' });
  const setColumns = (next: Json[]) => set({ columns: next, rows: rowsForColumns(columns, next, rows) });
  return (
    <>
      <ItemList
        label="Columns"
        noun="column"
        items={columns}
        min={2}
        max={6}
        editable={editable}
        onChange={setColumns}
        create={() => ({ heading: 'New column' })}
        render={(c, update, i) => (
          <>
            <TextField label="Column heading" field={`columns.${i}.heading`} required value={c.heading} editable={editable} onChange={(heading) => update({ ...c, heading })} />
            <Switch
              checked={c.highlighted === true}
              disabled={!editable}
              onCheckedChange={(on) => {
                const next = columns.map((col) => withOptional(col, 'highlighted', undefined));
                const at = columns.indexOf(c);
                next[at] = withOptional({ ...c }, 'highlighted', on ? true : undefined);
                set({ columns: next });
              }}
            >
              Highlighted
            </Switch>
          </>
        )}
      />
      <ItemList
        label="Rows"
        noun="row"
        items={rows}
        max={40}
        editable={editable}
        onChange={(next) => set({ rows: next })}
        create={() => ({ label: 'New feature', cells: columns.map(newCell) })}
        render={(r, update, row) => {
          const cells = objects(r.cells);
          const setCell = (i: number, cell: Json) => update({ ...r, cells: columns.map((_, j) => (j === i ? cell : (cells[j] ?? newCell()))) });
          return (
            <>
              <TextField label="Feature" field={`rows.${row}.label`} required value={r.label} editable={editable} onChange={(label) => update({ ...r, label })} />
              <div className="sec-cells">
                {columns.map((col, i) => {
                  const cell = cells[i] ?? newCell();
                  const value = str(cell.value) || 'no';
                  const name = str(col.heading) || `Column ${i + 1}`;
                  return (
                    <div key={i} className="sec-cell">
                      <Select
                        label={name}
                        value={value}
                        disabled={!editable}
                        options={COMPARISON_VALUES}
                        onValueChange={(v) => setCell(i, v === 'text' ? { value: v, text: str(cell.text) } : { value: v })}
                      />
                      {value === 'text' && <CellText label={`${name} text`} field={`rows.${row}.cells.${i}.text`} value={cell.text} editable={editable} onChange={(t) => setCell(i, { value: 'text', text: t })} />}
                    </div>
                  );
                })}
              </div>
              <TextField label="Note" field={`rows.${row}.note`} value={r.note} editable={editable} onChange={(note) => update(withOptional(r, 'note', note || undefined))} />
            </>
          );
        }}
      />
    </>
  );
}

function CellText({ label, field, value, editable, onChange }: { label: string; field: string; value: unknown; editable: boolean; onChange: (v: string) => void }) {
  const text = str(value);
  const length = [...text].length;
  const direction = useEntryText();
  const error = !editable ? undefined : text.trim() === '' ? `${label} is required.` : length > MAX_CELL_TEXT ? `At most ${MAX_CELL_TEXT} characters (${length} now).` : undefined;
  return (
    <Field label={label} error={error}>
      <Input {...direction} value={text} readOnly={!editable} data-field={field} onChange={(e) => onChange(e.target.value)} />
    </Field>
  );
}

function withOptional(obj: Json, key: string, value: unknown): Json {
  const next: Json = { ...obj, [key]: value };
  if (value === undefined) delete next[key];
  return next;
}

function ButtonFields({ field, value, editable, onChange }: { field: string; value: Json; editable: boolean; onChange: (next: Json) => void }) {
  return (
    <div className="sec-pair">
      <TextField label="Button text" field={`${field}.text`} required value={value.text} editable={editable} onChange={(t) => onChange({ ...value, text: t })} />
      <AddressField label="Button link" required value={value.href} editable={editable} onChange={(href) => onChange({ ...value, href })} />
    </div>
  );
}

// Cards, FAQ questions, hero buttons, logos and commands: each row moves up or down and
// is removed with its own buttons, inside the limits the API sets.
function ItemList({
  label,
  noun,
  items,
  min = 0,
  max,
  editable,
  onChange,
  create,
  render,
  pick = false,
}: {
  label: string;
  noun: string;
  items: Json[];
  min?: number;
  max: number;
  editable: boolean;
  onChange: (items: Json[]) => void;
  create?: () => Json;
  render: (item: Json, update: (next: Json) => void, index: number) => ReactNode;
  pick?: boolean;
}) {
  const [picking, setPicking] = useState(false);
  const listRef = useRef<HTMLOListElement>(null);
  const focusRow = (i: number) => requestAnimationFrame(() => listRef.current?.querySelectorAll<HTMLElement>(':scope > li')[i]?.querySelector<HTMLElement>('input, textarea, button')?.focus());
  const swap = (i: number, j: number) => {
    const next = [...items];
    const a = next[i];
    const b = next[j];
    if (!a || !b) return;
    next[i] = b;
    next[j] = a;
    onChange(next);
    focusRow(j);
  };
  return (
    <fieldset className="sec-list">
      <legend className="ui-label">{label}</legend>
      <ol ref={listRef}>
        {items.map((item, i) => (
          <li key={i} className="sec-item">
            <div className="sec-item-fields">{render(item, (next) => onChange(items.map((it, j) => (j === i ? next : it))), i)}</div>
            {editable && (
              <div className="sec-item-actions">
                <HeadButton icon={ArrowUp} label={`Move ${noun} ${i + 1} up`} disabled={i === 0} onClick={() => swap(i, i - 1)} />
                <HeadButton icon={ArrowDown} label={`Move ${noun} ${i + 1} down`} disabled={i === items.length - 1} onClick={() => swap(i, i + 1)} />
                <HeadButton
                  icon={Trash2}
                  label={`Remove ${noun} ${i + 1}`}
                  disabled={items.length <= min}
                  onClick={() => {
                    onChange(items.filter((_, j) => j !== i));
                    focusRow(Math.max(0, i - 1));
                  }}
                />
              </div>
            )}
          </li>
        ))}
      </ol>
      {editable && items.length < max && (
        <Button
          size="sm"
          onClick={() => {
            if (pick) setPicking(true);
            else if (create) {
              onChange([...items, create()]);
              focusRow(items.length);
            }
          }}
        >
          <Plus size={14} aria-hidden /> Add {noun}
        </Button>
      )}
      {items.length < min && <p className="ed-muted">Add at least {min === 1 ? `one ${noun}` : `${min} ${noun}s`} before saving.</p>}
      {pick && picking && (
        <MediaPicker
          open={picking}
          onOpenChange={setPicking}
          title={`Choose a ${noun}`}
          onPick={(m) => {
            setPicking(false);
            onChange([...items, mediaImage(m)]);
          }}
        />
      )}
    </fieldset>
  );
}

function mediaImage(m: { url: string; alt: string; width: number | null; height: number | null }): Json {
  const src = new URL(m.url, window.location.origin).pathname;
  return { src, alt: m.alt, width: m.width ?? 1, height: m.height ?? 1 };
}

function ImageField({ label, field, value, editable, onChange, required = false }: { label: string; field: string; value: unknown; editable: boolean; onChange: (image: Json | undefined) => void; required?: boolean }) {
  const [picking, setPicking] = useState(false);
  const image = isObject(value) ? value : null;
  return (
    <div className="sec-image">
      <span className="ui-label">{label}</span>
      {image ? (
        <div className="sec-image-row">
          <img src={str(image.src)} alt="" className="sec-thumb" />
          <TextField label="Alternative text" field={`${field}.alt`} value={image.alt} editable={editable} onChange={(alt) => onChange({ ...image, alt })} />
        </div>
      ) : (
        <p className="ed-muted">No image.</p>
      )}
      {editable && (
        <div className="sec-image-actions">
          <Button size="sm" onClick={() => setPicking(true)}>
            {image ? `Replace ${label.toLowerCase()}` : `Choose ${label.toLowerCase()}`}
          </Button>
          {image && !required && (
            <Button size="sm" variant="ghost" onClick={() => onChange(undefined)}>
              Remove {label.toLowerCase()}
            </Button>
          )}
        </div>
      )}
      {editable && picking && (
        <MediaPicker
          open={picking}
          onOpenChange={setPicking}
          title={`Choose ${label.toLowerCase()}`}
          onPick={(m) => {
            setPicking(false);
            onChange(mediaImage(m));
          }}
        />
      )}
    </div>
  );
}

function toPM(j: JSONContent): PMNode {
  return {
    type: j.type ?? 'text',
    ...(j.attrs && { attrs: j.attrs }),
    ...(j.content && { content: j.content.map(toPM) }),
    ...(j.marks && { marks: j.marks.map((m) => ({ type: m.type, ...(m.attrs && { attrs: m.attrs }) })) }),
    ...(j.text !== undefined && { text: j.text }),
  };
}

// A small editor of its own over the same block schema as the body. It keeps
// the text it last sent, so an outside change (undo in the body) replaces its
// content while its own typing does not. textOnly is for an FAQ answer, where
// the API takes no other block.
function BlocksField({
  label,
  field,
  blocks,
  editable,
  onChange,
  textOnly = false,
}: {
  label: string;
  field?: string;
  blocks: unknown[];
  editable: boolean;
  onChange: (blocks: PTObject[]) => void;
  textOnly?: boolean;
}) {
  const id = useId();
  const sent = useRef(JSON.stringify(toEditor(blocks)));
  const insert = useBlockInsert();
  const text = useEntryText();
  const editor = useEditor({
    extensions: ptExtensions(),
    content: toEditor(blocks),
    editable,
    editorProps: {
      attributes: {
        'aria-labelledby': `${id}-label`,
        ...(!textOnly && { 'aria-describedby': `${id}-hint` }),
        'aria-multiline': 'true',
        role: 'textbox',
        class: 'pt-editor sec-blocks-editor',
        ...(text.lang && { lang: text.lang }),
        ...(text.dir && { dir: text.dir }),
      },
      handleKeyDown: (_view, event) => insert.handleKey(event),
      handleDOMEvents: { keydown: (_view, event) => escapeUnused(event, insert.slash !== null) },
    },
    onUpdate: ({ editor: e }) => {
      const next = fromEditor(toPM(e.getJSON()));
      sent.current = JSON.stringify(toEditor(next));
      onChange(next);
      if (!textOnly) insert.update(e);
    },
    onSelectionUpdate: ({ editor: e }) => {
      if (!textOnly) insert.update(e);
    },
    onBlur: insert.closeSlash,
  });
  const current = useEditorState({ editor, selector: ({ editor: e }) => (e ? activeBlockType(e)?.id : undefined) });
  const onImage = useEditorState({ editor, selector: ({ editor: e }) => e?.isActive(NODE.image) ?? false });
  const itemKind = useEditorState({ editor, selector: ({ editor: e }) => (e ? activeItemKind(e) : null) });
  useEffect(() => {
    if (!editor || editor.isDestroyed) return;
    const content = toEditor(blocks);
    const now = JSON.stringify(content);
    if (now === sent.current) return;
    sent.current = now;
    editor.commands.setContent(content, { emitUpdate: false });
  }, [editor, blocks]);
  useEffect(() => {
    if (editor && editor.isEditable !== editable) editor.setEditable(editable, false);
  }, [editor, editable]);
  return (
    <div className="sec-blocks" data-field={field} {...ADMIN_TEXT}>
      <span id={`${id}-label`} className="ui-label">
        {label}
      </span>
      {editable && editor && !textOnly && <BlockTypeSelect editor={editor} insert={insert} label={`${label} block type`} current={current} />}
      {editable && editor && !textOnly && itemKind !== null && (
        <Select
          label={`${label} item kind`}
          hideLabel
          value={itemKind}
          options={itemKindChoices(itemKind)}
          onValueChange={(v) => applyItemKind(editor, v)}
        />
      )}
      {editable && editor && !textOnly && onImage && (
        <Button size="sm" aria-label={`Edit image, ${label}`} aria-haspopup="dialog" onClick={() => insert.editImage(editor)}>
          Edit image
        </Button>
      )}
      <EditorContent editor={editor} />
      {editable && editor && !textOnly && (
        <>
          <p id={`${id}-hint`} hidden>
            Type / at the start of an empty block for block types.
          </p>
          <BlockInsertMenus editor={editor} insert={insert} />
        </>
      )}
    </div>
  );
}

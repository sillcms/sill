import type { Editor, JSONContent, NodeViewRenderer } from '@tiptap/core';
import type { Node as ProseMirrorNode } from '@tiptap/pm/model';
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
import { type DragEvent, type KeyboardEvent, type ReactNode, useEffect, useId, useRef, useState } from 'react';
import { createPortal } from 'react-dom';
import { activeBlockType, applyTextType, BLOCK_TYPES } from '../pt/blocks';
import { fromEditor, type PMNode, type PTObject, toEditor } from '../pt/convert';
import { ptExtensions } from '../pt/extensions';
import { showToast } from '../toast';
import { Badge } from '../ui/Badge';
import { Button, IconButton } from '../ui/Button';
import { Switch } from '../ui/Choice';
import { Field, Input, Textarea } from '../ui/Field';
import { Menu, MenuItem } from '../ui/Menu';
import { Dialog } from '../ui/Overlay';
import { Select } from '../ui/Select';
import { MediaPicker } from './MediaPicker';
import {
  anchorsIn,
  cancelledText,
  droppedText,
  duplicateAt,
  insertSection,
  isObject,
  type Json,
  liftedText,
  list,
  movedText,
  moveSection,
  newSection,
  objects,
  removeSection,
  restoreSection,
  SECTION_TYPES,
  sectionHasContent,
  sectionsIn,
  sectionSummary,
  sectionType,
  settingsOf,
  str,
  topIndex,
  updateSection,
  validAnchor,
} from './sections';

// ---- the node views: plain DOM hosts the body editor renders cards into ------------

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
  return {
    view,
    subscribe(listener: () => void) {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
    snapshot: () => hosts,
  };
}

// ---- the add menu --------------------------------------------------------------------

export function AddSectionMenu({ editor, onAdded }: { editor: Editor; onAdded: (index: number) => void }) {
  return (
    <Menu
      label="Section types"
      trigger={
        <Button size="sm" className="sec-add">
          <Plus size={14} aria-hidden /> Add section
        </Button>
      }
    >
      {SECTION_TYPES.map((t) => (
        <MenuItem
          key={t.type}
          sub={t.description}
          onClick={() => {
            const block = newSection(t, anchorsIn(editor.state.doc));
            editor.view.dispatch(insertSection(editor.state, block).scrollIntoView());
            onAdded(sectionsIn(editor.state.doc).length - 1);
          }}
        >
          {t.label}
        </MenuItem>
      ))}
    </Menu>
  );
}

// ---- the layer of cards ----------------------------------------------------------------

type Lift = { from: number; at: number };
type Drag = { from: number; slot: number | null };

export function SectionLayer({
  editor,
  hosts,
  editable,
  focusRequest,
  onFocused,
}: {
  editor: Editor;
  hosts: readonly Host[];
  editable: boolean;
  // A section the body editor wants focused after it changed (by index among sections).
  focusRequest: number | null;
  onFocused: () => void;
}) {
  const doc = useEditorState({ editor, selector: ({ editor: e }) => e?.state.doc ?? null, equalityFn: (a, b) => a === b });
  const [lift, setLift] = useState<Lift | null>(null);
  const [drag, setDrag] = useState<Drag | null>(null);
  // The dragged section, set at once: a drop can arrive before the state above renders.
  const dragFrom = useRef<number | null>(null);
  const [focusAt, setFocusAt] = useState<number | null>(null);
  const [announcement, setAnnouncement] = useState('');
  const [confirming, setConfirming] = useState<{ pos: number; label: string } | null>(null);
  const instructions = useId();
  // Set while a move re-creates the moved card, so the handle losing focus
  // then does not end a keyboard lift.
  const moving = useRef(false);
  const sections = doc ? sectionsIn(doc) : [];
  const total = sections.length;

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
    const target = placed.find((p) => p.index === wanted)?.host.dom.querySelector<HTMLElement>('.sec-handle, .sec-head');
    if (!target) return;
    target.focus();
    target.scrollIntoView({ block: 'nearest' });
    moving.current = false;
    setFocusAt(null);
    onFocused();
  });

  if (!doc) return null;

  const labelOf = (index: number) => sectionType(sections[index]?.block._type)?.label ?? 'Section';

  function move(from: number, to: number, say: string) {
    const tr = moveSection(editor.state, from, to);
    moving.current = true;
    if (tr) editor.view.dispatch(tr);
    setFocusAt(to);
    setAnnouncement(say);
  }

  function handleKey(index: number, e: KeyboardEvent<HTMLButtonElement>) {
    const label = labelOf(index);
    if (e.key === ' ' || e.key === 'Enter') {
      e.preventDefault();
      if (lift) {
        setAnnouncement(droppedText(label, index, total));
        setLift(null);
      } else {
        setLift({ from: index, at: index });
        setAnnouncement(liftedText(label, index, total));
      }
      return;
    }
    if (!lift) return;
    if (e.key === 'Escape') {
      e.preventDefault();
      e.stopPropagation();
      setLift(null);
      move(index, lift.from, cancelledText(label, lift.from, total));
      return;
    }
    const step = e.key === 'ArrowDown' || e.key === 'ArrowRight' ? 1 : e.key === 'ArrowUp' || e.key === 'ArrowLeft' ? -1 : 0;
    if (step === 0) return;
    e.preventDefault();
    const to = index + step;
    if (to < 0 || to >= total) return;
    setLift({ ...lift, at: to });
    move(index, to, `${label} ${movedText(to, total)}`);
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
    const node = editor.state.doc.nodeAt(pos);
    if (!node || !isObject(node.attrs.block)) return;
    const block = node.attrs.block;
    const index = topIndex(editor.state.doc, pos);
    const ordinal = sections.findIndex((s) => s.pos === pos);
    const label = sectionType(block._type)?.label ?? 'Section';
    editor.view.dispatch(removeSection(editor.state, pos));
    setFocusAt(Math.min(ordinal, total - 2));
    setAnnouncement(`${label} section deleted.`);
    showToast(`${label} section deleted.`, {
      label: 'Undo',
      onClick: () => {
        if (editor.isDestroyed) return;
        editor.view.dispatch(restoreSection(editor.state, block, index));
        setFocusAt(ordinal);
        setAnnouncement(`${label} section restored.`);
      },
    }, { id: `section-deleted-${block._key ?? index}` });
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
                lifted={lift?.at === index}
                dropEdge={drag && drag.slot === index ? 'before' : drag && drag.slot === index + 1 && index === total - 1 ? 'after' : null}
                instructionsId={instructions}
                onChange={(next) => {
                  const pos = host.getPos();
                  if (pos !== undefined) editor.view.dispatch(updateSection(editor.state, pos, next));
                }}
                onAnchorTaken={(id) => {
                  const pos = host.getPos();
                  return anchorsIn(editor.state.doc, pos).has(id);
                }}
                onHandleKey={(e) => handleKey(index, e)}
                onHandleBlur={() => {
                  if (lift && !moving.current) setLift(null);
                }}
                onMove={(step) => move(index, index + step, `${labelOf(index)} ${movedText(index + step, total)}`)}
                onDuplicate={() => {
                  const pos = host.getPos();
                  const tr = pos === undefined ? null : duplicateAt(editor.state, pos);
                  if (!tr) return;
                  editor.view.dispatch(tr);
                  setFocusAt(index + 1);
                  setAnnouncement(`${labelOf(index)} section duplicated at position ${index + 2} of ${total + 1}.`);
                }}
                onDelete={() => {
                  const pos = host.getPos();
                  if (pos === undefined) return;
                  if (sectionHasContent(section.block)) setConfirming({ pos, label: labelOf(index) });
                  else remove(pos);
                }}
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
        open={confirming !== null}
        onOpenChange={(open) => {
          if (!open) setConfirming(null);
        }}
        size="sm"
        title={`Delete this ${confirming?.label ?? 'section'}?`}
        description="The section and everything in it leave the page. You can undo this right after."
        footer={
          <>
            <Button onClick={() => setConfirming(null)}>Keep it</Button>
            <Button
              variant="danger"
              onClick={() => {
                const pos = confirming?.pos;
                setConfirming(null);
                if (pos !== undefined) remove(pos);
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

// ---- one card -----------------------------------------------------------------------------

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
  const [settingsOpen, setSettingsOpen] = useState(false);
  const id = useId();
  const type = sectionType(block._type);
  const label = type?.label ?? 'Section';
  const settings = settingsOf(block);
  const hidden = settings.hidden === true;
  // Collapse is the editor's own view; a reader who cannot expand sees everything.
  const collapsed = editable && block.collapsed === true;
  const set = (patch: Json) => onChange({ ...block, ...patch });
  const setSetting = (key: string, value: unknown) => {
    const next: Json = { ...settings, [key]: value };
    if (value === undefined) delete next[key];
    set({ settings: next });
  };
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
      data-lifted={lifted || undefined}
      data-hidden={hidden || undefined}
      data-collapsed={(collapsed && !settingsOpen) || undefined}
      data-drop={dropEdge ?? undefined}
      onDragOver={editable ? onDragOver : undefined}
      onDrop={editable ? onDrop : undefined}
    >
      <div className="sec-bar">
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
        <span id={`${id}-title`} className="sec-type" tabIndex={editable ? undefined : -1}>
          {label}
          <span className="visually-hidden"> section</span>
        </span>
        {hidden && (
          <Badge tone="warn" icon={<EyeOff size={12} aria-hidden />}>
            Hidden on site
          </Badge>
        )}
        {collapsed && <span className="sec-summary">{sectionSummary(block).slice(label.length + 2)}</span>}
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
              onClick={() => setSettingsOpen(!settingsOpen)}
            />
            <HeadButton icon={Trash2} label={`Delete ${label}`} onClick={onDelete} />
          </div>
        )}
      </div>
      <div className="sec-main">
        <div id={`${id}-body`} className="sec-body" hidden={collapsed}>
          {!collapsed && <SectionFields block={block} editable={editable} set={set} />}
        </div>
        {editable && settingsOpen && (
          <aside id={`${id}-settings`} className="sec-settings" aria-label={`${label} settings`}>
            <SettingsFields settings={settings} setSetting={setSetting} anchorTaken={onAnchorTaken} />
            <Button size="sm" onClick={() => setSettingsOpen(false)}>
              Done
            </Button>
          </aside>
        )}
      </div>
    </div>
  );
}

const choices = (values: readonly string[], labels: Record<string, string>) => values.map((v) => ({ value: v, label: labels[v] ?? v }));

function SettingsFields({
  settings,
  setSetting,
  anchorTaken,
}: {
  settings: Json;
  setSetting: (key: string, value: unknown) => void;
  anchorTaken: (id: string) => boolean;
}) {
  const [anchor, setAnchor] = useState(str(settings.anchorId));
  const anchorError = anchor === '' || validAnchor(anchor) ? (anchorTaken(anchor) ? 'Another section uses this anchor id.' : undefined) : 'Start with a letter; use letters, digits, - or _ (at most 64).';
  return (
    <>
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
        <Input
          value={anchor}
          onChange={(e) => {
            const next = e.target.value.trim();
            setAnchor(next);
            if (next === '') setSetting('anchorId', undefined);
            else if (validAnchor(next) && !anchorTaken(next)) setSetting('anchorId', next);
          }}
        />
      </Field>
      <Switch checked={settings.hidden === true} onCheckedChange={(on) => setSetting('hidden', on ? true : undefined)}>
        Hide on site
      </Switch>
    </>
  );
}

// ---- fields of each type ----------------------------------------------------------------

type Patch = (patch: Json) => void;

function TextField({ label, value, onChange, editable, long, required }: { label: string; value: unknown; onChange: (v: string) => void; editable: boolean; long?: boolean; required?: boolean }) {
  const text = str(value);
  const error = required && editable && text.trim() === '' ? `${label} is required.` : undefined;
  return (
    <Field label={label} error={error}>
      {long ? (
        <Textarea rows={2} value={text} readOnly={!editable} onChange={(e) => onChange(e.target.value)} />
      ) : (
        <Input value={text} readOnly={!editable} onChange={(e) => onChange(e.target.value)} />
      )}
    </Field>
  );
}

function SectionFields({ block, editable, set }: { block: Json; editable: boolean; set: Patch }) {
  const text = (key: string, label: string, opts: { long?: boolean; required?: boolean } = {}) => (
    <TextField label={label} value={block[key]} editable={editable} onChange={(v) => set({ [key]: v })} {...opts} />
  );
  switch (block._type) {
    case 'sectionHero':
      return (
        <>
          {text('heading', 'Heading', { required: true })}
          {text('subheading', 'Subheading', { long: true })}
          <ImageField label="Image" value={block.image} editable={editable} onChange={(image) => set({ image })} />
          <ItemList
            label="Buttons"
            noun="button"
            items={objects(block.buttons)}
            max={2}
            editable={editable}
            onChange={(buttons) => set({ buttons })}
            create={() => ({ text: 'Learn more', href: '/' })}
            render={(b, update) => <ButtonFields value={b} editable={editable} onChange={update} />}
          />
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
            <Select
              label="Columns"
              value={String(columns.length)}
              options={[
                { value: '2', label: '2 columns' },
                { value: '3', label: '3 columns' },
              ]}
              onValueChange={(n) => {
                const count = Number(n);
                const next = columns.slice(0, count);
                while (next.length < count) next.push({ blocks: [] });
                set({ columns: next });
              }}
            />
          )}
          <div className="sec-columns" data-count={columns.length}>
            {columns.map((c, i) => (
              <BlocksField
                key={i}
                label={`Column ${i + 1}`}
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
          <ItemList
            label="Cards"
            noun="card"
            items={objects(block.cards)}
            min={2}
            max={6}
            editable={editable}
            onChange={(cards) => set({ cards })}
            create={() => ({ title: 'New card', text: '' })}
            render={(c, update) => (
              <>
                <TextField label="Title" required value={c.title} editable={editable} onChange={(title) => update({ ...c, title })} />
                <TextField label="Text" long value={c.text} editable={editable} onChange={(t) => update({ ...c, text: t })} />
                <ImageField label="Image" value={c.image} editable={editable} onChange={(image) => update(withOptional(c, 'image', image))} />
                <TextField label="Link" value={c.href} editable={editable} onChange={(href) => update(withOptional(c, 'href', href || undefined))} />
              </>
            )}
          />
        </>
      );
    case 'sectionCta': {
      const button = isObject(block.button) ? block.button : {};
      return (
        <>
          {text('heading', 'Heading', { required: true })}
          {text('text', 'Text', { long: true })}
          <ButtonFields value={button} editable={editable} onChange={(next) => set({ button: next })} />
          {editable && (
            <Select
              label="Style"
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
          <ItemList
            label="Questions"
            noun="question"
            items={objects(block.items)}
            min={1}
            max={100}
            editable={editable}
            onChange={(items) => set({ items })}
            create={() => ({ question: 'New question?', answer: [] })}
            render={(item, update) => (
              <>
                <TextField label="Question" required value={item.question} editable={editable} onChange={(question) => update({ ...item, question })} />
                <BlocksField label="Answer" textOnly blocks={list(item.answer)} editable={editable} onChange={(answer) => update({ ...item, answer })} />
              </>
            )}
          />
        </>
      );
    case 'sectionQuote':
      return (
        <>
          {text('quote', 'Quote', { long: true, required: true })}
          {text('name', 'Name')}
          {text('role', 'Role')}
          <ImageField label="Photo" value={block.photo} editable={editable} onChange={(photo) => set(withOptional(block, 'photo', photo))} />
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
            render={(logo, update) => (
              <>
                <ImageField label="Logo" required value={logo} editable={editable} onChange={(img) => img && update({ ...img, ...(logo.href !== undefined && { href: logo.href }) })} />
                <TextField label="Link" value={logo.href} editable={editable} onChange={(href) => update(withOptional(logo, 'href', href || undefined))} />
              </>
            )}
            pick
          />
        </>
      );
    default:
      return null;
  }
}

function withOptional(obj: Json, key: string, value: unknown): Json {
  const next: Json = { ...obj, [key]: value };
  if (value === undefined) delete next[key];
  return next;
}

function ButtonFields({ value, editable, onChange }: { value: Json; editable: boolean; onChange: (next: Json) => void }) {
  return (
    <div className="sec-pair">
      <TextField label="Button text" required value={value.text} editable={editable} onChange={(t) => onChange({ ...value, text: t })} />
      <TextField label="Button link" required value={value.href} editable={editable} onChange={(href) => onChange({ ...value, href })} />
    </div>
  );
}

// Cards, FAQ questions, hero buttons and logos: each row moves up or down and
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
  render: (item: Json, update: (next: Json) => void) => ReactNode;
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
            <div className="sec-item-fields">{render(item, (next) => onChange(items.map((it, j) => (j === i ? next : it))))}</div>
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

function ImageField({ label, value, editable, onChange, required = false }: { label: string; value: unknown; editable: boolean; onChange: (image: Json | undefined) => void; required?: boolean }) {
  const [picking, setPicking] = useState(false);
  const image = isObject(value) ? value : null;
  return (
    <div className="sec-image">
      <span className="ui-label">{label}</span>
      {image ? (
        <div className="sec-image-row">
          <img src={str(image.src)} alt="" className="sec-thumb" />
          <TextField label="Alternative text" value={image.alt} editable={editable} onChange={(alt) => onChange({ ...image, alt })} />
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

// ---- blocks inside a column or an FAQ answer ---------------------------------------------

function toPM(j: JSONContent): PMNode {
  return {
    type: j.type ?? 'text',
    ...(j.attrs && { attrs: j.attrs }),
    ...(j.content && { content: j.content.map(toPM) }),
    ...(j.marks && { marks: j.marks.map((m) => ({ type: m.type, ...(m.attrs && { attrs: m.attrs }) })) }),
    ...(j.text !== undefined && { text: j.text }),
  };
}

const TEXT_TYPES = BLOCK_TYPES.filter((t) => t.kind === 'text');

// A small editor of its own over the same block schema as the body. It keeps
// what it last sent, so an outside change (undo in the body) replaces its
// content while its own typing does not.
function BlocksField({
  label,
  blocks,
  editable,
  onChange,
  textOnly = false,
}: {
  label: string;
  blocks: unknown[];
  editable: boolean;
  onChange: (blocks: PTObject[]) => void;
  textOnly?: boolean;
}) {
  const id = useId();
  const sent = useRef(JSON.stringify(blocks));
  const editor = useEditor({
    extensions: ptExtensions(),
    content: toEditor(blocks),
    editable,
    editorProps: { attributes: { 'aria-labelledby': `${id}-label`, 'aria-multiline': 'true', role: 'textbox', class: 'pt-editor sec-blocks-editor' } },
    onUpdate: ({ editor: e }) => {
      const next = fromEditor(toPM(e.getJSON()));
      sent.current = JSON.stringify(next);
      onChange(next);
    },
  });
  const current = useEditorState({ editor, selector: ({ editor: e }) => (e ? (activeBlockType(e)?.id ?? '') : '') });
  useEffect(() => {
    if (!editor || editor.isDestroyed) return;
    const now = JSON.stringify(blocks);
    if (now === sent.current) return;
    sent.current = now;
    editor.commands.setContent(toEditor(blocks), { emitUpdate: false });
  }, [editor, blocks]);
  useEffect(() => {
    if (editor && editor.isEditable !== editable) editor.setEditable(editable, false);
  }, [editor, editable]);
  return (
    <div className="sec-blocks">
      <span id={`${id}-label`} className="ui-label">
        {label}
      </span>
      {editable && editor && !textOnly && (
        <Select
          label={`${label} block type`}
          hideLabel
          value={current ?? ''}
          options={[...(current ? [] : [{ value: '', label: '—' }]), ...TEXT_TYPES.map((t) => ({ value: t.id, label: t.label }))]}
          onValueChange={(v) => {
            const type = TEXT_TYPES.find((t) => t.id === v);
            if (type) applyTextType(editor, type);
          }}
        />
      )}
      <EditorContent editor={editor} />
    </div>
  );
}

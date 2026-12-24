// The messages between the live preview's edit layer and the admin (#783).
// web/src/scripts/live-edit-protocol.ts is the frame's copy. Both sides check
// the sender's origin and the message shape and drop anything else. The admin
// also drops a frame message without the token it put in the frame's address.

export const PROTOCOL = 'live-edit';
export const VERSION = 1;

export const ACTIONS = ['up', 'down', 'duplicate', 'hide', 'delete', 'add-before', 'add-after'] as const;
export type LiveEditAction = (typeof ACTIONS)[number];

// Where the clicked field sits in the frame's viewport, in CSS pixels.
export type FrameRect = { x: number; y: number; width: number; height: number };

export type FrameMessage =
  | { type: 'ready' }
  | { type: 'reload-ack' }
  | { type: 'leaving' }
  // session names the click, and the typing it may start.
  | { type: 'select'; key: string | null; field?: string; rect?: FrameRect; session?: string }
  | { type: 'action'; action: LiveEditAction; key: string }
  | { type: 'swap-failed'; key: string }
  // The whole text of the field being typed in, after each keystroke.
  | ({ type: 'input'; key: string; field: string; text: string } & Count)
  | { type: 'edit-end'; key: string; field: string; session: string }
  // The undo or redo shortcut, pressed on the page. from is there while a
  // field is typed in, with its text at that moment.
  | { type: 'history'; step: HistoryStep; from?: Count & { text: string } };

// session is the id of the click that started the typing; n counts the
// typing's inputs and history steps from 1; seen is the n of the newest answer
// the page's text includes, or 0.
export type Count = { session: string; n: number; seen: number };

export type HistoryStep = 'undo' | 'redo';

const isObj = (v: unknown): v is Record<string, unknown> => typeof v === 'object' && v !== null && !Array.isArray(v);
const isKey = (v: unknown): v is string => typeof v === 'string' && v !== '' && v.length <= 100;
const isAction = (v: unknown): v is LiveEditAction => ACTIONS.some((a) => a === v);
const FIELD_SHAPE = /^[A-Za-z][A-Za-z0-9]*(\.(\d{1,3}|[A-Za-z][A-Za-z0-9]*))*$/;

const isField = (v: unknown): v is string => typeof v === 'string' && v.length <= 100 && FIELD_SHAPE.test(v);

const isSession = (v: unknown): v is string => typeof v === 'string' && /^[0-9a-f]{32}$/.test(v);
const isCount = (v: unknown): v is number => typeof v === 'number' && Number.isSafeInteger(v) && v >= 0;
function countOf(d: Record<string, unknown>): Count | null {
  return isSession(d.session) && isCount(d.n) && isCount(d.seen) && d.seen < d.n ? { session: d.session, n: d.n, seen: d.seen } : null;
}

const isNumber = (v: unknown): v is number => typeof v === 'number' && Number.isFinite(v);
function rectOf(v: unknown): FrameRect | null {
  if (!isObj(v) || !isNumber(v.x) || !isNumber(v.y) || !isNumber(v.width) || !isNumber(v.height) || v.width < 0 || v.height < 0) return null;
  return { x: v.x, y: v.y, width: v.width, height: v.height };
}

/**
 * The frame's message, or null when it came from another window or origin,
 * lacks the current token (null accepts none), or has another protocol,
 * version, type or shape.
 */
export function parseFrameMessage(
  event: { origin: string; source: unknown; data: unknown },
  expected: { origin: string; source: unknown; token: string | null },
): FrameMessage | null {
  if (expected.source === null || event.origin !== expected.origin || event.source !== expected.source) return null;
  const d = event.data;
  if (!isObj(d) || d.sill !== PROTOCOL || d.v !== VERSION) return null;
  if (expected.token === null || d.token !== expected.token) return null;
  switch (d.type) {
    case 'ready':
      return { type: 'ready' };
    case 'reload-ack':
      return { type: 'reload-ack' };
    case 'leaving':
      return { type: 'leaving' };
    case 'select': {
      if (d.key === null) return { type: 'select', key: null };
      if (!isKey(d.key)) return null;
      if (d.field === undefined) return { type: 'select', key: d.key };
      if (!isField(d.field)) return null;
      if (d.session !== undefined && !isSession(d.session)) return null;
      const select = { type: 'select' as const, key: d.key, field: d.field, ...(d.session !== undefined && { session: d.session }) };
      if (d.rect === undefined) return select;
      const rect = rectOf(d.rect);
      return rect && { ...select, rect };
    }
    case 'action':
      return isKey(d.key) && isAction(d.action) ? { type: 'action', action: d.action, key: d.key } : null;
    case 'swap-failed':
      return isKey(d.key) ? { type: 'swap-failed', key: d.key } : null;
    case 'input': {
      const count = countOf(d);
      return count && isKey(d.key) && isField(d.field) && typeof d.text === 'string' ? { type: 'input', key: d.key, field: d.field, text: d.text, ...count } : null;
    }
    case 'edit-end':
      return isKey(d.key) && isField(d.field) && isSession(d.session) ? { type: 'edit-end', key: d.key, field: d.field, session: d.session } : null;
    case 'history': {
      if (d.step !== 'undo' && d.step !== 'redo') return null;
      if (d.from === undefined) return { type: 'history', step: d.step };
      const count = isObj(d.from) ? countOf(d.from) : null;
      return count && isObj(d.from) && typeof d.from.text === 'string' ? { type: 'history', step: d.step, from: { ...count, text: d.from.text } } : null;
    }
    default:
      return null;
  }
}

export function selectMessage(key: string | null, edit: boolean) {
  return { sill: PROTOCOL, v: VERSION, type: 'select', key, edit };
}

export function reloadMessage() {
  return { sill: PROTOCOL, v: VERSION, type: 'reload' };
}

/** Answers the click named session: the page makes the field editable, holding the form's text. */
export function editTextMessage(key: string, field: string, text: string, session: string) {
  return { sill: PROTOCOL, v: VERSION, type: 'edit-text', key, field, text, session };
}

/**
 * Tells the page a field's new text, to show without a request. For the field
 * being typed in, answers names the typing's newest message the admin has seen,
 * so the page drops a text its editor has already typed past. Without answers
 * it ends typing in that field.
 */
export function setTextMessage(key: string, field: string, text: string, answers?: { session: string; n: number }) {
  return { sill: PROTOCOL, v: VERSION, type: 'set-text', key, field, text, ...(answers && { answers: { session: answers.session, n: answers.n } }) };
}

/** The step a key press asks for: Ctrl or Cmd with Z, Shift+Z or Y. A layout without Latin letters goes by the key's place. */
export function historyStep(e: Pick<KeyboardEvent, 'key' | 'code' | 'ctrlKey' | 'metaKey' | 'altKey' | 'shiftKey' | 'isComposing'>): HistoryStep | null {
  if (!(e.ctrlKey || e.metaKey) || e.altKey || e.isComposing) return null;
  const letter = /^[a-z]$/i.test(e.key) ? e.key.toLowerCase() : e.code.replace(/^Key/, '').toLowerCase();
  if (letter === 'z') return e.shiftKey ? 'redo' : 'undo';
  return letter === 'y' && !e.shiftKey ? 'redo' : null;
}

/** The origin the frame's messages carry: "null" when its sandbox gives it no origin of its own. */
export function frameOrigin(url: string, sandbox: string): string {
  return sandbox.split(' ').includes('allow-same-origin') ? new URL(url).origin : 'null';
}

/**
 * A new token for the frame's address: 128 random bits as hex. With the site
 * on the admin's origin the frame has origin "null", as has any page it
 * navigates to, so only the token tells the loaded preview from such a page.
 */
export function newToken(): string {
  return Array.from(crypto.getRandomValues(new Uint8Array(16)), (b) => b.toString(16).padStart(2, '0')).join('');
}

/** The frame's address with the admin's origin and the token in the hash, where the edit layer reads them. */
export function frameSrc(url: string, adminOrigin: string, token: string): string {
  return `${url.split('#')[0]}#sill-admin=${encodeURIComponent(adminOrigin)}&sill-token=${token}`;
}

// The fields the site's section renderer marks (web/src/components/Section.astro), per section type.
const FIELDS: Record<string, RegExp> = {
  sectionHero: /^(subheading|buttons\.\d+\.text|image\.alt)$/,
  sectionColumns: /^$/,
  sectionCards: /^(intro|buttons\.\d+\.text|cards\.\d+\.(title|text|badge|linkLabel|image\.alt))$/,
  sectionCta: /^(text|button\.text)$/,
  sectionFaq: /^(intro|buttons\.\d+\.text|items\.\d+\.(question|badge))$/,
  sectionQuote: /^(quote|name|role|photo\.alt)$/,
  sectionLogos: /^logos\.\d+\.alt$/,
  sectionInstall: /^intro$/,
  sectionComparison: /^(intro|columns\.\d+\.heading|rows\.\d+\.(label|note|cells\.\d+\.text))$/,
};

/** Whether a section of this type has the field a frame message names. */
export function knownField(type: unknown, field: string): boolean {
  const own = typeof type === 'string' ? FIELDS[type] : undefined;
  if (!own) return false;
  return field === 'label' || field === 'heading' || own.test(field);
}

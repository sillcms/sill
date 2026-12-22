// The live preview's edit layer talks to the admin only through these
// messages. Both sides check the sender's origin and the message shape and
// drop anything else; admin/src/editor/liveEditProtocol.ts is the admin's copy.
// Every frame message carries the token from the frame's address, which the
// admin checks.

export const PROTOCOL = "live-edit";
export const VERSION = 1;

export const ACTIONS = ["up", "down", "duplicate", "hide", "delete", "add-before", "add-after"] as const;
export type Action = (typeof ACTIONS)[number];

/**
 * What the admin sends: the section to draw as selected and whether editing is
 * on; a section whose draft changed, to draw again from the server; the
 * clicked field to type in, with the form's text and the id of the click it
 * answers; or a field's new text. A text that answers typing names the typing
 * and the number of the message it answers.
 */
export type AdminMessage =
  | { type: "select"; key: string | null; edit: boolean }
  | { type: "swap"; key: string }
  | { type: "reload" }
  | { type: "edit-text"; key: string; field: string; text: string; session: string }
  | { type: "set-text"; key: string; field: string; text: string; answers?: Answers };

/** One message of one typing: its inputs and history steps count from 1, and 0 is its start. */
export type Answers = { session: string; n: number };

/** What a message from the page's typing carries: seen is the newest answer the page's text includes. */
export type Count = Answers & { seen: number };

export type HistoryStep = "undo" | "redo";

/** Where an element sits in the frame's viewport, in CSS pixels. */
export type FrameRect = { x: number; y: number; width: number; height: number };

export type FrameMessage =
  | { type: "ready" }
  | { type: "reload-ack" }
  | { type: "leaving" }
  // session names the click, and the typing it may start.
  | { type: "select"; key: string | null; field?: string; rect?: FrameRect; session?: string }
  | { type: "action"; action: Action; key: string }
  | { type: "swap-failed"; key: string }
  | ({ type: "input"; key: string; field: string; text: string } & Count)
  | { type: "edit-end"; key: string; field: string; session: string }
  // The undo or redo shortcut, pressed on the page; the admin holds the
  // history. from is there while a field is typed in, with its text at that moment.
  | { type: "history"; step: HistoryStep; from?: Count & { text: string } };

// The hash the admin adds to the frame's address: the frame cannot see the
// admin's origin itself, as the pane sends no referrer.
export const ADMIN_HASH = "sill-admin=";

/** The admin origin named in the frame's address hash, or null when it is missing or not an http(s) origin. */
export function adminOriginFrom(hash: string): string | null {
  const at = hash.indexOf(ADMIN_HASH);
  if (at === -1) return null;
  try {
    const url = new URL(decodeURIComponent(hash.slice(at + ADMIN_HASH.length).split("&")[0] ?? ""));
    if (url.protocol !== "http:" && url.protocol !== "https:") return null;
    return url.origin;
  } catch {
    return null;
  }
}

/** The token in the frame's address hash, or null when it is missing or malformed. */
export function tokenFrom(hash: string): string | null {
  return /(?:^#|&)sill-token=([0-9a-f]{32})(?:&|$)/.exec(hash)?.[1] ?? null;
}

const isKey = (v: unknown): v is string => typeof v === "string" && v !== "" && v.length <= 100;
const isObj = (v: unknown): v is Record<string, unknown> => typeof v === "object" && v !== null && !Array.isArray(v);

const isSession = (v: unknown): v is string => typeof v === "string" && /^[0-9a-f]{32}$/.test(v);
const isCount = (v: unknown): v is number => typeof v === "number" && Number.isSafeInteger(v) && v >= 0;

/**
 * The admin's message, or null when it came from another window or origin, or
 * has another protocol, version, type or shape.
 */
export function parseAdminMessage(
  event: { origin: string; source: unknown; data: unknown },
  expected: { origin: string; source: unknown },
): AdminMessage | null {
  if (event.origin !== expected.origin || event.source !== expected.source) return null;
  const d = event.data;
  if (!isObj(d) || d.sill !== PROTOCOL || d.v !== VERSION) return null;
  if (d.type === "reload") return { type: "reload" };
  if (d.type === "swap") return isKey(d.key) ? { type: "swap", key: d.key } : null;
  if (d.type === "edit-text" || d.type === "set-text") {
    if (!isKey(d.key) || !isKey(d.field) || typeof d.text !== "string") return null;
    const { key, field, text } = d;
    if (d.type === "edit-text") return isSession(d.session) ? { type: "edit-text", key, field, text, session: d.session } : null;
    if (d.answers === undefined) return { type: "set-text", key, field, text };
    if (!isObj(d.answers) || !isSession(d.answers.session) || !isCount(d.answers.n)) return null;
    return { type: "set-text", key, field, text, answers: { session: d.answers.session, n: d.answers.n } };
  }
  if (d.type !== "select" || typeof d.edit !== "boolean") return null;
  if (d.key !== null && (typeof d.key !== "string" || d.key === "")) return null;
  return { type: "select", key: d.key, edit: d.edit };
}

/** The step a key press asks for: Ctrl or Cmd with Z, Shift+Z or Y. A layout without Latin letters goes by the key's place. */
export function historyStep(e: Pick<KeyboardEvent, "key" | "code" | "ctrlKey" | "metaKey" | "altKey" | "shiftKey" | "isComposing">): HistoryStep | null {
  if (!(e.ctrlKey || e.metaKey) || e.altKey || e.isComposing) return null;
  const letter = /^[a-z]$/i.test(e.key) ? e.key.toLowerCase() : e.code.replace(/^Key/, "").toLowerCase();
  if (letter === "z") return e.shiftKey ? "redo" : "undo";
  return letter === "y" && !e.shiftKey ? "redo" : null;
}

/** A new id for a click: 128 random bits as hex. randomUUID needs a secure page, which a preview may not be. */
export function newSession(): string {
  return Array.from(crypto.getRandomValues(new Uint8Array(16)), (b) => b.toString(16).padStart(2, "0")).join("");
}

export function frameMessage(message: FrameMessage, token: string): Record<string, unknown> {
  return { sill: PROTOCOL, v: VERSION, token, ...message };
}

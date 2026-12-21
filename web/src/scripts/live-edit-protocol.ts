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
 * clicked field to type in, with the form's text; or a field's new text.
 */
export type AdminMessage =
  | { type: "select"; key: string | null; edit: boolean }
  | { type: "swap"; key: string }
  | { type: "edit-text"; key: string; field: string; text: string }
  | { type: "set-text"; key: string; field: string; text: string };

/** Where an element sits in the frame's viewport, in CSS pixels. */
export type FrameRect = { x: number; y: number; width: number; height: number };

export type FrameMessage =
  | { type: "ready" }
  | { type: "select"; key: string | null; field?: string; rect?: FrameRect }
  | { type: "action"; action: Action; key: string }
  | { type: "swap-failed"; key: string }
  | { type: "input"; key: string; field: string; text: string }
  | { type: "edit-end"; key: string; field: string };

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
  if (d.type === "swap") return isKey(d.key) ? { type: "swap", key: d.key } : null;
  if (d.type === "edit-text" || d.type === "set-text") {
    return isKey(d.key) && isKey(d.field) && typeof d.text === "string" ? { type: d.type, key: d.key, field: d.field, text: d.text } : null;
  }
  if (d.type !== "select" || typeof d.edit !== "boolean") return null;
  if (d.key !== null && (typeof d.key !== "string" || d.key === "")) return null;
  return { type: "select", key: d.key, edit: d.edit };
}

export function frameMessage(message: FrameMessage, token: string): Record<string, unknown> {
  return { sill: PROTOCOL, v: VERSION, token, ...message };
}

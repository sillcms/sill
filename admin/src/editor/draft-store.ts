import type { EntryFormValues } from './form';

// Unsaved entry edits kept in this browser when the session ends under the
// editor, one per user and entry, so they survive signing in again.
const PREFIX = 'sill.draft.';
export const DRAFT_TTL_MS = 24 * 3600_000;

export type StoredDraft = { savedAt: number; values: EntryFormValues };

const draftKey = (userId: string, entryId: string) => `${PREFIX}${userId}.${entryId}`;

export function saveDraft(storage: Storage, userId: string, entryId: string, values: EntryFormValues, now = Date.now()) {
  try {
    storage.setItem(draftKey(userId, entryId), JSON.stringify({ savedAt: now, values }));
  } catch {
    // Storage full or blocked: the text stays in the open editor only.
  }
}

export function readDraft(storage: Storage, userId: string, entryId: string, now = Date.now()): StoredDraft | null {
  const key = draftKey(userId, entryId);
  try {
    const raw: unknown = JSON.parse(storage.getItem(key) ?? 'null');
    if (!isDraft(raw)) return null;
    if (now - raw.savedAt > DRAFT_TTL_MS) {
      storage.removeItem(key);
      return null;
    }
    return raw;
  } catch {
    return null;
  }
}

export function removeDraft(storage: Storage, userId: string, entryId: string) {
  storage.removeItem(draftKey(userId, entryId));
}

// Drops drafts older than a day, and every other user's drafts once this user
// is signed in here: the browser may be shared.
export function pruneDrafts(storage: Storage, userId: string, now = Date.now()) {
  const keys: string[] = [];
  for (let i = 0; i < storage.length; i++) {
    const key = storage.key(i);
    if (key?.startsWith(PREFIX)) keys.push(key);
  }
  for (const key of keys) {
    if (!key.startsWith(`${PREFIX}${userId}.`)) {
      storage.removeItem(key);
      continue;
    }
    try {
      const raw: unknown = JSON.parse(storage.getItem(key) ?? 'null');
      if (!isDraft(raw) || now - raw.savedAt > DRAFT_TTL_MS) storage.removeItem(key);
    } catch {
      storage.removeItem(key);
    }
  }
}

function isDraft(v: unknown): v is StoredDraft {
  if (!v || typeof v !== 'object') return false;
  const values: unknown = Reflect.get(v, 'values');
  return typeof Reflect.get(v, 'savedAt') === 'number' && !!values && typeof values === 'object' && typeof Reflect.get(values, 'title') === 'string';
}

const clip = (s: string) => (s.length > 60 ? `${s.slice(0, 59)}…` : s);

// One line per changed part, short enough to read before choosing.
export function draftDiff(saved: EntryFormValues, draft: EntryFormValues): string[] {
  const lines: string[] = [];
  if (saved.title !== draft.title) lines.push(`Title: “${clip(saved.title)}” → “${clip(draft.title)}”`);
  if (saved.slug !== draft.slug) lines.push(`Slug: ${clip(saved.slug)} → ${clip(draft.slug)}`);
  if (JSON.stringify(saved.body) !== JSON.stringify(draft.body)) lines.push('Body text changed');
  if (JSON.stringify(saved.seo) !== JSON.stringify(draft.seo)) lines.push('Search and sharing settings changed');
  if (saved.cover_media_id !== draft.cover_media_id) lines.push('Cover image changed');
  if (draft.translation_status) lines.push('Translation status changed');
  return lines;
}

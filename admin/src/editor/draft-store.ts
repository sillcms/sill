import { z } from 'zod';
import type { Profile } from '../api';
import type { PTObject } from '../pt/convert';
import type { CommentDrafts } from './comment-drafts';
import type { EntryFormValues } from './form';

// Unsaved entry edits kept in this browser when the session ends under the
// editor, one per user and entry, so they survive signing in again.
const PREFIX = 'sill.draft.';
export const DRAFT_TTL_MS = 24 * 3600_000;

// base is the saved form the edits started from and baseVersion its revision,
// so a restore can tell which fields someone else saved since.
export type StoredDraft = {
  savedAt: number;
  baseVersion?: number;
  base: EntryFormValues;
  values: EntryFormValues;
  comments?: CommentDrafts;
};

export type DraftInput = Omit<StoredDraft, 'savedAt'>;

export function browserStorage(): Storage | null {
  try {
    return globalThis.localStorage ?? null;
  } catch {
    return null;
  }
}

const draftKey = (userId: string, entryId: string) => `${PREFIX}${userId}.${entryId}`;

// A copy for this tab's lifetime, used when storage is full or blocked: the
// sign-in remounts the editor, and the page's own memory survives that.
const memory = new Map<string, StoredDraft>();

// True when browser storage took the draft; false when only this tab holds it.
export function saveDraft(storage: Storage | null, userId: string, entryId: string, draft: DraftInput, now = Date.now()): boolean {
  const key = draftKey(userId, entryId);
  const stored: StoredDraft = { ...draft, savedAt: now };
  memory.set(key, stored);
  if (!storage) return false;
  try {
    storage.setItem(key, JSON.stringify(stored));
    return true;
  } catch {
    return false;
  }
}

export function readDraft(storage: Storage | null, userId: string, entryId: string, now = Date.now()): StoredDraft | null {
  const key = draftKey(userId, entryId);
  let found: StoredDraft | null = null;
  try {
    const raw: unknown = JSON.parse(storage?.getItem(key) ?? 'null');
    if (isDraft(raw)) found = raw;
  } catch {
    // Unreadable or blocked: fall back to the copy in memory.
  }
  // A write that failed leaves an older copy in storage: the newer one wins.
  const held = memory.get(key);
  if (held && (!found || held.savedAt >= found.savedAt)) found = held;
  if (!found) return null;
  if (now - found.savedAt > DRAFT_TTL_MS) {
    removeDraft(storage, userId, entryId);
    return null;
  }
  return found;
}

export function removeDraft(storage: Storage | null, userId: string, entryId: string) {
  const key = draftKey(userId, entryId);
  memory.delete(key);
  try {
    storage?.removeItem(key);
  } catch {
    // Blocked storage holds nothing to remove.
  }
}

// Drops drafts older than a day, and every other user's drafts once this user
// is signed in here: the browser may be shared. An administrator viewing as
// someone else is not that user signing in, and finds their own drafts on exit.
export function pruneDrafts(storage: Storage | null, user: Pick<Profile, 'id' | 'impersonation'>, now = Date.now()) {
  if (user.impersonation) return;
  const userId = user.id;
  for (const key of [...memory.keys()]) if (!key.startsWith(`${PREFIX}${userId}.`)) memory.delete(key);
  if (!storage) return;
  try {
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
  } catch {
    // Blocked storage: nothing to prune.
  }
}

// Sign-out, here or in another tab, ends the kept drafts of everyone: the
// next person at this browser must not be offered them.
export function clearAllDrafts(storage: Storage | null) {
  memory.clear();
  if (!storage) return;
  try {
    const keys: string[] = [];
    for (let i = 0; i < storage.length; i++) {
      const key = storage.key(i);
      if (key?.startsWith(PREFIX)) keys.push(key);
    }
    for (const key of keys) storage.removeItem(key);
  } catch {
    // Blocked storage holds no drafts.
  }
}

const aiChoice = z.enum(['follow', 'allow', 'block']);
// The shape of EntryFormSchema without its rules: a kept title may be empty or
// too long, and is still worth offering.
const FormShape: z.ZodType<EntryFormValues> = z.object({
  title: z.string(),
  slug: z.string(),
  body: z.array(z.custom<PTObject>((v) => typeof v === 'object' && v !== null && typeof Reflect.get(v, '_type') === 'string')),
  seo: z.object({
    title: z.string(),
    description: z.string(),
    canonical: z.string(),
    robots: z.string(),
    og_image: z.string(),
    ai_usage: z.object({ search: aiChoice, ai_input: aiChoice, ai_train: aiChoice }),
  }),
  translation_status: z.enum(['', 'in_progress', 'needs_review', 'done']),
  cover_media_id: z.string().nullable(),
});
const DraftShape = z.object({
  savedAt: z.number(),
  baseVersion: z.number().optional(),
  base: FormShape,
  values: FormShape,
  comments: z
    .object({
      thread: z
        .object({ anchor: z.object({ block_id: z.string(), quote: z.string(), start: z.number(), end: z.number() }), body: z.string() })
        .optional(),
      replies: z.record(z.string(), z.string()),
    })
    .optional(),
});

function isDraft(v: unknown): v is StoredDraft {
  return DraftShape.safeParse(v).success;
}

const clip = (s: string) => (s.length > 60 ? `${s.slice(0, 59)}…` : s);

type Field = keyof EntryFormValues;
const LABEL: Record<Field, string> = {
  title: 'Title',
  slug: 'Slug',
  body: 'Body text',
  seo: 'Search and sharing settings',
  cover_media_id: 'Cover image',
  translation_status: 'Translation status',
};
const FIELDS: Field[] = ['title', 'slug', 'body', 'seo', 'cover_media_id', 'translation_status'];
const same = (a: unknown, b: unknown) => JSON.stringify(a) === JSON.stringify(b);

// The fields the editor changed since base.
export function changedFields(base: EntryFormValues, values: EntryFormValues): Field[] {
  return FIELDS.filter((f) => !same(base[f], values[f]));
}

// One line per changed part, short enough to read before choosing.
export function draftDiff(saved: EntryFormValues, draft: EntryFormValues): string[] {
  const lines: string[] = [];
  if (saved.title !== draft.title) lines.push(`Title: “${clip(saved.title)}” → “${clip(draft.title)}”`);
  if (saved.slug !== draft.slug) lines.push(`Slug: ${clip(saved.slug)} → ${clip(draft.slug)}`);
  if (!same(saved.body, draft.body)) lines.push('Body text changed');
  if (!same(saved.seo, draft.seo)) lines.push('Search and sharing settings changed');
  if (saved.cover_media_id !== draft.cover_media_id) lines.push('Cover image changed');
  if (saved.translation_status !== draft.translation_status) lines.push('Translation status changed');
  return lines;
}

export type Restore = {
  // What the editor changed: the lines to show.
  lines: string[];
  // Saved after the editor opened, by someone else, in a field the editor also changed.
  conflicts: string[];
  // Only the editor's changed fields, without the conflicted ones: laid over
  // the form as it is at restore time, so newer saved fields and edits made
  // while the notice was open stay.
  keepNewer: Partial<EntryFormValues>;
  // Every field the editor changed: replaces the newer saved ones too.
  replaceNewer: Partial<EntryFormValues>;
  comments: CommentDrafts | null;
};

// The fields of changes whose value in the form moved since the notice opened,
// to something other than what the restore would put there.
export function typedSince(opened: EntryFormValues, current: EntryFormValues, changes: Partial<EntryFormValues>): string[] {
  return FIELDS.filter((f) => f in changes && !same(opened[f], current[f]) && !same(current[f], changes[f])).map((f) => LABEL[f]);
}

export function withoutFields(changes: Partial<EntryFormValues>, labels: string[]): Partial<EntryFormValues> {
  const left = { ...changes };
  for (const f of FIELDS) if (labels.includes(LABEL[f])) delete left[f];
  return left;
}

// Compares the draft's base with the entry as saved now, at revision version.
// Null when nothing is worth offering: no changed field and no comment text.
export function planRestore(saved: EntryFormValues, draft: StoredDraft, version?: number): Restore | null {
  const changed = changedFields(draft.base, draft.values);
  const comments = draft.comments && (draft.comments.thread || Object.keys(draft.comments.replies).length > 0) ? draft.comments : null;
  // A changed field already equal to the saved one has nothing to restore.
  const open = changed.filter((f) => !same(saved[f], draft.values[f]));
  if (open.length === 0 && !comments) return null;
  // The revision the edits started from is still the saved one: nobody saved since.
  const unmoved = version !== undefined && version === draft.baseVersion;
  const conflicts = unmoved ? [] : open.filter((f) => !same(saved[f], draft.base[f]));
  const keepNewer: Partial<EntryFormValues> = {};
  const replaceNewer: Partial<EntryFormValues> = {};
  for (const f of open) {
    Object.assign(replaceNewer, { [f]: draft.values[f] });
    if (!conflicts.includes(f)) Object.assign(keepNewer, { [f]: draft.values[f] });
  }
  const lines = draftDiff(draft.base, { ...draft.base, ...replaceNewer });
  if (comments) lines.push('Comment text');
  return { lines, conflicts: conflicts.map((f) => LABEL[f]), keepNewer, replaceNewer, comments };
}

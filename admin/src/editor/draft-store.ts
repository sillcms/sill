import { z } from 'zod';
import type { Profile } from '../api';
import type { ContentField } from '../content-model';
import type { PTObject } from '../pt/convert';
import type { CommentDrafts } from './comment-drafts';
import type { EntryFormValues } from './form';

// Unsaved entry edits kept in this browser when the session ends under the
// editor, for a page that is reloaded or closed before signing in again. One
// per user, entry and open editor, so two tabs on one entry never overwrite
// each other's text.
const PREFIX = 'sill.draft.';
export const DRAFT_TTL_MS = 24 * 3600_000;

// base is the saved form the edits started from and baseVersion its revision,
// so a restore can tell which fields someone else saved since. Both hold only
// the custom fields that differ between them.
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

const PAGE_LOAD = `${Date.now().toString(36)}${Math.random().toString(36).slice(2)}`;
let editors = 0;
// Names the copies of one open editor.
export const newCopyId = () => `${PAGE_LOAD}-${++editors}`;
const entryPrefix = (userId: string, entryId: string) => `${PREFIX}${userId}.${entryId}.`;
export const draftKey = (userId: string, entryId: string, copyId: string) => entryPrefix(userId, entryId) + copyId;

// The page load whose copies this tab kept last. A reload gets a new
// PAGE_LOAD; session storage is the tab's own and survives it.
const TAB_KEY = 'sill.draft-tab';
function lastPageLoad(): string | null {
  try {
    return globalThis.sessionStorage.getItem(TAB_KEY);
  } catch {
    return null;
  }
}

function draftKeys(storage: Storage): string[] {
  const keys: string[] = [];
  for (let i = 0; i < storage.length; i++) {
    const key = storage.key(i);
    if (key?.startsWith(PREFIX)) keys.push(key);
  }
  return keys;
}

// The copy with the custom fields the editor changed and no others: it stays in
// the browser for up to a day, and an entry can hold values of admin-only fields.
function withChangedFieldsOnly({ base, values, ...rest }: DraftInput): DraftInput {
  const changed = Object.keys({ ...base.fields, ...values.fields }).filter((key) => !same(base.fields[key], values.fields[key]));
  const only = (fields: EntryFormValues['fields']) => Object.fromEntries(Object.entries(fields).filter(([key]) => changed.includes(key)));
  return { ...rest, base: { ...base, fields: only(base.fields) }, values: { ...values, fields: only(values.fields) } };
}

export function saveDraft(storage: Storage | null, userId: string, entryId: string, copyId: string, draft: DraftInput, now = Date.now()) {
  const stored: StoredDraft = { ...withChangedFieldsOnly(draft), savedAt: now };
  try {
    storage?.setItem(draftKey(userId, entryId, copyId), JSON.stringify(stored));
    globalThis.sessionStorage.setItem(TAB_KEY, copyId.split('-')[0] ?? '');
  } catch {
    // Storage full or blocked: the text is still on the page.
  }
}

// own: kept by this tab, not by another one.
export type KeptCopy = { key: string; own: boolean; draft: StoredDraft };

// Every copy of the entry this user can still restore: this tab's own first,
// then the newest.
export function readDrafts(storage: Storage | null, userId: string, entryId: string, now = Date.now()): KeptCopy[] {
  const prefix = entryPrefix(userId, entryId);
  const mine = `${prefix}${lastPageLoad()}-`;
  const copies: KeptCopy[] = [];
  try {
    for (const key of storage ? draftKeys(storage) : []) {
      if (!key.startsWith(prefix)) continue;
      const draft = parseDraft(storage?.getItem(key), now);
      if (draft) copies.push({ key, own: key.startsWith(mine), draft });
    }
  } catch {
    // Blocked storage holds no drafts.
  }
  return copies.sort((a, b) => Number(b.own) - Number(a.own) || b.draft.savedAt - a.draft.savedAt);
}

// The copy behind one key, read again when it is used: another tab may have
// discarded it since this tab read the list.
export function readDraftCopy(storage: Storage | null, key: string, now = Date.now()): StoredDraft | null {
  try {
    return parseDraft(storage?.getItem(key), now);
  } catch {
    return null;
  }
}

export function removeDraft(storage: Storage | null, key: string) {
  try {
    storage?.removeItem(key);
  } catch {
    // Blocked storage holds nothing to remove.
  }
}

// Drops drafts older than a day where no user is signed in yet, whichever
// user they belong to.
export function pruneExpiredDrafts(storage: Storage | null, now = Date.now()) {
  if (!storage) return;
  try {
    for (const key of draftKeys(storage)) {
      if (!parseDraft(storage.getItem(key), now)) storage.removeItem(key);
    }
  } catch {
    // Blocked storage: nothing to prune.
  }
}

// Drops drafts older than a day, and every other user's drafts once this user
// is signed in here: the browser may be shared. An administrator viewing as
// someone else is not that user signing in, and finds their own drafts on exit.
export function pruneDrafts(storage: Storage | null, user: Pick<Profile, 'id' | 'impersonation'>, now = Date.now()) {
  if (user.impersonation || !storage) return;
  try {
    for (const key of draftKeys(storage)) {
      if (!key.startsWith(`${PREFIX}${user.id}.`) || !parseDraft(storage.getItem(key), now)) storage.removeItem(key);
    }
  } catch {
    // Blocked storage: nothing to prune.
  }
}

// Sign-out, here or in another tab, ends the kept drafts of everyone: the
// next person at this browser must not be offered them.
export function clearAllDrafts(storage: Storage | null) {
  if (!storage) return;
  try {
    for (const key of draftKeys(storage)) storage.removeItem(key);
  } catch {
    // Blocked storage holds no drafts.
  }
}

const aiChoice = z.enum(['follow', 'allow', 'block']);
const Typed = z.looseObject({ _type: z.string() });
// Text blocks are checked down to their spans. A section keeps its own fields,
// which the editor checks and shows as a raw block when they are off.
const Block = z.union([
  z.looseObject({
    _type: z.literal('block'),
    children: z.array(
      z.union([z.looseObject({ _type: z.literal('span'), text: z.string(), marks: z.array(z.string()).optional() }), Typed.refine((c) => c._type !== 'span')]),
    ).optional(),
    markDefs: z.array(Typed).optional(),
  }),
  Typed.refine((b) => b._type !== 'block'),
]);
// The shape of EntryFormSchema without its rules: a kept title may be empty or
// too long, and is still worth offering.
const FormShape: z.ZodType<EntryFormValues> = z.object({
  title: z.string(),
  slug: z.string(),
  body: z.array(z.custom<PTObject>((v) => Block.safeParse(v).success)),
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
  // A copy kept before the form had these holds none.
  comments_closed: z.boolean().default(false),
  excerpt: z.string().default(''),
  focus_keyword: z.string().default(''),
  fields: z.record(z.string(), z.union([z.string(), z.boolean(), z.array(z.string()), z.null()])).default({}),
});
const DraftShape: z.ZodType<StoredDraft> = z.object({
  savedAt: z.number(),
  baseVersion: z.number().exactOptional(),
  base: FormShape,
  values: FormShape,
  comments: z
    .object({
      thread: z
        .object({ anchor: z.object({ block_id: z.string(), quote: z.string(), start: z.number(), end: z.number() }), body: z.string() })
        .exactOptional(),
      replies: z.record(z.string(), z.string()),
    })
    .exactOptional(),
});

// Null for a copy that is broken or older than a day.
function parseDraft(raw: string | null | undefined, now: number): StoredDraft | null {
  try {
    const { data } = DraftShape.safeParse(JSON.parse(raw ?? 'null'));
    return data && now - data.savedAt <= DRAFT_TTL_MS ? data : null;
  } catch {
    return null;
  }
}

const clip = (s: string) => (s.length > 60 ? `${s.slice(0, 59)}…` : s);

type BuiltIn = Exclude<keyof EntryFormValues, 'fields'>;
const LABEL: Record<BuiltIn, string> = {
  title: 'Title',
  slug: 'Slug',
  body: 'Body text',
  seo: 'Search and sharing settings',
  cover_media_id: 'Cover image',
  comments_closed: 'Comments',
  excerpt: 'Excerpt',
  focus_keyword: 'Focus keyword',
  translation_status: 'Translation status',
};
const BUILT_INS: BuiltIn[] = ['title', 'slug', 'excerpt', 'body', 'seo', 'cover_media_id', 'comments_closed', 'focus_keyword', 'translation_status'];

// Each custom field is a field of its own here, so restoring one leaves the
// newer values of the others alone. That includes the shared values of a
// translation, which the API lets only its source change.
type Field = BuiltIn | `fields.${string}`;
const isBuiltIn = (f: Field): f is BuiltIn => f in LABEL;
const customKey = (f: Field) => f.slice('fields.'.length);
const valueOf = (v: Partial<EntryFormValues>, f: Field): unknown => (isBuiltIn(f) ? v[f] : v.fields?.[customKey(f)]);
const same = (a: unknown, b: unknown) => JSON.stringify(a) === JSON.stringify(b);

// Every field of the form with the label that names it. Restoring goes by the
// label, so a custom field called like another one shows its key too.
function labels(customFields: readonly ContentField[]): Map<Field, string> {
  const all = new Map<Field, string>(BUILT_INS.map((f) => [f, LABEL[f]]));
  for (const f of customFields) all.set(`fields.${f.key}`, [...all.values()].includes(f.label) ? `${f.label} (${f.key})` : f.label);
  return all;
}

function pick(values: Partial<EntryFormValues>, fields: readonly Field[]): Partial<EntryFormValues> {
  const picked: Partial<EntryFormValues> = {};
  for (const f of fields) {
    if (isBuiltIn(f)) Object.assign(picked, { [f]: values[f] });
    else picked.fields = Object.assign(picked.fields ?? {}, { [customKey(f)]: valueOf(values, f) });
  }
  return picked;
}

// The form with only the changed fields replaced.
export function withChanges(values: EntryFormValues, changes: Partial<EntryFormValues>): EntryFormValues {
  return { ...values, ...changes, fields: { ...values.fields, ...changes.fields } };
}

// The fields the editor changed since base.
export function changedFields(base: EntryFormValues, values: EntryFormValues, customFields: readonly ContentField[]): Field[] {
  return [...labels(customFields).keys()].filter((f) => !same(valueOf(base, f), valueOf(values, f)));
}

// One line per changed part, short enough to read before choosing.
export function draftDiff(saved: EntryFormValues, draft: EntryFormValues, customFields: readonly ContentField[]): string[] {
  const named = labels(customFields);
  return changedFields(saved, draft, customFields).map((f) => {
    if (f === 'title') return `Title: “${clip(saved.title)}” → “${clip(draft.title)}”`;
    if (f === 'slug') return `Slug: ${clip(saved.slug)} → ${clip(draft.slug)}`;
    return `${named.get(f)} changed`;
  });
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
export function typedSince(opened: EntryFormValues, current: EntryFormValues, changes: Partial<EntryFormValues>, customFields: readonly ContentField[]): string[] {
  return [...labels(customFields)]
    .filter(([f]) => valueOf(changes, f) !== undefined && !same(valueOf(opened, f), valueOf(current, f)) && !same(valueOf(current, f), valueOf(changes, f)))
    .map(([, label]) => label);
}

export function withoutFields(changes: Partial<EntryFormValues>, named: string[], customFields: readonly ContentField[]): Partial<EntryFormValues> {
  const left = [...labels(customFields)].filter(([f, label]) => valueOf(changes, f) !== undefined && !named.includes(label));
  return pick(changes, left.map(([f]) => f));
}

// Compares the draft's base with the entry as saved now, at revision version.
// Null when nothing is worth offering: no changed field and no comment text. A
// custom field the user no longer sees is not offered.
export function planRestore(saved: EntryFormValues, draft: StoredDraft, customFields: readonly ContentField[], version?: number): Restore | null {
  const changed = changedFields(draft.base, draft.values, customFields);
  const comments = draft.comments && (draft.comments.thread || Object.keys(draft.comments.replies).length > 0) ? draft.comments : null;
  // A changed field already equal to the saved one has nothing to restore.
  const open = changed.filter((f) => !same(valueOf(saved, f), valueOf(draft.values, f)));
  if (open.length === 0 && !comments) return null;
  // The revision the edits started from is still the saved one: nobody saved since.
  const unmoved = version !== undefined && version === draft.baseVersion;
  const conflicts = unmoved ? [] : open.filter((f) => !same(valueOf(saved, f), valueOf(draft.base, f)));
  const keepNewer = pick(draft.values, open.filter((f) => !conflicts.includes(f)));
  const replaceNewer = pick(draft.values, open);
  const named = labels(customFields);
  const lines = draftDiff(draft.base, withChanges(draft.base, replaceNewer), customFields);
  if (comments) lines.push('Comment text');
  return { lines, conflicts: conflicts.flatMap((f) => named.get(f) ?? []), keepNewer, replaceNewer, comments };
}

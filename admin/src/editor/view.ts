import { ApiError } from '../api';
import { can, type HasCapabilities, type HasEditOwn, mayEditOwn } from '../capabilities';
import type { Entry, EntryStatus } from '../entries';
import { StaleVersionError } from '../entry-save';
import type { SiteSettings } from '../settings';
import type { Person } from '../users';
import type { AIUse } from './form';

// The stage badge for a CMS status. The boards' Idea and Review stages have no
// status behind them, so their colours stand in for Private and Scheduled, as
// on the entry list.
export type StageTone = 'draft' | 'published' | 'review' | 'idea' | 'trash';

const STAGES: Record<EntryStatus, { tone: StageTone; label: string }> = {
  draft: { tone: 'draft', label: 'Draft' },
  published: { tone: 'published', label: 'Published' },
  scheduled: { tone: 'review', label: 'Scheduled' },
  private: { tone: 'idea', label: 'Private' },
  trash: { tone: 'trash', label: 'Trash' },
};

export function entryStage(status: EntryStatus): { tone: StageTone; label: string } {
  return STAGES[status];
}

export type SaveState = {
  saving: boolean;
  dirty: boolean;
  conflict: boolean;
  failed: boolean;
  versioned: boolean;
  status: EntryStatus;
  hasDraft: boolean;
  publishing: boolean;
};

// The short line next to the top bar's actions. A saved edit of a published
// entry sits in its working draft, so "Saved to draft" holds for every status.
export function saveStateText(s: SaveState): string {
  if (s.conflict) return 'Not saved: changed elsewhere';
  if (s.saving) return 'Saving…';
  if (s.failed) return 'Autosave failed';
  if (s.dirty) return s.versioned ? 'Unsaved changes' : 'Unsaved: Ctrl+S saves';
  if (s.publishing) return 'Publishing…';
  return s.status === 'published' && !s.hasDraft ? 'Published' : 'Saved to draft';
}

// Search engines cut titles near 60 characters and descriptions near 160; much
// shorter than that wastes the space the result has.
const SHORT = { title: 30, description: 120 } as const;

export type CountTone = 'ok' | 'warn' | 'over';

export function seoCount(length: number, max: number, kind: 'title' | 'description'): { text: string; tone: CountTone } {
  const base = `${length} of ${max} characters`;
  if (length > max) return { text: `${base} · too long`, tone: 'over' };
  if (length > 0 && length < SHORT[kind]) return { text: `${base} · could say more`, tone: 'warn' };
  return { text: base, tone: 'ok' };
}

// "cafelune.example › winter-menu": the host and the slug, as a search result
// shows them. Public paths are configurable, so no type folder is guessed.
export function searchPath(siteUrl: string | undefined, slug: string): string {
  let host = 'your-site';
  if (siteUrl) {
    try {
      host = new URL(siteUrl).host || host;
    } catch {
      // A site URL that does not parse still leaves a readable preview.
    }
  }
  return slug ? `${host} › ${slug}` : host;
}

const NOINDEX = /(^|,)\s*noindex\s*(?=,|$)/i;

export function hiddenFromSearch(robots: string): boolean {
  return NOINDEX.test(robots);
}

// Adds or removes noindex and keeps any other directive the editor set.
export function withNoindex(robots: string, hide: boolean): string {
  const parts = robots
    .split(',')
    .map((p) => p.trim())
    .filter((p) => p !== '' && p.toLowerCase() !== 'noindex');
  if (hide) parts.unshift('noindex');
  return parts.join(', ');
}

type Who = HasEditOwn & { id: string };

// Mirrors auth.CanPublishEntry from the session's capabilities, which already
// leave out publishing once it was withdrawn from the user.
export function canPublish(entry: Pick<Entry, 'author_id'>, user: Who): boolean {
  return can(user, 'entries:publish_any') || (can(user, 'entries:publish_own') && entry.author_id === user.id);
}

// Mirrors what the API asks of a new author the picker offers: the person may
// edit entries, and by auth.CanSetAuthor the user gains no right to publish or
// delete the entry by choosing themselves.
export function canSetAuthor(entry: Pick<Entry, 'author_id'>, author: Pick<Person, 'id' | 'can_edit_entries'>, user: Who): boolean {
  if (!can(user, 'entries:edit_any') || !author.can_edit_entries) return false;
  if (author.id !== user.id || entry.author_id === user.id) return true;
  return (
    (can(user, 'entries:publish_any') || !can(user, 'entries:publish_own')) &&
    (can(user, 'entries:delete_any') || !can(user, 'entries:delete_own'))
  );
}

// Mirrors POST /entries/{id}/preview-links: a publisher of the entry, or its
// author while they may still edit it (contributors only their drafts).
export function canSharePreview(entry: Pick<Entry, 'author_id' | 'status'>, user: Who): boolean {
  if (canPublish(entry, user)) return true;
  return entry.author_id === user.id && mayEditOwn(user, entry.status);
}

// Mirrors POST /releases/{id}/entries: the caller must be able to edit the entry.
export function canAddToRelease(entry: Pick<Entry, 'author_id' | 'status'>, user: Who): boolean {
  return mayEdit(entry, user);
}

export function mayEdit(entry: Pick<Entry, 'author_id' | 'status'>, user: Who): boolean {
  return can(user, 'entries:edit_any') || (entry.author_id === user.id && mayEditOwn(user, entry.status));
}

// Mirrors the entry update route's check: edit_any, or the author while they
// may still edit it, and for a scheduled entry the right to publish it. The
// detail's can_save also knows about scheduled releases. Without it the body
// and its sections are read-only.
export function canEditBody(entry: Pick<Entry, 'author_id' | 'status' | 'can_save'>, user: Who): boolean {
  return entry.can_save !== false && mayEdit(entry, user) && (entry.status !== 'scheduled' || canPublish(entry, user));
}

// Mirrors PUT /entries/{id}/live-preview: entries:read and the right to edit
// this entry, since the preview carries unsaved text.
export function canLivePreview(entry: Pick<Entry, 'author_id' | 'status'>, user: Who): boolean {
  return can(user, 'entries:read') && mayEdit(entry, user);
}

export const CHANGED_ELSEWHERE = 'Changed elsewhere: reload before you go on.';

// Why an action that saves first did not go on. error is what the save failed
// with, or undefined when nothing was sent.
export function notSavedText(error: unknown): string {
  if (error instanceof StaleVersionError) return CHANGED_ELSEWHERE;
  if (error instanceof ApiError) return `Your changes were not saved: ${error.message}`;
  if (error !== undefined) return 'Your changes were not saved: could not reach the server.';
  return 'Your changes were not saved.';
}

// The publish date opens the schedule dialog only where scheduling is a status
// change: POST /status with "scheduled" takes a live entry off the site until
// that time, so a published entry gets no schedule button.
export function canSchedule(entry: Pick<Entry, 'status'>): boolean {
  return entry.status !== 'published';
}

// The tag picker lists tags through GET /terms, which needs terms:manage. Any
// editor of the entry may set its terms, so the rest still see and remove the
// tags it has; only picking a new one needs the list.
export function canPickTags(who: HasCapabilities): boolean {
  return can(who, 'terms:manage');
}

export type PrimaryAction =
  | { kind: 'publish'; label: string }
  | { kind: 'publish-draft'; label: string; disabled: boolean };

// The split button's main action for the entry's state.
export function primaryAction(entry: Pick<Entry, 'status' | 'has_draft'>): PrimaryAction {
  if (entry.status === 'published') return { kind: 'publish-draft', label: 'Publish changes', disabled: !entry.has_draft };
  if (entry.status === 'scheduled') return { kind: 'publish', label: 'Publish now' };
  return { kind: 'publish', label: 'Publish' };
}

// The review badge beside the stage badge; a draft that was never sent, or
// whose round ended, shows none.
const REVIEW_BADGES: Record<string, { tone: StageTone; label: string }> = {
  in_review: { tone: 'review', label: 'In review' },
  changes_requested: { tone: 'idea', label: 'Changes requested' },
  approved: { tone: 'published', label: 'Approved' },
  approval_outdated: { tone: 'draft', label: 'Approval out of date' },
};

export function reviewBadge(state: Entry['review_state']): { tone: StageTone; label: string } | null {
  return (state && REVIEW_BADGES[state]) || null;
}

const dateFormat = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium', timeStyle: 'short' });

export function publishDateText(entry: Pick<Entry, 'status' | 'publish_at' | 'published_at'>, format = dateFormat): string {
  if (entry.status === 'scheduled' && entry.publish_at) return `Scheduled for ${format.format(new Date(entry.publish_at))}`;
  if (entry.published_at && entry.status !== 'draft') return `Published ${format.format(new Date(entry.published_at))}`;
  return 'Not scheduled';
}

// The cover's file name, from the end of its URL.
export function fileName(url: string): string {
  const path = url.split(/[?#]/)[0] ?? '';
  const last = path.split('/').filter(Boolean).pop() ?? '';
  try {
    return decodeURIComponent(last);
  } catch {
    return last;
  }
}

// The review fields only the entry detail read carries.
const REVIEW_FIELDS = [
  'can_save',
  'review_state',
  'review_note',
  'reviewer_id',
  'reviewer_name',
  'review_submitted_by',
  'can_decide_review',
  'can_withdraw_review',
] as const;

// Publishing, now or a working draft, ends the entry's review round on the
// server.
export function statusWriteEndsReview(change: { status: string } | 'draft'): boolean {
  return change === 'draft' || change.status === 'published';
}

// The cached detail after a write. A write's response has no review fields, so
// the ones the editor has stay; a write that ended the round clears the round's
// state and keeps the assigned reviewer, until the detail refetches.
export function afterWrite(prev: Entry | undefined, saved: Entry, endedReview: boolean): Entry {
  const kept: Partial<Entry> = {};
  for (const key of REVIEW_FIELDS) if (prev?.[key] !== undefined) Object.assign(kept, { [key]: prev[key] });
  const next: Entry = { ...kept, ...saved };
  if (!endedReview) return next;
  delete next.review_note;
  delete next.review_submitted_by;
  return { ...next, review_state: 'draft', can_decide_review: false, can_withdraw_review: false };
}

export type ReviewActions = {
  // Approve and Request changes as buttons in the top bar.
  decideButtons: boolean;
  approve: boolean;
  requestChanges: boolean;
  withdraw: boolean;
  // Send for review in the More menu, for a publisher whose Publish menu,
  // which also has it, is hidden on a phone.
  sendInMore: boolean;
};

// Which review actions the editor offers, from the detail's flags. The API
// lets the reviewer of an approved round approve it again, which changes
// nothing, or take the approval back with Request changes; so an approved entry
// keeps only Request changes, in the More menu.
export function reviewActions(
  entry: Pick<Entry, 'review_state' | 'can_decide_review' | 'can_withdraw_review'>,
  publisher: boolean,
): ReviewActions {
  const decide = entry.can_decide_review === true;
  const pending = decide && entry.review_state !== 'approved';
  return {
    decideButtons: pending,
    approve: pending,
    requestChanges: decide,
    withdraw: entry.can_withdraw_review === true,
    sendInMore: publisher,
  };
}

// The text for a polite live region. A screen reader announces only a change,
// so the same message twice in a row alternates a trailing no-break space.
export function nextAnnouncement(prev: string, text: string): string {
  return prev === text ? `${text} ` : text;
}

const AI_USE_NAMES: Record<AIUse, string> = { search: 'search', ai_input: 'AI input', ai_train: 'training' };

// "Follow the site (training: not allowed)": the site value is the stored
// policy, then the server default, as resolveAIPolicy in web/src/lib/aipolicy.ts
// resolves it. Without the settings (a role that may not read them) the label
// names no value rather than guess one.
export function followSiteLabel(use: AIUse, settings: SiteSettings | undefined): string {
  if (!settings) return 'Follow the site';
  const allowed = settings.agent_settings.ai_policy?.[use] ?? settings.ai_policy_default[use];
  return `Follow the site (${AI_USE_NAMES[use]}: ${allowed ? 'allowed' : 'not allowed'})`;
}

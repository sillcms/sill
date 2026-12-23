import { useEffect, useEffectEvent, useMemo, useState } from 'react';
import type { UseFormReturn } from 'react-hook-form';
import type { Entry } from '../entries';
import { useSessionState } from '../SessionDialogs';
import { Button } from '../ui/Button';
import { type CommentDrafts, commentDrafts } from './comment-drafts';
import { browserStorage, DRAFT_TTL_MS, type DraftInput, planRestore, readDraft, removeDraft, saveDraft, typedSince, withoutFields } from './draft-store';
import { type EntryFormValues, formValues } from './form';

export type Unsaved = { base: EntryFormValues; baseVersion: number | undefined; values: EntryFormValues | null };

// Keeps the editor's unsaved values and comment text in this browser once the
// session ends, so they survive signing in again, a reload or the sign-in
// page. When storage refuses, the copy stays in this tab's memory, which the
// remount after signing in does not clear.
export function useKeepDraftOnSessionEnd(userId: string | undefined, entryId: string, unsaved: () => Unsaved) {
  const { ended, signedOut } = useSessionState();
  const keep = useEffectEvent(() => {
    const { base, baseVersion, values } = unsaved();
    const comments = commentDrafts.snapshot(entryId);
    if (!userId || (!values && !comments)) return;
    const draft: DraftInput = { base, values: values ?? base, ...(baseVersion !== undefined && { baseVersion }), ...(comments && { comments }) };
    saveDraft(signedOut ? null : browserStorage(), userId, entryId, draft);
  });
  // A sign-out seen after the session ended clears what was kept; keeping
  // again puts this tab's text back in its memory only.
  useEffect(() => {
    if (ended) keep();
  }, [ended, signedOut]);
}

// Lays a restore's changed fields over the form as it is now, so edits made
// while the notice was open stay. The form stays dirty against its saved defaults.
export function applyRestore(form: Pick<UseFormReturn<EntryFormValues>, 'getValues' | 'reset'>, changes: Partial<EntryFormValues>) {
  form.reset({ ...form.getValues(), ...changes }, { keepDefaultValues: true });
}

const COMMENTS = 'Comment text';

// A saved translation status leaves the form empty, so the entry's own one
// stands in for it; otherwise a status picked and autosaved here looks untouched.
const current = (form: Pick<UseFormReturn<EntryFormValues>, 'getValues'>, entry: Entry): EntryFormValues => {
  const values = form.getValues();
  return { ...values, translation_status: values.translation_status || entry.translation_status };
};

// Offers the values kept by useKeepDraftOnSessionEnd when the editor opens
// again, with a short list of what the editor changed. A field that someone
// else saved in the meantime is named up front. A field typed in here while the
// notice is open is named once a restore is pressed, because naming it at the
// first key would push the field away under the typing. Replacing either takes
// its own button.
export function RestoreDraftNotice({
  userId,
  entry,
  form,
  onRestore,
}: {
  userId: string;
  entry: Entry;
  form: Pick<UseFormReturn<EntryFormValues>, 'getValues'>;
  onRestore: (changes: Partial<EntryFormValues>, comments: CommentDrafts | null) => void;
}) {
  const [draft] = useState(() => readDraft(browserStorage(), userId, entry.id));
  const [opened] = useState(() => current(form, entry));
  const kept = useMemo(() => (draft ? planRestore(formValues(entry), draft, entry.version) : null), [draft, entry]);
  const [open, setOpen] = useState(kept !== null);
  const [asked, setAsked] = useState<string[]>([]);
  // Nothing worth offering: the kept copy has no use.
  useEffect(() => {
    if (!kept) removeDraft(browserStorage(), userId, entry.id);
  }, [kept, userId, entry.id]);
  useEffect(() => {
    if (!draft) return;
    const timer = setTimeout(
      () => {
        // Reading removes an expired copy, and leaves a newer one alone.
        readDraft(browserStorage(), userId, entry.id);
        setOpen(false);
      },
      draft.savedAt + DRAFT_TTL_MS + 1 - Date.now(),
    );
    return () => clearTimeout(timer);
  }, [draft, userId, entry.id]);
  if (!draft || !kept || !open) return null;

  const close = () => {
    removeDraft(browserStorage(), userId, entry.id);
    setOpen(false);
  };
  const named = [...new Set([...kept.conflicts, ...asked])];
  const restore = (replace: boolean) => {
    // A computer that slept past the deadline has not run the timer yet.
    if (Date.now() - draft.savedAt > DRAFT_TTL_MS) return close();
    const typed = typedSince(opened, current(form, entry), kept.replaceNewer);
    if (kept.comments && commentDrafts.typedOver(entry.id, kept.comments)) typed.push(COMMENTS);
    if (typed.some((label) => !named.includes(label))) return setAsked(typed);
    if (replace) onRestore(kept.replaceNewer, kept.comments);
    else onRestore(withoutFields(kept.keepNewer, typed), kept.comments && commentDrafts.keepTyped(entry.id, kept.comments));
    close();
  };
  return (
    <section className="ed-kept" aria-labelledby="kept-title">
      <h2 id="kept-title">Restore your unsaved changes</h2>
      <p>Your session ended before these edits were saved:</p>
      <ul>
        {kept.lines.map((line) => (
          <li key={line}>{line}</li>
        ))}
      </ul>
      {named.length > 0 && (
        <p role="alert">There are newer changes to {named.join(', ')}. Restoring your kept version replaces them.</p>
      )}
      <div className="ed-kept-actions">
        <Button size="sm" onClick={close}>
          Discard
        </Button>
        {named.length > 0 ? (
          <>
            <Button size="sm" onClick={() => restore(true)}>
              Restore and replace the newer
            </Button>
            {/* Last, where Restore was: a double click must not replace anything.
                Focus follows, since the pressed Restore is gone. */}
            <Button size="sm" variant="primary" autoFocus={asked.length > 0} onClick={() => restore(false)}>
              Restore, keep the newer {named.join(', ')}
            </Button>
          </>
        ) : (
          <Button size="sm" variant="primary" onClick={() => restore(true)}>
            Restore
          </Button>
        )}
      </div>
    </section>
  );
}

import { useEffect, useEffectEvent, useMemo, useState } from 'react';
import type { UseFormReturn } from 'react-hook-form';
import type { Profile } from '../api';
import type { ContentField } from '../content-model';
import type { Entry } from '../entries';
import { sessionState } from '../session-expiry';
import { Button } from '../ui/Button';
import { type CommentDrafts, commentDrafts } from './comment-drafts';
import { fieldValues } from './custom-fields';
import { browserStorage, DRAFT_TTL_MS, draftKey, type KeptCopy, newCopyId, planRestore, readDraftCopy, readDrafts, removeDraft, saveDraft, typedSince, withChanges, withoutFields } from './draft-store';
import { type EntryFormValues, formValues } from './form';

export type Unsaved = { base: EntryFormValues; baseVersion: number | undefined; values: EntryFormValues | null };

// Keeps the editor's unsaved values and comment text in this browser while the
// session is over, so a reload or a closed tab does not lose them. The page
// itself stays, so the copy goes once the same user is signed in again.
// onLeave stops the editor from sending anything as the next user.
export function useKeepDraftOnSessionEnd(user: Pick<Profile, 'id' | 'impersonation'> | undefined, entryId: string, unsaved: () => Unsaved, onLeave: () => void) {
  // Whoever opened the editor typed the text, also once the session query
  // already answers for the next user.
  const [author] = useState(user);
  const [page] = useState(() => sessionState.get().page);
  const [copyId] = useState(newCopyId);
  // Runs on the change itself, not after a render: another user's sign-in ends
  // this page in the same step.
  const follow = useEffectEvent(() => {
    const now = sessionState.get();
    if (now.page !== page) return onLeave();
    if (!author) return;
    // Nothing typed while viewing as someone else stays in the browser: the
    // administrator is not that user, and the copy would wait for them.
    if (author.impersonation) return removeDraft(browserStorage(), draftKey(author.id, entryId, copyId));
    if (!now.ended) return removeDraft(browserStorage(), draftKey(author.id, entryId, copyId));
    if (now.signedOut) return;
    const { base, baseVersion, values } = unsaved();
    const comments = commentDrafts.snapshot(entryId);
    if (!values && !comments) return;
    const kept = values && { ...values, translation_status: values.translation_status || base.translation_status };
    saveDraft(browserStorage(), author.id, entryId, copyId, { base, values: kept ?? base, ...(baseVersion !== undefined && { baseVersion }), ...(comments && { comments }) });
  });
  useEffect(() => sessionState.subscribe(() => follow()), []);
}

// Lays a restore's changed fields over the form as it is now, so edits made
// while the notice was open stay. The form stays dirty against its saved defaults.
export function applyRestore(form: Pick<UseFormReturn<EntryFormValues>, 'getValues' | 'reset'>, changes: Partial<EntryFormValues>) {
  form.reset(withChanges(form.getValues(), changes), { keepDefaultValues: true });
}

const COMMENTS = 'Comment text';

// A saved translation status leaves the form empty, so the entry's own one
// stands in for it; otherwise a status picked and autosaved here looks untouched.
const current = (form: Pick<UseFormReturn<EntryFormValues>, 'getValues'>, entry: Entry): EntryFormValues => {
  const values = form.getValues();
  return { ...values, translation_status: values.translation_status || entry.translation_status };
};

// The entry as the form holds it once saved, with the status the form leaves out.
export const savedForm = (entry: Entry, customFields: readonly ContentField[]): EntryFormValues => ({
  ...formValues(entry),
  fields: fieldValues(customFields, entry.fields),
  translation_status: entry.translation_status,
});

type NoticeProps = {
  userId: string;
  entry: Entry;
  customFields: readonly ContentField[];
  form: Pick<UseFormReturn<EntryFormValues>, 'getValues'>;
  onRestore: (changes: Partial<EntryFormValues>, comments: CommentDrafts | null) => void;
};

// Offers the copies kept by useKeepDraftOnSessionEnd when the editor opens
// again, one after the other: this tab's own, then those of other tabs.
export function RestoreDraftNotice({ userId, ...props }: NoticeProps) {
  const [copies] = useState(() => readDrafts(browserStorage(), userId, props.entry.id));
  const [done, setDone] = useState(0);
  const copy = copies[done];
  return copy ? <KeptCopyNotice key={copy.key} {...props} copy={copy} onDone={() => setDone(done + 1)} /> : null;
}

// One kept copy, with a short list of what the editor changed. A field that
// someone else saved in the meantime, or that differs in the form already, is
// named up front. A field typed in here while the notice is open is named once
// a restore is pressed, because naming it at the first key would push the
// field away under the typing. Replacing either takes its own button.
function KeptCopyNotice({ copy, entry, customFields, form, onRestore, onDone }: Omit<NoticeProps, 'userId'> & { copy: KeptCopy; onDone: () => void }) {
  const { draft, key, own } = copy;
  const [opened] = useState(() => current(form, entry));
  const kept = useMemo(() => planRestore(savedForm(entry, customFields), draft, customFields, entry.version), [draft, entry, customFields]);
  const typedOver = (since: EntryFormValues) => {
    if (!kept) return [];
    const typed = typedSince(since, current(form, entry), kept.replaceNewer, customFields);
    if (kept.comments && commentDrafts.typedOver(entry.id, kept.comments)) typed.push(COMMENTS);
    return typed;
  };
  // A copy restored just before this one is in the form, not saved yet.
  const [asked, setAsked] = useState(() => typedOver(savedForm(entry, customFields)));
  const close = () => {
    removeDraft(browserStorage(), key);
    onDone();
  };
  const expired = useEffectEvent(close);
  // Nothing worth offering, or too old: the kept copy has no use.
  useEffect(() => {
    if (!kept) return expired();
    const timer = setTimeout(() => expired(), draft.savedAt + DRAFT_TTL_MS + 1 - Date.now());
    return () => clearTimeout(timer);
  }, [draft, kept]);
  if (!kept) return null;

  const named = [...new Set([...kept.conflicts, ...asked])];
  const restore = (replace: boolean) => {
    const stored = readDraftCopy(browserStorage(), key);
    const freshPlan = stored && planRestore(savedForm(entry, customFields), stored, customFields, entry.version);
    if (!freshPlan) return close();
    const typed = typedSince(opened, current(form, entry), freshPlan.replaceNewer, customFields);
    if (freshPlan.comments && commentDrafts.typedOver(entry.id, freshPlan.comments)) typed.push(COMMENTS);
    if (typed.some((label) => !named.includes(label))) return setAsked([...asked, ...typed]);
    if (replace) onRestore(freshPlan.replaceNewer, freshPlan.comments);
    else onRestore(withoutFields(freshPlan.keepNewer, named, customFields), freshPlan.comments && commentDrafts.keepTyped(entry.id, freshPlan.comments));
    close();
  };
  return (
    <section className="ed-kept" aria-labelledby="kept-title">
      <h2 id="kept-title">Restore your unsaved changes</h2>
      <p>{own ? 'Your session ended before these edits were saved:' : 'Your session ended before these edits in another tab were saved:'}</p>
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

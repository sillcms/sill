import { useEffect, useEffectEvent, useState } from 'react';
import type { Entry } from '../entries';
import { useSessionState } from '../SessionDialogs';
import { Button } from '../ui/Button';
import { commentDrafts } from './comment-drafts';
import { browserStorage, type DraftInput, planRestore, readDraft, removeDraft, saveDraft } from './draft-store';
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

// Offers the values kept by useKeepDraftOnSessionEnd when the editor opens
// again, with a short list of what the editor changed. A field someone else
// saved in the meantime is named, and replacing it takes its own button.
export function RestoreDraftNotice({ userId, entry, onRestore }: { userId: string; entry: Entry; onRestore: (values: EntryFormValues, comments: ReturnType<typeof commentDrafts.snapshot>) => void }) {
  const [kept] = useState(() => {
    const draft = readDraft(browserStorage(), userId, entry.id);
    return draft ? planRestore(formValues(entry), draft) : null;
  });
  const [open, setOpen] = useState(kept !== null);
  // Nothing worth offering: the kept copy has no use.
  useEffect(() => {
    if (!kept) removeDraft(browserStorage(), userId, entry.id);
  }, [kept, userId, entry.id]);
  if (!kept || !open) return null;

  const close = () => {
    removeDraft(browserStorage(), userId, entry.id);
    setOpen(false);
  };
  const restore = (values: EntryFormValues) => {
    onRestore(values, kept.comments);
    close();
  };
  const conflicted = kept.conflicts.length > 0;
  return (
    <section className="ed-kept" aria-labelledby="kept-title">
      <h2 id="kept-title">Restore your unsaved changes</h2>
      <p>Your session ended before these edits were saved:</p>
      <ul>
        {kept.lines.map((line) => (
          <li key={line}>{line}</li>
        ))}
      </ul>
      {conflicted && (
        <p role="alert">
          Someone saved newer changes to {kept.conflicts.join(', ')} after you opened this entry. Restoring your version replaces them.
        </p>
      )}
      <div className="ed-kept-actions">
        <Button size="sm" onClick={close}>
          Discard
        </Button>
        {conflicted ? (
          <>
            <Button size="sm" onClick={() => restore(kept.keepNewer)}>
              Restore, keep the newer {kept.conflicts.join(', ')}
            </Button>
            <Button size="sm" variant="primary" onClick={() => restore(kept.replaceNewer)}>
              Restore and replace the newer
            </Button>
          </>
        ) : (
          <Button size="sm" variant="primary" onClick={() => restore(kept.replaceNewer)}>
            Restore
          </Button>
        )}
      </div>
    </section>
  );
}

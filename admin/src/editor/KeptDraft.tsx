import { useEffect, useEffectEvent, useState } from 'react';
import type { Entry } from '../entries';
import { useSessionState } from '../SessionDialogs';
import { Button } from '../ui/Button';
import { draftDiff, readDraft, removeDraft, saveDraft } from './draft-store';
import { type EntryFormValues, formValues } from './form';

// Keeps the editor's unsaved values in this browser once the session ends, so
// they survive signing in again, a reload or the sign-in page.
export function useKeepDraftOnSessionEnd(userId: string | undefined, entryId: string, unsaved: () => EntryFormValues | null) {
  const { ended } = useSessionState();
  const keep = useEffectEvent(() => {
    const values = unsaved();
    if (userId && values) saveDraft(localStorage, userId, entryId, values);
  });
  useEffect(() => {
    if (ended) keep();
  }, [ended]);
}

// Offers the values kept by useKeepDraftOnSessionEnd when the editor opens
// again, with a short list of what differs from the saved entry.
export function RestoreDraftNotice({ userId, entry, onRestore }: { userId: string; entry: Entry; onRestore: (values: EntryFormValues) => void }) {
  const [kept, setKept] = useState(() => {
    const draft = readDraft(localStorage, userId, entry.id);
    if (!draft) return null;
    const lines = draftDiff(formValues(entry), draft.values);
    return lines.length > 0 ? { values: draft.values, lines } : null;
  });
  // Nothing differs from the saved entry: the kept copy has no use.
  useEffect(() => {
    if (!kept) removeDraft(localStorage, userId, entry.id);
  }, [kept, userId, entry.id]);
  if (!kept) return null;

  const close = () => {
    removeDraft(localStorage, userId, entry.id);
    setKept(null);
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
      <div className="ed-kept-actions">
        <Button size="sm" onClick={close}>
          Discard
        </Button>
        <Button
          size="sm"
          variant="primary"
          onClick={() => {
            onRestore(kept.values);
            close();
          }}
        >
          Restore
        </Button>
      </div>
    </section>
  );
}

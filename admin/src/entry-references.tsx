import { useQueries, useQuery } from '@tanstack/react-query';
import { Link } from '@tanstack/react-router';
import { CornerDownLeft } from 'lucide-react';
import { errorText } from './api';
import { contentModelQuery, typeLabel } from './content-model';
import type { Entry } from './entries';
import { STAGES } from './entry-list';
import { countText, isLinked, type LinkedFrom, linkedFrom, type Reference, referencesQuery } from './references';
import { Button } from './ui/Button';
import { Dialog } from './ui/Overlay';
import './entry-references.css';

const STILL_INDEXING = 'Sill is still going through entries saved before its last update, so more may link here.';

function ReferenceList({ from, max = from.shown.length }: { from: LinkedFrom; max?: number }) {
  const { data: model } = useQuery(contentModelQuery);
  const rows = from.shown.slice(0, max);
  const more = from.total - rows.length;
  const hidden = countText(from.hidden);
  const about = (r: Reference) =>
    [r.type ? typeLabel(model, r.type) : 'Menu', r.lang, r.draft_only && 'only in its unpublished changes'].filter(Boolean).join(' · ');
  return (
    <>
      {rows.length > 0 && (
        <ul className="rf-list">
          {rows.map((r) => (
            <li key={r.id}>
              {r.kind === 'menu' ? (
                <Link to="/menus/$id" params={{ id: r.id }}>
                  {r.title}
                </Link>
              ) : (
                <Link to="/entries/$id" params={{ id: r.id }}>
                  {r.title || 'Untitled'}
                </Link>
              )}
              <span className="rf-sub">{about(r)}</span>
              {r.status && <span className={`ui-stage ui-stage-${STAGES[r.status].tone}`}>{STAGES[r.status].label}</span>}
            </li>
          ))}
        </ul>
      )}
      {more > 0 && <p className="rf-note">And {more} more.</p>}
      {hidden && <p className="rf-note">This includes {hidden} you can't open.</p>}
    </>
  );
}

// The "Referenced by" row of the entry's details.
export function ReferencedBy({ entry, id }: { entry: Entry; id: string }) {
  const references = useQuery(referencesQuery(entry));
  const from = references.data && linkedFrom(references.data);
  return (
    <dl className="ed-fgrid rf-row" id={id}>
      <dt>
        <CornerDownLeft size={16} aria-hidden />
        Referenced by
      </dt>
      <dd>
        {!from ? (
          <span className="ed-muted">{references.isError ? 'Could not check what links here.' : 'Loading…'}</span>
        ) : isLinked(from) ? (
          <details className="rf-more">
            <summary>{countText(from.all)}</summary>
            <ReferenceList from={from} />
            {!references.data?.complete && <p className="rf-note">{STILL_INDEXING}</p>}
          </details>
        ) : (
          <span className="ed-muted">{references.data?.complete ? 'No entry or menu links here' : STILL_INDEXING}</span>
        )}
      </dd>
    </dl>
  );
}

type Target = Pick<Entry, 'id' | 'slug' | 'title'>;

// Asks before entries go to the trash and names what links to them. Trashing
// can be undone, so a check that failed says so and leaves the choice open.
export function TrashDialog({ open, entries, onCancel, onConfirm }: { open: boolean; entries: readonly Target[]; onCancel: () => void; onConfirm: () => void }) {
  const checks = useQueries({ queries: entries.map((e) => ({ ...referencesQuery(e), enabled: open })) });
  const ids = entries.map((e) => e.id);
  const checking = checks.some((c) => c.isFetching);
  const failed = checks.filter((c) => c.isError);
  const indexing = checks.some((c) => c.data?.complete === false);
  const linked = entries.flatMap((entry, i) => {
    const page = checks[i]?.data;
    const from = page && linkedFrom(page, ids.filter((id) => id !== entry.id));
    return from && (isLinked(from) || from.checked) ? [{ entry, from }] : [];
  });
  const only = entries.length === 1 ? entries[0] : undefined;
  return (
    <Dialog
      open={open}
      onOpenChange={(next) => !next && onCancel()}
      size="sm"
      role="alertdialog"
      title={only ? `Move “${only.title || 'Untitled'}” to the trash?` : `Move ${entries.length} entries to the trash?`}
      description={only ? 'You can restore it for 30 days. After that it is deleted for good.' : 'You can restore them for 30 days. After that they are deleted for good.'}
      footer={
        <>
          <Button onClick={onCancel}>Cancel</Button>
          <Button variant="danger" disabled={checking} onClick={onConfirm}>
            Move to trash
          </Button>
        </>
      }
    >
      {checking ? (
        <p className="rf-note" role="status">
          Checking what links to {only ? 'it' : 'them'}…
        </p>
      ) : (
        <>
          {failed.length > 0 && (
            <div role="alert" className="rf-group">
              <p className="rf-note">
                Could not check what links to {only ? 'it' : `${failed.length} of them`}: {errorText(failed[0]?.error)}
              </p>
              <span>
                <Button size="sm" onClick={() => failed.forEach((c) => void c.refetch())}>
                  Check again
                </Button>
              </span>
            </div>
          )}
          {linked.map(({ entry, from }) => (
            <section key={entry.id} className="rf-group" aria-label={`What links to ${entry.title || 'Untitled'}`}>
              <h3 className="rf-h">
                {isLinked(from) ? `${from.checked ? 'At least ' : ''}${countText(from.all)} ${from.all.entries + from.all.menus === 1 ? 'links' : 'link'}` : 'More may link'} to{' '}
                {only ? 'it' : `“${entry.title || 'Untitled'}”`}
              </h3>
              <ReferenceList from={from} max={only ? 10 : 3} />
              {from.checked && (
                <p className="rf-note">
                  Only the first {from.checked.rows} of {from.checked.of} were checked against your selection.
                </p>
              )}
            </section>
          ))}
          {linked.length === 0 && failed.length === 0 && !indexing && <p className="rf-note">No {only ? '' : 'other '}entry or menu links to {only ? 'it' : 'them'}.</p>}
          {indexing && <p className="rf-note">{STILL_INDEXING}</p>}
        </>
      )}
    </Dialog>
  );
}

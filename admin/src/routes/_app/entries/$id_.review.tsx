import { useMutation, useQuery, useQueryClient, useSuspenseQuery } from '@tanstack/react-query';
import { createFileRoute, Link } from '@tanstack/react-router';
import { CircleCheck } from 'lucide-react';
import { useState } from 'react';
import { ApiError, errorText } from '../../../api';
import { contentModelQuery, typeLabel } from '../../../content-model';
import { type Entry, entryKeys, entryQuery } from '../../../entries';
import { RequestChangesDialog } from '../../../editor/ReviewDialog';
import { fileName, reviewBadge } from '../../../editor/view';
import { approveReview, requestChanges, type Review } from '../../../review';
import { bodyComparison, coverChanged, scalarComparisons } from '../../../review-screen';
import { showToast } from '../../../toast';
import { Button } from '../../../ui/Button';
import { cx } from '../../../ui/cx';
import { Card, Page, PageHeader } from '../../../ui/Page';
import '../../../review-screen.css';

export const Route = createFileRoute('/_app/entries/$id_/review')({
  loader: ({ context, params }) => context.queryClient.query(entryQuery(params.id)),
  component: ReviewPage,
});

function ReviewPage() {
  const { id } = Route.useParams();
  const { data: entry } = useSuspenseQuery({ ...entryQuery(id), staleTime: 'static' });
  return <ReviewScreen entry={entry} />;
}

function ReviewScreen({ entry }: { entry: Entry }) {
  const queryClient = useQueryClient();
  const { data: model } = useQuery(contentModelQuery);
  const [requesting, setRequesting] = useState(false);
  const [stale, setStale] = useState(false);
  const review = reviewBadge(entry.review_state);
  const canDecide = entry.can_decide_review === true && typeof entry.version === 'number';
  const canApprove = canDecide && entry.review_state !== 'approved';

  function applyReview(next: Review) {
    queryClient.setQueryData<Entry>(entryKeys.detail(entry.id), (prev) => {
      if (!prev) return prev;
      const updated: Entry = { ...prev, review_state: next.review_state, review_note: next.review_note };
      if (next.review_state === 'changes_requested') updated.can_decide_review = false;
      return updated;
    });
    void queryClient.invalidateQueries({ queryKey: entryKeys.detail(entry.id), exact: true });
    void queryClient.invalidateQueries({ queryKey: entryKeys.lists() });
  }

  const approve = useMutation({
    mutationFn: () => {
      if (typeof entry.version !== 'number') throw new Error('This server does not track entry versions; reload and try again.');
      return approveReview(entry.id, entry.version, entry.terms_version);
    },
    meta: { errorToast: false },
    onSuccess: (next) => {
      setStale(false);
      applyReview(next);
    },
    onError: (err) => {
      if (err instanceof ApiError && err.status === 409 && err.problem.code === 'stale_version') {
        setStale(true);
      } else if (err instanceof ApiError && err.status === 403) {
        showToast('You may not approve this round of review.');
      } else {
        showToast(`Not approved: ${errorText(err)}`);
      }
    },
  });

  async function sendChanges(note: string) {
    const next = await requestChanges(entry.id, note);
    setRequesting(false);
    applyReview(next);
  }

  async function reload() {
    await queryClient.fetchQuery({ ...entryQuery(entry.id), staleTime: 0 });
    setStale(false);
  }

  return (
    <Page label={`Review ${entry.title || 'Untitled'}`}>
      <PageHeader
        title={<span className="rv-title">Review: {entry.title || 'Untitled'}</span>}
        sub={`${typeLabel(model, entry.type)} · /${entry.slug}`}
        actions={
          <div className="rv-actions">
            <Link to="/entries/$id" params={{ id: entry.id }} className="ui-btn rv-edit">
              Open editor
            </Link>
            {canDecide && (
              <>
                <Button onClick={() => setRequesting(true)}>Request changes</Button>
                {canApprove && (
                  <Button variant="success" onClick={() => approve.mutate()} disabled={approve.isPending} aria-busy={approve.isPending}>
                    <CircleCheck size={16} aria-hidden />
                    Approve
                  </Button>
                )}
              </>
            )}
          </div>
        }
      />

      <div className="rv-state" aria-live="polite">
        {review ? <span className={`ui-stage ui-stage-${review.tone}`}>{review.label}</span> : <span>No review round is open.</span>}
        {entry.reviewer_name && <span>Reviewer: {entry.reviewer_name}</span>}
        {entry.review_note && <span className="rv-state-note">Note: “{entry.review_note}”</span>}
      </div>

      {stale && (
        <div className="pg-alert rv-stale" role="alert">
          <p>This entry changed after you opened it. Reload to see the latest version, then approve.</p>
          <Button
            size="sm"
            onClick={() => {
              void reload().catch((err) => showToast(`Could not reload: ${errorText(err)}`));
            }}
          >
            Reload
          </Button>
        </div>
      )}

      <Card
        title="Fields"
        description={
          entry.live
            ? 'Compared with the published version. Removed text is struck through; added text is underlined.'
            : 'This entry has no published version, so its draft is shown without change marks.'
        }
      >
        <div className="rv-fields">
          {scalarComparisons(entry).map((field) => (
            <section key={field.id} className={cx('rv-field', field.changed && 'rv-field-changed')}>
              <div className="rv-field-h">
                <h3>{field.label}</h3>
                {field.changed && <span className="rv-changed">Changed</span>}
              </div>
              <p className="rv-value rv-diff">
                <InlineParts parts={field.parts} />
              </p>
            </section>
          ))}
          <CoverField entry={entry} />
        </div>
      </Card>

      <Card title="Body" description={entry.live ? 'Compared with the published version.' : 'The draft body.'}>
        <BodyRows entry={entry} />
      </Card>

      <RequestChangesDialog open={requesting} onOpenChange={setRequesting} onSend={sendChanges} />
    </Page>
  );
}

function InlineParts({ parts }: { parts: ReturnType<typeof scalarComparisons>[number]['parts'] }) {
  if (!parts.some((part) => part.text !== '')) return <span className="rv-empty">Not set</span>;
  return (
    <>
      {parts.map((part, i) => {
        if (part.op === 'add') return <ins key={i}>{part.text}</ins>;
        if (part.op === 'del') return <del key={i}>{part.text}</del>;
        return <span key={i}>{part.text}</span>;
      })}
    </>
  );
}

function CoverField({ entry }: { entry: Entry }) {
  const changed = coverChanged(entry);
  return (
    <section className={cx('rv-field', changed && 'rv-field-changed')}>
      <div className="rv-field-h">
        <h3>Cover</h3>
        {changed && <span className="rv-changed">Changed</span>}
      </div>
      {changed ? (
        <div className="rv-cover-grid">
          <div>
            <span className="rv-cover-label">Live</span>
            <CoverValue cover={entry.live?.cover} />
          </div>
          <div>
            <span className="rv-cover-label">In review</span>
            <CoverValue cover={entry.cover} />
          </div>
        </div>
      ) : (
        <div className="rv-cover-one">
          <CoverValue cover={entry.cover} />
        </div>
      )}
    </section>
  );
}

function CoverValue({ cover }: { cover: { url: string; alt: string } | undefined }) {
  if (!cover) return <span className="rv-empty">No cover</span>;
  return (
    <span className="rv-cover">
      <img src={cover.url} alt="" />
      <span className="rv-cover-name">{cover.alt || fileName(cover.url)}</span>
    </span>
  );
}

function BodyRows({ entry }: { entry: Entry }) {
  const rows = bodyComparison(entry);
  if (rows.length === 0) return <p className="rv-empty">No body content.</p>;
  return (
    <div className="rv-body rv-diff">
      {rows.map((row, i) => {
        if (row.op === 'add') {
          return (
            <p key={i} className="rv-body-add">
              <ins>{row.text}</ins>
            </p>
          );
        }
        if (row.op === 'del') {
          return (
            <p key={i} className="rv-body-del">
              <del>{row.text}</del>
            </p>
          );
        }
        if (row.op === 'change') {
          const marked = row.parts.some((part) => part.op !== 'same');
          return (
            <p key={i} className="rv-body-change">
              <InlineParts parts={row.parts} />
              {!marked && <span className="rv-changed rv-block-flag">Block changed</span>}
            </p>
          );
        }
        return <p key={i}>{row.text}</p>;
      })}
    </div>
  );
}

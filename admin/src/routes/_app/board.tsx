import { useQuery, useQueryClient } from '@tanstack/react-query';
import { createFileRoute, Link } from '@tanstack/react-router';
import { GripVertical } from 'lucide-react';
import { type DragEvent, useState } from 'react';
import {
  boardDraftFilters,
  boardPublishedFilters,
  boardReviewFilters,
  newestFirst,
  publishedWithinWeek,
  REVIEW_LABELS,
} from '../../board';
import { type Entry, entryKeys, entryListQuery } from '../../entries';
import { formatDate } from '../../format';
import { invalidateEntryWrites } from '../../nav';
import { submitReview } from '../../review';
import { useContentLanguage } from '../../shell/Shell';
import { SendForReviewDialog } from '../../editor/ReviewDialog';
import { Badge, type BadgeTone } from '../../ui/Badge';
import { IconButton } from '../../ui/Button';
import { cx } from '../../ui/cx';
import { EmptyState, LoadError, Page, PageHeader } from '../../ui/Page';
import '../../board.css';

export const Route = createFileRoute('/_app/board')({
  component: BoardPage,
});

const DRAG_TYPE = 'application/x-sill-entry';

function reviewTone(state: NonNullable<Entry['review_state']>): BadgeTone {
  switch (state) {
    case 'approved':
      return 'ok';
    case 'changes_requested':
    case 'approval_outdated':
      return 'warn';
    case 'in_review':
      return 'vio';
    case 'draft':
      return 'info';
  }
}

function cardBadge(entry: Entry): { tone: BadgeTone; label: string } {
  const state = entry.review_state ?? 'draft';
  if (entry.status === 'published' && state === 'draft') {
    return entry.has_draft ? { tone: 'info', label: 'Draft changes' } : { tone: 'ok', label: 'Published' };
  }
  return { tone: reviewTone(state), label: REVIEW_LABELS[state] };
}

function BoardPage() {
  const queryClient = useQueryClient();
  const lang = useContentLanguage();
  const draft = useQuery(entryListQuery(boardDraftFilters(lang)));
  const inReview = useQuery(entryListQuery(boardReviewFilters('in_review', lang)));
  const changesRequested = useQuery(entryListQuery(boardReviewFilters('changes_requested', lang)));
  const approved = useQuery(entryListQuery(boardReviewFilters('approved', lang)));
  const approvalOutdated = useQuery(entryListQuery(boardReviewFilters('approval_outdated', lang)));
  const published = useQuery(entryListQuery(boardPublishedFilters(lang)));
  const reviewParts = [inReview, changesRequested, approved, approvalOutdated];
  const [draggingId, setDraggingId] = useState<string | null>(null);
  const [overReview, setOverReview] = useState(false);
  const [sendEntry, setSendEntry] = useState<Entry | null>(null);
  const draftEntries = draft.data?.data ?? [];
  const now = new Date();
  const columns = [
    {
      id: 'draft',
      label: 'Draft',
      entries: draftEntries,
      pending: draft.isPending,
      error: draft.isError,
      retry: () => void draft.refetch(),
    },
    {
      id: 'in-review',
      label: 'In review',
      entries: newestFirst(reviewParts.flatMap((part) => part.data?.data ?? [])),
      pending: reviewParts.some((part) => part.isPending),
      error: reviewParts.some((part) => part.isError),
      retry: () => {
        for (const part of reviewParts) void part.refetch();
      },
    },
    {
      id: 'published',
      label: 'Published',
      entries: publishedWithinWeek(published.data?.data ?? [], now),
      pending: published.isPending,
      error: published.isError,
      retry: () => void published.refetch(),
    },
  ];

  function startDrag(event: DragEvent<HTMLElement>, entry: Entry) {
    event.dataTransfer.effectAllowed = 'move';
    event.dataTransfer.setData(DRAG_TYPE, entry.id);
    event.dataTransfer.setData('text/plain', entry.title);
    setDraggingId(entry.id);
  }

  function dropOnReview(event: DragEvent<HTMLElement>) {
    event.preventDefault();
    const id = event.dataTransfer.getData(DRAG_TYPE) || draggingId;
    const entry = draftEntries.find((item) => item.id === id);
    setDraggingId(null);
    setOverReview(false);
    if (entry) setSendEntry(entry);
  }

  return (
    <Page className="bd">
      <PageHeader title="Editorial board" sub="Drafts, review rounds and entries published in the last 7 days." />
      <div className="bd-cols">
        {columns.map((column) => (
          <section
            key={column.id}
            className={cx('bd-col', column.id === 'in-review' && overReview && 'bd-col-over')}
            aria-labelledby={`bd-${column.id}`}
            {...(column.id === 'in-review'
              ? {
                  onDragOver: (event: DragEvent<HTMLElement>) => {
                    if (!draggingId) return;
                    event.preventDefault();
                    event.dataTransfer.dropEffect = 'move';
                    setOverReview(true);
                  },
                  onDragLeave: (event: DragEvent<HTMLElement>) => {
                    const next = event.relatedTarget;
                    if (!(next instanceof Node) || !event.currentTarget.contains(next)) setOverReview(false);
                  },
                  onDrop: dropOnReview,
                }
              : {})}
          >
            <header className="bd-col-h">
              <h2 id={`bd-${column.id}`}>{column.label}</h2>
              <span className="bd-count">{column.entries.length}</span>
            </header>
            {column.pending ? (
              <p className="bd-state">Loading…</p>
            ) : column.error ? (
              <LoadError what={column.label.toLowerCase()} onRetry={column.retry} />
            ) : column.entries.length === 0 ? (
              <EmptyState title={`No ${column.label.toLowerCase()} entries`} />
            ) : (
              <div className="bd-cards">
                {column.entries.map((entry) => (
                  <BoardCard
                    key={entry.id}
                    entry={entry}
                    movable={column.id === 'draft'}
                    dragging={entry.id === draggingId}
                    onDragStart={startDrag}
                    onDragEnd={() => {
                      setDraggingId(null);
                      setOverReview(false);
                    }}
                    onMove={() => setSendEntry(entry)}
                  />
                ))}
              </div>
            )}
          </section>
        ))}
      </div>

      <SendForReviewDialog
        open={sendEntry !== null}
        onOpenChange={(open) => {
          if (!open) setSendEntry(null);
        }}
        current={sendEntry?.reviewer_id && sendEntry.reviewer_name ? { id: sendEntry.reviewer_id, name: sendEntry.reviewer_name } : null}
        onSend={async (values) => {
          if (!sendEntry) return;
          await submitReview(sendEntry.id, {
            ...(values.reviewer_id && { reviewer_id: values.reviewer_id }),
            ...(values.note.trim() && { note: values.note }),
          });
          invalidateEntryWrites(queryClient);
          void queryClient.invalidateQueries({ queryKey: entryKeys.detail(sendEntry.id), exact: true });
          setSendEntry(null);
        }}
      />
    </Page>
  );
}

function BoardCard({
  entry,
  movable,
  dragging,
  onDragStart,
  onDragEnd,
  onMove,
}: {
  entry: Entry;
  movable: boolean;
  dragging: boolean;
  onDragStart: (event: DragEvent<HTMLElement>, entry: Entry) => void;
  onDragEnd: () => void;
  onMove: () => void;
}) {
  const badge = cardBadge(entry);
  return (
    <article
      className={cx('bd-card', movable && 'bd-card-movable', dragging && 'bd-card-dragging')}
      {...(movable
        ? {
            draggable: true,
            onDragStart: (event: DragEvent<HTMLElement>) => onDragStart(event, entry),
            onDragEnd,
          }
        : {})}
    >
      <header className="bd-card-h">
        <h3>
          <Link to="/entries/$id" params={{ id: entry.id }} draggable={false}>
            {entry.title}
          </Link>
        </h3>
        {movable && (
          <IconButton
            label={`Move ${entry.title} to In review`}
            className="bd-move"
            onClick={onMove}
          >
            <GripVertical size={16} className="ui-icon" aria-hidden />
          </IconButton>
        )}
      </header>
      <div className="bd-card-meta">
        <Badge tone={badge.tone}>{badge.label}</Badge>
        <span className="bd-lang">{entry.lang.toUpperCase()}</span>
      </div>
      <dl className="bd-facts">
        <div>
          <dt>Editor</dt>
          <dd>{entry.editor_name ?? 'Unassigned'}</dd>
        </div>
        <div>
          <dt>Reviewer</dt>
          <dd>{entry.reviewer_name ?? 'Unassigned'}</dd>
        </div>
        <div>
          <dt>Due date</dt>
          <dd>{entry.due_at ? formatDate(entry.due_at) : 'No due date'}</dd>
        </div>
      </dl>
    </article>
  );
}

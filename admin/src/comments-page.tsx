import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Link } from '@tanstack/react-router';
import { Check, Eye, Mail, MoreHorizontal, Trash2, TriangleAlert } from 'lucide-react';
import { useEffect, useRef, useState } from 'react';
import { z } from 'zod';
import { ApiError, errorText, sessionQuery } from './api';
import { can } from './capabilities';
import {
  COMMENT_PAGE_SIZE,
  COMMENT_STATES,
  type Comment,
  type CommentState,
  commentEmailCountsQuery,
  commentListQuery,
  commentQuery,
  deleteCommentsByEmail,
  invalidateCommentWrites,
  moderateComment,
  moderateComments,
} from './comments';
import { entryListQuery, entryQuery } from './entries';
import { formatDateTime } from './format';
import { siteQuery } from './nav';
import { showToast } from './toast';
import { FilterPill } from './ui/Badge';
import { Button, IconButton } from './ui/Button';
import { Checkbox } from './ui/Choice';
import { Field, Input } from './ui/Field';
import { Menu, MenuItem, MenuRadioGroup, MenuRadioItem, MenuSeparator } from './ui/Menu';
import { Dialog, DialogClose } from './ui/Overlay';
import { EmptyState, Page, PageHeader, SkeletonRows, Toolbar } from './ui/Page';
import { Pagination, Table } from './ui/Table';
import { Tabs } from './ui/Tabs';
import './screens.css';

export const CommentSearch = z.object({
  tab: z.enum(COMMENT_STATES).default('pending').catch('pending'),
  page: z.number().int().positive().default(1).catch(1),
  lang: z.string().min(1).optional().catch(undefined),
  entry: z.uuid().optional().catch(undefined),
});
export type CommentSearchValues = z.infer<typeof CommentSearch>;
type SearchUpdater = (previous: CommentSearchValues) => CommentSearchValues;
type OnSearch = (updater: SearchUpdater, options?: { replace: boolean }) => void;

const EMPTY_ROWS: Comment[] = [];
const CONFLICT_MESSAGE = 'A comment changed while you worked. The list was reloaded.';
const CONFLICT_STALE = 'A comment changed while you worked. The list could not be reloaded: reload the page.';

const ACTION_LABELS: Record<Exclude<CommentState, 'pending'>, string> = {
  approved: 'Approve',
  spam: 'Mark as spam',
  trash: 'Move to trash',
};
const ACTION_DONE: Record<Exclude<CommentState, 'pending'>, string> = {
  approved: 'approved',
  spam: 'marked as spam',
  trash: 'moved to trash',
};
const ACTIONS = ['approved', 'spam', 'trash'] as const;
type ActionState = (typeof ACTIONS)[number];

function actionsFor(state: CommentState): ActionState[] {
  return ACTIONS.filter((action) => action !== state);
}

function commentCount(count: number): string {
  return count === 1 ? '1 comment' : `${count} comments`;
}

function excerpt(body: string): string {
  const flat = body.replace(/\s+/g, ' ').trim();
  const letters = [...flat];
  return letters.length <= 140 ? flat : `${letters.slice(0, 140).join('')}…`;
}

function EntryName({ comment }: { comment: Comment }) {
  if (comment.entry.restricted) return <span>An entry you may not open</span>;
  return (
    <Link to="/entries/$id" params={{ id: comment.entry_id }} className="cm-entry">
      {comment.entry.title}
    </Link>
  );
}

function entryPlace({ entry }: Comment): string {
  return entry.restricted ? entry.lang : `${entry.lang} · /${entry.slug}`;
}

export function CommentsModeration({
  search,
  onSearch,
}: {
  search: CommentSearchValues;
  onSearch: OnSearch;
}) {
  const queryClient = useQueryClient();
  const session = useQuery(sessionQuery);
  const site = useQuery(siteQuery);
  const allowed = can(session.data, 'comments:moderate');
  // The exact address stays in this component alone: it must never become part
  // of the address bar or the browser history.
  const [email, setEmail] = useState<string | undefined>();
  const filters = { ...search, state: search.tab, email };
  const list = useQuery({ ...commentListQuery(filters), placeholderData: keepPreviousData, enabled: allowed });
  const rows = list.data?.data ?? EMPTY_ROWS;
  const [selected, setSelected] = useState<string[]>([]);
  const selectedRows = rows.filter((comment) => selected.includes(comment.id));
  const [openedId, setOpenedId] = useState<string | null>(null);
  const openedSeed = rows.find((comment) => comment.id === openedId);
  const [deletingEmail, setDeletingEmail] = useState<{ email: string; index: number } | null>(null);
  const [announcement, setAnnouncement] = useState({ id: 0, text: '' });
  const [focusAfter, setFocusAfter] = useState<{ index: number; id: number } | null>(null);
  const openButtons = useRef(new Map<string, HTMLButtonElement>());
  const tabsBox = useRef<HTMLDivElement>(null);

  const entryFilterEnabled = Boolean(search.entry && can(session.data, 'entries:read'));
  const chosenEntry = useQuery({ ...entryQuery(search.entry ?? ''), enabled: allowed && entryFilterEnabled });
  const chosenEntryTitle = rows.find((comment) => comment.entry_id === search.entry)?.entry.title ?? chosenEntry.data?.title;

  function setFilter(patch: Partial<CommentSearchValues>) {
    setSelected([]);
    onSearch((previous) => ({ ...previous, ...patch, page: 1 }));
  }

  function say(text: string) {
    setAnnouncement((now) => ({ id: now.id + 1, text }));
  }

  async function refreshComments() {
    await invalidateCommentWrites(queryClient);
  }

  function focusIndex(index: number) {
    setFocusAfter((now) => ({ index, id: (now?.id ?? 0) + 1 }));
  }

  async function conflicted() {
    // Without a connection the reload waits, and the query keeps its old success.
    const answers = () => queryClient.getQueryState(commentListQuery(filters).queryKey)?.dataUpdateCount ?? 0;
    const before = answers();
    await refreshComments();
    const reloaded = answers() > before;
    const message = reloaded ? CONFLICT_MESSAGE : CONFLICT_STALE;
    say(message);
    showToast(message);
  }

  const moderateOne = useMutation({
    mutationFn: ({ comment, state }: { comment: Comment; state: ActionState; index: number }) =>
      moderateComment(comment.id, state, comment.version),
    meta: { errorToast: false },
    onSuccess: (updated, variables) => {
      queryClient.setQueryData(commentQuery(updated.id).queryKey, updated);
      void finishOne(variables);
    },
    onError: (error) => {
      void failWrite(error);
    },
  });

  const bulk = useMutation({
    mutationFn: ({ items, state }: { items: { id: string; version: number }[]; state: ActionState; firstIndex: number }) =>
      moderateComments(items, state),
    meta: { errorToast: false },
    onSuccess: (result, variables) => {
      void finishBulk(variables, result.changed);
    },
    onError: (error) => {
      void failWrite(error);
    },
  });

  async function failWrite(error: unknown) {
    if (error instanceof ApiError && error.status === 409) {
      await conflicted();
      return;
    }
    showToast(errorText(error));
  }

  async function finishOne({ comment, state, index }: { comment: Comment; state: ActionState; index: number }) {
    const message = `Comment ${ACTION_DONE[state]}.`;
    say(message);
    showToast(message);
    setOpenedId(null);
    setSelected((now) => now.filter((id) => id !== comment.id));
    await refreshComments();
    focusIndex(index);
  }

  async function finishBulk({ state, firstIndex }: { items: { id: string; version: number }[]; state: ActionState; firstIndex: number }, changed: number) {
    const message = `${commentCount(changed)} ${ACTION_DONE[state]}.`;
    say(message);
    showToast(message);
    setOpenedId(null);
    setSelected([]);
    await refreshComments();
    focusIndex(firstIndex);
  }

  async function finishDelete(deleted: number, index: number) {
    const message = `Deleted ${commentCount(deleted)} from this address.`;
    say(message);
    showToast(message);
    setDeletingEmail(null);
    setOpenedId(null);
    setSelected([]);
    await refreshComments();
    focusIndex(index);
  }

  useEffect(() => {
    const visible = new Set(rows.map((comment) => comment.id));
    setSelected((now) => {
      const next = now.filter((id) => visible.has(id));
      return next.length === now.length ? now : next;
    });
  }, [rows]);

  // Moderating the last page empties it, so the list moves to the page before.
  const lastPage = Math.max(1, Math.ceil((list.data?.total ?? 0) / COMMENT_PAGE_SIZE));
  const pastEnd = list.data !== undefined && !list.isPlaceholderData && search.page > lastPage;
  useEffect(() => {
    if (pastEnd) onSearch((previous) => ({ ...previous, page: lastPage }), { replace: true });
  }, [pastEnd, lastPage, onSearch]);

  useEffect(() => {
    if (!focusAfter) return;
    const target = rows.length > 0 ? rows[Math.min(focusAfter.index, rows.length - 1)] : undefined;
    const button = target ? openButtons.current.get(target.id) : undefined;
    if (button) button.focus();
    else {
      const tabs = tabsBox.current?.querySelectorAll<HTMLElement>('[role="tab"]') ?? [];
      const current = [...tabs].find((tab) => tab.getAttribute('aria-selected') === 'true') ?? tabs[0];
      current?.focus();
    }
    setFocusAfter(null);
  }, [focusAfter, rows]);

  function select(ids: readonly string[], on: boolean) {
    const changing = new Set(ids);
    setSelected((now) => (on ? [...new Set([...now, ...ids])] : now.filter((id) => !changing.has(id))));
  }

  function moderate(comment: Comment, state: ActionState, index: number) {
    moderateOne.mutate({ comment, state, index });
  }

  function moderateSelection(state: ActionState) {
    const items = selectedRows.map(({ id, version }) => ({ id, version }));
    const firstIndex = rows.findIndex((comment) => comment.id === selectedRows[0]?.id);
    bulk.mutate({ items, state, firstIndex: Math.max(0, firstIndex) });
  }

  function askDeleteByEmail(comment: Comment, index: number) {
    if (comment.email) setDeletingEmail({ email: comment.email, index });
  }

  if (session.data && !allowed) {
    return (
      <Page className="cm">
        <PageHeader title="Comments" sub="Moderate what visitors write under your entries." />
        <p className="pg-alert" role="alert">
          Your role cannot moderate comments.
        </p>
      </Page>
    );
  }

  const busy = moderateOne.isPending || bulk.isPending;
  // Until the answer arrives the table shows the rows of the filter before.
  const oldRows = list.isPlaceholderData;
  const allOnPage = rows.length > 0 && rows.every((comment) => selected.includes(comment.id));
  const someOnPage = rows.some((comment) => selected.includes(comment.id));
  const total = list.data?.total ?? 0;
  const loadMessage = session.data && !allowed ? 'Your role cannot moderate comments.' : 'Could not load comments.';

  return (
    <Page className="cm">
      <PageHeader title="Comments" sub="Moderate what visitors write under your entries." />
      <div ref={tabsBox}>
        <Tabs
          label="Comment states"
          value={search.tab}
          onValueChange={(value) => {
            const tab = COMMENT_STATES.find((state) => state === value) ?? 'pending';
            setFilter({ tab });
          }}
          tabs={[
            { value: 'pending', label: 'Pending' },
            { value: 'approved', label: 'Approved' },
            { value: 'spam', label: 'Spam' },
            { value: 'trash', label: 'Trash' },
          ]}
        />
      </div>

      <Toolbar>
        <EmailFilter value={email} onCommit={(next) => {
            setEmail(next);
            setSelected([]);
            onSearch((previous) => ({ ...previous, page: 1 }));
          }} />
        <Menu
          label="Language"
          trigger={<FilterPill label="Language" {...(search.lang && { value: site.data?.languages.find((l) => l.code === search.lang)?.name ?? search.lang })} />}
        >
          <MenuRadioGroup label="Language" value={search.lang ?? ''} onValueChange={(value) => setFilter({ lang: value || undefined })}>
            <MenuRadioItem value="">Every language</MenuRadioItem>
            {(site.data?.languages ?? []).map((language) => (
              <MenuRadioItem key={language.code} value={language.code}>
                {language.name}
              </MenuRadioItem>
            ))}
          </MenuRadioGroup>
        </Menu>
        <EntryFilter
          entryId={search.entry}
          entryTitle={chosenEntryTitle}
          lang={search.lang}
          enabled={allowed && can(session.data, 'entries:read')}
          onPick={(entry) => setFilter({ entry })}
          onClear={() => setFilter({ entry: undefined })}
        />
      </Toolbar>

      {selectedRows.length > 0 && (
        <div className="tm-selbar" role="toolbar" aria-label="Bulk actions">
          <span className="ui-num">{selectedRows.length} selected</span>
          <span className="tm-grow" />
          {busy && <span aria-live="polite">Working…</span>}
          {actionsFor(search.tab).map((state) => (
            <Button key={state} size="sm" busy={busy} onClick={() => moderateSelection(state)}>
              {ACTION_LABELS[state]}
            </Button>
          ))}
          <Button size="sm" variant="ghost" busy={busy} onClick={() => setSelected([])}>
            Clear
          </Button>
        </div>
      )}

      {list.isError && !list.data ? (
        <div className="ui-tbl-wrap">
          <div className="pg-empty" role="alert">
            <p className="pg-empty-t">{loadMessage}</p>
          </div>
        </div>
      ) : (
        <div className="pg-tbl pg-wide pg-stack">
          <Table label="Comments">
            <thead>
              <tr>
                <th className="tm-ck">
                  <Checkbox
                    checked={allOnPage}
                    indeterminate={someOnPage && !allOnPage}
                    disabled={rows.length === 0 || oldRows}
                    onCheckedChange={(on) => select(rows.map((comment) => comment.id), on)}
                  >
                    <span className="ui-sr">Select all on this page</span>
                  </Checkbox>
                </th>
                <th scope="col">Comment</th>
                <th scope="col">Entry</th>
                <th scope="col">Time</th>
                <th scope="col" className="pg-act">
                  <span className="ui-sr">Actions</span>
                </th>
              </tr>
            </thead>
            <tbody aria-busy={oldRows}>
              {list.isPending && <SkeletonRows cols={5} />}
              {rows.map((comment, index) => (
                <tr key={comment.id} aria-selected={selected.includes(comment.id)}>
                  <td className="tm-ck">
                    <Checkbox checked={selected.includes(comment.id)} disabled={oldRows} onCheckedChange={(on) => select([comment.id], on)}>
                      <span className="ui-sr">Select comment by {comment.name}</span>
                    </Checkbox>
                  </td>
                  <td className="tm-name">
                    <button
                      type="button"
                      className="cm-open"
                      disabled={oldRows}
                      ref={(node) => {
                        if (node) openButtons.current.set(comment.id, node);
                        else openButtons.current.delete(comment.id);
                      }}
                      onClick={() => setOpenedId(comment.id)}
                    >
                      <span className="cm-name" dir="auto">{comment.name}</span>
                      <span className="cm-excerpt" dir="auto">{excerpt(comment.body)}</span>
                    </button>
                  </td>
                  <td data-label="Entry">
                    <EntryName comment={comment} />
                    <span className="pg-sub">{entryPlace(comment)}</span>
                  </td>
                  <td data-label="Time">
                    <time dateTime={comment.created_at}>{formatDateTime(comment.created_at)}</time>
                  </td>
                  <td className="pg-act">
                    <Menu
                      label={`Actions for comment by ${comment.name}`}
                      trigger={
                        <IconButton label={`Actions for comment by ${comment.name}`} disabled={oldRows}>
                          <MoreHorizontal size={16} aria-hidden />
                        </IconButton>
                      }
                    >
                      <MenuItem icon={<Eye size={16} className="ui-icon" aria-hidden />} onClick={() => setOpenedId(comment.id)}>
                        Open
                      </MenuItem>
                      {actionsFor(comment.state).map((state) => (
                        <MenuItem
                          key={state}
                          icon={state === 'approved' ? <Check size={16} className="ui-icon" aria-hidden /> : state === 'spam' ? <TriangleAlert size={16} className="ui-icon" aria-hidden /> : <Trash2 size={16} className="ui-icon" aria-hidden />}
                          onClick={() => moderate(comment, state, index)}
                        >
                          {ACTION_LABELS[state]}
                        </MenuItem>
                      ))}
                      {comment.email && (
                        <>
                          <MenuSeparator />
                          <MenuItem danger icon={<Trash2 size={16} className="ui-icon" aria-hidden />} onClick={() => askDeleteByEmail(comment, index)}>
                            Delete everything from this address…
                          </MenuItem>
                        </>
                      )}
                    </Menu>
                  </td>
                </tr>
              ))}
            </tbody>
          </Table>
          {!list.isPending && rows.length === 0 && <EmptyState title="No comments match." />}
        </div>
      )}

      {list.data && total > 0 && (
        <Pagination
          page={Math.min(search.page, lastPage)}
          perPage={COMMENT_PAGE_SIZE}
          total={total}
          compact
          disabled={oldRows}
          onPageChange={(page) => {
            setSelected([]);
            onSearch((previous) => ({ ...previous, page }));
          }}
        />
      )}
      {list.isError && list.data && (
        <p className="pg-alert" role="alert">
          The list could not be reloaded, so it may be out of date. Reload the page.
        </p>
      )}
      <p className="ui-sr" role="status" key={announcement.id}>
        {announcement.text}
      </p>

      {openedId && openedSeed && (
        <CommentDetail
          id={openedId}
          seed={openedSeed}
          busy={busy}
          onClose={() => setOpenedId(null)}
          onAction={(comment, state) => moderate(comment, state, rows.findIndex((row) => row.id === comment.id))}
          onDeleteByEmail={(comment) => askDeleteByEmail(comment, Math.max(0, rows.findIndex((row) => row.id === comment.id)))}
        />
      )}

      {deletingEmail && (
        <DeleteByEmailDialog
          email={deletingEmail.email}
          onClose={() => setDeletingEmail(null)}
          onDeleted={(deleted) => void finishDelete(deleted, deletingEmail.index)}
        />
      )}
    </Page>
  );
}

function EmailFilter({ value, onCommit }: { value: string | undefined; onCommit: (email: string | undefined) => void }) {
  function commit(raw: string) {
    const email = raw.trim() || undefined;
    if (email !== value) onCommit(email);
  }
  return (
    <label className="pg-search">
      <Mail size={16} className="ui-icon" aria-hidden />
      <span className="ui-sr">Filter by exact email</span>
      <input
        type="email"
        key={value ?? ''}
        defaultValue={value ?? ''}
        placeholder="Exact email"
        autoComplete="off"
        maxLength={254}
        onKeyDown={(event) => {
          if (event.key === 'Enter') commit(event.currentTarget.value);
        }}
        onBlur={(event) => commit(event.currentTarget.value)}
      />
    </label>
  );
}

function EntryFilter({
  entryId,
  entryTitle,
  lang,
  enabled,
  onPick,
  onClear,
}: {
  entryId: string | undefined;
  entryTitle: string | undefined;
  lang: string | undefined;
  enabled: boolean;
  onPick: (entry: string) => void;
  onClear: () => void;
}) {
  const [open, setOpen] = useState(false);
  const [q, setQ] = useState('');
  const results = useQuery({
    ...entryListQuery({ page: 1, perPage: 25, q: q || undefined, sort: 'title', ...(lang ? { lang } : {}) }),
    enabled: open && enabled,
  });
  // A link can carry the filter to someone who cannot search entries.
  if (!enabled) {
    return entryId ? (
      <Button size="sm" variant="ghost" onClick={onClear}>
        Clear entry filter
      </Button>
    ) : null;
  }
  return (
    <>
      <FilterPill label="Entry" {...(entryId && { value: entryTitle ?? 'Chosen entry' })} onClick={() => setOpen(true)} />
      <Dialog
        open={open}
        onOpenChange={setOpen}
        size="lg"
        title="Filter comments by entry"
        footer={
          <>
            {entryId && (
              <Button
                variant="ghost"
                onClick={() => {
                  setOpen(false);
                  onClear();
                }}
              >
                Clear entry filter
              </Button>
            )}
            <DialogClose>
              <Button>Cancel</Button>
            </DialogClose>
          </>
        }
      >
        <Field label="Search entries" description="Press Enter to search titles and slugs.">
          <Input
            type="search"
            maxLength={200}
            defaultValue={q}
            onKeyDown={(event) => {
              if (event.key === 'Enter') {
                event.preventDefault();
                setQ(event.currentTarget.value.trim());
              }
            }}
            onBlur={(event) => setQ(event.currentTarget.value.trim())}
          />
        </Field>
        {results.isPending ? (
          <p className="pg-note">Loading…</p>
        ) : results.isError ? (
          <p role="alert" className="pg-alert">
            Could not search entries.
          </p>
        ) : results.data.data.length === 0 ? (
          <p className="pg-note">No entries match.</p>
        ) : (
          <ul className="mn-results">
            {results.data.data.map((entry) => (
              <li key={entry.id}>
                <span className="mn-result-text">
                  <span>{entry.title}</span>
                  <span className="pg-mono">
                    /{entry.slug} · {entry.lang} · {entry.status}
                  </span>
                </span>
                <Button
                  size="sm"
                  onClick={() => {
                    setOpen(false);
                    onPick(entry.id);
                  }}
                >
                  Filter
                </Button>
              </li>
            ))}
          </ul>
        )}
      </Dialog>
    </>
  );
}

function CommentDetail({
  id,
  seed,
  busy,
  onClose,
  onAction,
  onDeleteByEmail,
}: {
  id: string;
  seed: Comment;
  busy: boolean;
  onClose: () => void;
  onAction: (comment: Comment, state: ActionState) => void;
  onDeleteByEmail: (comment: Comment) => void;
}) {
  const detail = useQuery(commentQuery(id));
  const comment = detail.data ?? seed;
  const parent = useQuery({ ...commentQuery(comment.parent_id ?? ''), enabled: comment.parent_id !== undefined });
  const parentComment = parent.data;

  return (
    <Dialog
      open
      onOpenChange={(open) => !open && onClose()}
      size="lg"
      placement="end"
      title={`Comment by ${comment.name}`}
      footer={
        <>
          <DialogClose>
            <Button>Close</Button>
          </DialogClose>
          {comment.email && (
            <Button variant="danger" busy={busy} onClick={() => onDeleteByEmail(comment)}>
              Delete everything from this address…
            </Button>
          )}
          {actionsFor(comment.state).map((state) => (
            <Button key={state} variant={state === 'approved' ? 'primary' : state === 'trash' ? 'danger' : 'secondary'} busy={busy} onClick={() => onAction(comment, state)}>
              {ACTION_LABELS[state]}
            </Button>
          ))}
        </>
      }
    >
      {detail.isError ? (
        <p role="alert" className="pg-alert">
          Could not load the comment.
        </p>
      ) : (
        <>
          <dl className="pg-dl cm-facts">
            <div className="pg-dl-row">
              <dt>Name</dt>
              <dd dir="auto">{comment.name}</dd>
            </div>
            <div className="pg-dl-row">
              <dt>Email</dt>
              <dd dir="ltr">{comment.email ?? 'No address'}</dd>
            </div>
            <div className="pg-dl-row">
              <dt>Entry</dt>
              <dd>
                <EntryName comment={comment} /> <span className="pg-mut">{entryPlace(comment)}</span>
              </dd>
            </div>
            <div className="pg-dl-row">
              <dt>Time</dt>
              <dd>
                <time dateTime={comment.created_at}>{formatDateTime(comment.created_at)}</time>
              </dd>
            </div>
          </dl>

          <section className="cm-detail-section" aria-labelledby="cm-text-title">
            <h3 id="cm-text-title" className="st-h3">Comment</h3>
            <p className="cm-body" dir="auto">{comment.body}</p>
          </section>

          {comment.parent_id && (
            <section className="cm-detail-section" aria-labelledby="cm-parent-title">
              <h3 id="cm-parent-title" className="st-h3">In answer to</h3>
              {comment.state === 'approved' && parentComment && parentComment.state !== 'approved' && (
                <p className="pg-alert">Hidden, because the comment it answers is not approved</p>
              )}
              {parent.isPending ? (
                <p className="pg-note">Loading the first comment…</p>
              ) : parent.isError ? (
                <p role="alert" className="pg-alert">Could not load the first comment.</p>
              ) : parentComment ? (
                <>
                  <p className="pg-note">
                    {parentComment.name} · <time dateTime={parentComment.created_at}>{formatDateTime(parentComment.created_at)}</time>
                  </p>
                  <p className="cm-body" dir="auto">{parentComment.body}</p>
                </>
              ) : null}
            </section>
          )}
        </>
      )}
    </Dialog>
  );
}

function DeleteByEmailDialog({
  email,
  onClose,
  onDeleted,
}: {
  email: string;
  onClose: () => void;
  onDeleted: (deleted: number) => void;
}) {
  const counts = useQuery({ ...commentEmailCountsQuery(email), staleTime: 0 });
  // A count from an earlier look must not name what the deletion removes now.
  const fresh = counts.isFetchedAfterMount && counts.fetchStatus === 'idle' && !counts.isError ? counts.data : undefined;
  const total = (fresh ?? []).reduce((sum, row) => sum + row.total, 0);
  const remove = useMutation({
    mutationFn: () => deleteCommentsByEmail(email),
    onSuccess: (result) => onDeleted(result.deleted),
  });
  const breakdown = (fresh ?? []).map((row) => `${row.total} ${row.state}`).join(', ');

  return (
    <Dialog
      open
      onOpenChange={(open) => !open && onClose()}
      role="alertdialog"
      size="sm"
      title="Delete everything from this address?"
      description={
        <>
          This permanently deletes {fresh ? commentCount(total) : 'every comment'} from <bdi dir="ltr">{email}</bdi>
          {fresh ? `: ${breakdown}.` : '.'} There is no undo.
        </>
      }
      footer={
        <>
          <DialogClose>
            <Button>Cancel</Button>
          </DialogClose>
          <Button variant="danger" busy={remove.isPending} disabled={!fresh || total === 0} onClick={() => remove.mutate()}>
            {fresh ? `Delete everything from this address (${commentCount(total)})` : counts.isError ? 'Delete everything from this address' : 'Loading…'}
          </Button>
        </>
      }
    >
      {counts.isError && (
        <p role="alert" className="pg-alert">
          Could not count the comments.
        </p>
      )}
    </Dialog>
  );
}

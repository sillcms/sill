import { keepPreviousData, useMutation, useQuery, useQueryClient, useSuspenseQuery } from '@tanstack/react-query';
import { createFileRoute, Link, useNavigate } from '@tanstack/react-router';
import { CircleAlert, MoreHorizontal, TriangleAlert } from 'lucide-react';
import { useState } from 'react';
import { errorText, sessionQuery } from '../../../api';
import { can, mayEditOwn } from '../../../capabilities';
import { localInput } from '../../../editor/Publish';
import { entryKeys, entryListQuery } from '../../../entries';
import { formatMonthDay } from '../../../format';
import { ReleaseNameDialog, ReleasePreviewLinksDialog, StatusBadge, useReleaseTime, useReleaseZone } from '../../../release-ui';
import {
  addToRelease,
  chooseVersion,
  commentPinText,
  compareQuery,
  deleteRelease,
  mayChangeEntries,
  mayChooseVersion,
  mayManage,
  mayRemove,
  publishRelease,
  type Release,
  type ReleaseEntry,
  releaseKeys,
  releaseQuery,
  removeFromRelease,
  renameRelease,
  scheduleRelease,
  unscheduleRelease,
} from '../../../releases';
import { showToast } from '../../../toast';
import { Avatar } from '../../../ui/Avatar';
import { Badge } from '../../../ui/Badge';
import { Button, IconButton, Pressable } from '../../../ui/Button';
import { DateTimePicker } from '../../../ui/DateTimePicker';
import { zonedInstant } from '../../../ui/date-time';
import { Menu, MenuItem } from '../../../ui/Menu';
import { Dialog, DialogClose } from '../../../ui/Overlay';
import { Card, EmptyState, LoadError, Page, PageHeader, SearchBox } from '../../../ui/Page';
import { Pagination, Table } from '../../../ui/Table';

export const Route = createFileRoute('/_app/releases/$id')({
  loader: ({ context, params }) => context.queryClient.query({ ...releaseQuery(params.id), staleTime: 'static' }),
  component: ReleasePage,
});

const STAGE_WORDS: Record<ReleaseEntry['stage'], string> = {
  draft: 'Draft',
  scheduled: 'Scheduled',
  published: 'Published',
  private: 'Private',
  trash: 'In the trash',
};

function ReleasePage() {
  const { id } = Route.useParams();
  const queryClient = useQueryClient();
  const navigate = useNavigate();
  const { data: release } = useSuspenseQuery(releaseQuery(id));
  const { data: me } = useSuspenseQuery(sessionQuery);
  const time = useReleaseTime();
  const { zone } = useReleaseZone();
  const entries = release.entries ?? [];
  const live = release.status === 'open' || release.status === 'scheduled';
  // The API decides: the caller may not see every entry in the release.
  const canPublishNow = release.can_publish === true && (live || release.status === 'failed');
  const manager = mayManage(me, release);
  const blocked = entries.filter((e) => e.failure_reason);
  const changed = entries.filter((e) => e.changed_since_pin && live);

  const [confirming, setConfirming] = useState<{ rest: boolean; seen: string } | null>(null);
  // Keeps the version on screen when the dialog opens: a refetch behind it must not
  // vouch for entries the user has not seen.
  const confirm = (rest: boolean) => setConfirming({ rest, seen: release.updated_at });
  const [scheduling, setScheduling] = useState(false);
  const [renaming, setRenaming] = useState(false);
  const [deleting, setDeleting] = useState(false);
  const [adding, setAdding] = useState(false);
  const [linking, setLinking] = useState(false);
  const [comparing, setComparing] = useState<ReleaseEntry | null>(null);

  const settle = (next?: Release) => {
    if (next) queryClient.setQueryData(releaseKeys.detail(id), next);
    else void queryClient.invalidateQueries({ queryKey: releaseKeys.detail(id) });
    void queryClient.invalidateQueries({ queryKey: releaseKeys.lists() });
  };
  const publish = useMutation({
    mutationFn: ({ rest, seen }: { rest: boolean; seen: string }) => publishRelease(id, rest, seen),
    onSuccess: ({ data, skipped }) => {
      settle(data);
      void queryClient.invalidateQueries({ queryKey: entryKeys.all });
      setConfirming(null);
      const went = (data.entries ?? []).filter((e) => !e.failure_reason).length;
      const left = skipped?.length ?? 0;
      showToast(
        `${data.name} published · ${went} ${went === 1 ? 'entry' : 'entries'}${left > 0 ? ` · ${left} ${left === 1 ? 'entry' : 'entries'} left in the release` : ''}`,
      );
    },
    onError: () => {
      settle();
      setConfirming(null);
    },
  });
  const unschedule = useMutation({ mutationFn: () => unscheduleRelease(id), onSuccess: (data) => settle(data) });
  const remove = useMutation({
    mutationFn: (entry: ReleaseEntry) => removeFromRelease(id, entry.entry_id),
    onSuccess: (_, entry) => {
      settle();
      showToast(`Removed “${entry.title || 'Untitled'}” from ${release.name}`);
    },
  });
  const choose = useMutation({
    mutationFn: ({ entry, use }: { entry: ReleaseEntry; use: 'latest' | 'pinned' }) => chooseVersion(id, entry.entry_id, use),
    onSuccess: (data) => {
      settle(data);
      setComparing(null);
    },
  });
  const destroy = useMutation({
    mutationFn: () => deleteRelease(id),
    onSuccess: () => {
      queryClient.removeQueries({ queryKey: releaseKeys.detail(id) });
      void queryClient.invalidateQueries({ queryKey: releaseKeys.lists() });
      showToast(`${release.name} deleted`);
      void navigate({ to: '/releases' });
    },
  });

  const created = new Date(release.created_at);
  const sub = `${entries.length} ${entries.length === 1 ? 'entry' : 'entries'}${release.owner ? ` · created by ${release.owner.name}` : ''} on ${formatMonthDay(created, created.getFullYear() !== new Date().getFullYear())}`;
  const busy = publish.isPending || unschedule.isPending;

  return (
    <Page label={release.name} className="rl-detail">
      <PageHeader
        title={release.name}
        sub={
          <span className="rl-sub">
            <StatusBadge status={release.status} />
            {sub}
          </span>
        }
        actions={
          <>
            {canPublishNow && release.status !== 'failed' && (
              <Button variant="primary" busy={busy} onClick={() => confirm(false)}>
                Publish now…
              </Button>
            )}
            <Menu
              label="Release actions"
              trigger={
                <IconButton label="Release actions" bordered>
                  <MoreHorizontal size={16} aria-hidden />
                </IconButton>
              }
            >
              <MenuItem onClick={() => setLinking(true)}>Preview links…</MenuItem>
              {manager && <MenuItem onClick={() => setRenaming(true)}>Rename…</MenuItem>}
              {manager && release.status === 'open' && (
                <MenuItem danger onClick={() => setDeleting(true)}>
                  Delete release…
                </MenuItem>
              )}
            </Menu>
          </>
        }
      />

      {release.status === 'failed' && (
        <div className="rl-alert" data-tone="err" role="alert">
          <CircleAlert size={18} aria-hidden />
          <div>
            <p className="rl-alert-t">
              {release.name} didn’t publish{release.publish_at ? ` at ${time(release.publish_at)}` : ''}.
            </p>
            <p>
              {release.failure_reason ? `${sentence(release.failure_reason)}. ` : ''}
              Nothing in the release went live.
            </p>
            {blocked.length > 0 && (
              <ul className="rl-reasons">
                {blocked.map((e) => (
                  <li key={e.entry_id}>
                    <bdi>{e.title || 'Untitled'}</bdi>: {e.failure_reason}
                  </li>
                ))}
              </ul>
            )}
            {canPublishNow && (
              <div className="rl-alert-a">
                <Button variant="primary" busy={busy} onClick={() => confirm(true)}>
                  Publish the rest
                </Button>
              </div>
            )}
          </div>
        </div>
      )}

      {changed.map((entry) => (
        <div key={entry.entry_id} className="rl-alert" data-tone="warn">
          <TriangleAlert size={18} aria-hidden />
          <div>
            <p className="rl-alert-t">
              “<bdi>{entry.title || 'Untitled'}</bdi>” changed after it was added.
            </p>
            <p>The release holds version {entry.pinned_version}. Use the latest version, or keep the one in the release.</p>
            <div className="rl-alert-a">
              <Button size="sm" onClick={() => setComparing(entry)}>
                Compare
              </Button>
              {mayChooseVersion(me, release, entry.stage) && (
                <>
                  <Button size="sm" variant="primary" busy={choose.isPending} onClick={() => choose.mutate({ entry, use: 'latest' })}>
                    Use the latest version
                  </Button>
                  <Button size="sm" busy={choose.isPending} onClick={() => choose.mutate({ entry, use: 'pinned' })}>
                    Keep version {entry.pinned_version}
                  </Button>
                </>
              )}
            </div>
          </div>
        </div>
      ))}

      <div className="rl-cols">
        <Card
          title="Entries"
          className="rl-entries pg-stack"
          {...(live && mayChangeEntries(me, release) && { actions: <Button size="sm" onClick={() => setAdding(true)}>Add entries</Button> })}
        >
          {entries.length === 0 ? (
            <EmptyState title="No entries yet">
              <p>Add entries here, or from an entry’s Add to release.</p>
            </EmptyState>
          ) : (
            <Table label="Entries in this release">
              <thead>
                <tr>
                  <th scope="col">Entry</th>
                  <th scope="col">Language</th>
                  <th scope="col">Stage</th>
                  <th scope="col">In this release</th>
                  <th scope="col">Ready</th>
                  <th scope="col" className="pg-act">
                    <span className="ui-sr">Actions</span>
                  </th>
                </tr>
              </thead>
              <tbody>
                {entries.map((entry) => (
                  <tr key={entry.entry_id}>
                    <td>
                      <Link to="/entries/$id" params={{ id: entry.entry_id }} className="rl-name">
                        <bdi>{entry.title || 'Untitled'}</bdi>
                      </Link>
                      <span className="pg-sub">/{entry.slug}</span>
                    </td>
                    <td data-label="Language">
                      <span className="rl-lang">{entry.lang.toUpperCase()}</span>
                    </td>
                    <td data-label="Stage">{STAGE_WORDS[entry.stage]}</td>
                    <td>
                      <Badge tone={entry.kind === 'new' ? 'vio' : 'default'}>{entry.kind === 'new' ? 'New' : 'Update'}</Badge>{' '}
                      {entry.closes_comments && <Badge tone="warn">Closes comments on publish</Badge>}
                    </td>
                    <td>
                      <ReadyBadge entry={entry} status={release.status} />
                    </td>
                    <td className="pg-act">
                      {live && mayRemove(me, release, entry.stage) && (
                        <Button size="sm" variant="ghost" busy={remove.isPending} onClick={() => remove.mutate(entry)}>
                          Remove<span className="ui-sr"> {entry.title}</span>
                        </Button>
                      )}
                    </td>
                  </tr>
                ))}
              </tbody>
            </Table>
          )}
        </Card>

        <aside className="rl-side" aria-label="Release details">
          <Card title="Publishes">
            {release.publish_at ? (
              <>
                <p className="rl-when">
                  <time dateTime={release.publish_at}>{time(release.publish_at)}</time>
                </p>
                <p className="pg-mut">{zone}</p>
              </>
            ) : (
              <p className="rl-when">{release.status === 'published' ? 'Published' : 'Not scheduled'}</p>
            )}
            {live && entries.length > 0 && (
              <p className="pg-mut rl-note">
                {release.ready_count} of {release.entry_count} ready. A release publishes all its entries at once, or none of them.
              </p>
            )}
            {canPublishNow && (
              <div className="rl-side-a">
                <Button size="sm" busy={busy} onClick={() => setScheduling(true)}>
                  {release.status === 'open' ? 'Schedule…' : 'Change time…'}
                </Button>
                {release.status === 'scheduled' && (
                  <Button size="sm" busy={busy} onClick={() => unschedule.mutate()}>
                    Unschedule
                  </Button>
                )}
              </div>
            )}
          </Card>
          <Card title="Owner">
            {release.owner ? (
              <span className="rl-owner">
                <Avatar name={release.owner.name} {...(release.owner.avatar_url && { src: release.owner.avatar_url })} />
                {release.owner.name}
              </span>
            ) : (
              <span className="pg-mut">Deleted user</span>
            )}
          </Card>
        </aside>
      </div>

      <Dialog
        open={confirming !== null}
        onOpenChange={(open) => {
          if (!open && !publish.isPending) setConfirming(null);
        }}
        size="sm"
        role="alertdialog"
        title={confirming?.rest ? `Publish the rest of ${release.name}?` : `Publish ${release.name} now?`}
        description={
          confirming?.rest
            ? 'Every entry that can go live now is published together. Any entry that still can’t go stays in the release.'
            : `${entries.length} ${entries.length === 1 ? 'entry goes' : 'entries go'} live together, or none of them do.${release.status === 'scheduled' && release.publish_at ? ` The schedule for ${time(release.publish_at)} is removed.` : ''}`
        }
        footer={
          <>
            <DialogClose>
              <Button busy={publish.isPending}>Cancel</Button>
            </DialogClose>
            <Button variant="primary" busy={publish.isPending} onClick={() => confirming && publish.mutate(confirming)}>
              {confirming?.rest ? 'Publish the rest' : `Publish ${entries.length} ${entries.length === 1 ? 'entry' : 'entries'}`}
            </Button>
          </>
        }
      />

      {scheduling && <ScheduleReleaseDialog release={release} onDone={(next) => { settle(next); setScheduling(false); }} onClose={() => setScheduling(false)} />}

      {renaming && (
        <ReleaseNameDialog
          title="Rename release"
          submitLabel="Save"
          defaultName={release.name}
          onClose={() => setRenaming(false)}
          onSave={async (name) => {
            settle(await renameRelease(id, name));
            setRenaming(false);
          }}
        />
      )}

      <Dialog
        open={deleting}
        onOpenChange={(open) => {
          if (!destroy.isPending) setDeleting(open);
        }}
        size="sm"
        role="alertdialog"
        title={`Delete ${release.name}?`}
        description="The entries in it stay as they are."
        footer={
          <>
            <DialogClose>
              <Button busy={destroy.isPending}>Cancel</Button>
            </DialogClose>
            <Button variant="danger" busy={destroy.isPending} onClick={() => destroy.mutate()}>
              Delete release
            </Button>
          </>
        }
      />

      {linking && <ReleasePreviewLinksDialog release={release} onClose={() => setLinking(false)} />}
      {adding && <AddEntriesDialog release={release} onAdded={settle} onClose={() => setAdding(false)} />}
      {comparing && <CompareDialog releaseId={id} entry={comparing} onClose={() => setComparing(null)} />}
    </Page>
  );
}

// The API's reasons are lower-case phrases, made to follow a colon.
const sentence = (text: string) => text.charAt(0).toUpperCase() + text.slice(1);

function ReadyBadge({ entry, status }: { entry: ReleaseEntry; status: Release['status'] }) {
  if (entry.failure_reason) return <Badge tone="err">{entry.failure_reason}</Badge>;
  if (status === 'published') return <Badge tone="ok">Published</Badge>;
  if (entry.changed_since_pin && (status === 'open' || status === 'scheduled')) return <Badge tone="warn">Changed after adding</Badge>;
  if (entry.ready) return <Badge tone="ok">Ready</Badge>;
  if (entry.stage === 'trash') return <Badge tone="err">In the trash</Badge>;
  return <Badge tone="warn">Not ready</Badge>;
}

function ScheduleReleaseDialog({ release, onDone, onClose }: { release: Release; onDone: (next: Release) => void; onClose: () => void }) {
  const { zone, phrase } = useReleaseZone();
  const [when, setWhen] = useState(() => (release.publish_at ? localInput(new Date(release.publish_at), zone) : ''));
  const [problem, setProblem] = useState('');
  // A refetch behind the dialog must not vouch for entries the user has not seen.
  const [seen] = useState(release.updated_at);
  const queryClient = useQueryClient();
  const schedule = useMutation({
    mutationFn: (at: string) => scheduleRelease(release.id, at, seen),
    meta: { errorToast: false },
    onSuccess: onDone,
    onError: (err) => {
      setProblem(errorText(err));
      void queryClient.invalidateQueries({ queryKey: releaseKeys.detail(release.id) });
    },
  });
  const title = release.status === 'open' ? 'Schedule release' : 'Change publish time';
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !schedule.isPending) onClose();
      }}
      size="sm"
      title={title}
      description="Every entry goes live at this time, or none does if one isn’t ready."
      footer={
        <>
          <DialogClose>
            <Button busy={schedule.isPending}>Cancel</Button>
          </DialogClose>
          <Button
            variant="primary"
            busy={schedule.isPending}
            onClick={() => {
              const result = zonedInstant(when, zone);
              if (result.kind !== 'valid') {
                setProblem(result.kind === 'ambiguous' ? 'This time occurs twice during a clock change. Choose another time.' : 'Pick a date and time.');
              } else if (Date.parse(result.instant) <= Date.now()) {
                setProblem('Pick a time in the future.');
              } else {
                setProblem('');
                schedule.mutate(result.instant);
              }
            }}
          >
            {release.status === 'open' ? 'Schedule' : 'Save time'}
          </Button>
        </>
      }
    >
      <DateTimePicker
        label="Publish at"
        value={when}
        min={localInput(new Date(), zone)}
        onChange={(value) => {
          setWhen(value);
          setProblem('');
        }}
        disabled={schedule.isPending}
        timeZone={zone}
        description={`Times are in ${phrase}: ${zone}.`}
        error={problem}
      />
    </Dialog>
  );
}

// Entries the caller may edit, found by title; each press adds one.
function AddEntriesDialog({ release, onAdded, onClose }: { release: Release; onAdded: (next: Release) => void; onClose: () => void }) {
  const { data: me } = useSuspenseQuery(sessionQuery);
  const [q, setQ] = useState<string | undefined>();
  const [page, setPage] = useState(1);
  const found = useQuery({ ...entryListQuery({ page, perPage: 25, q, sort: '-updated_at' }), placeholderData: keepPreviousData });
  const inRelease = new Set((release.entries ?? []).map((e) => e.entry_id));
  const add = useMutation({
    mutationFn: (entryId: string) => addToRelease(release.id, entryId),
    onSuccess: ({ release: next, created }) => {
      onAdded(next);
      showToast(created ? `Added to ${next.name}` : `Already in ${next.name}`);
    },
  });
  const rows = (found.data?.data ?? []).filter(
    (e) => e.status !== 'trash' && (can(me, 'entries:edit_any') || (e.author_id === me.id && mayEditOwn(me, e.status))),
  );
  return (
    <Dialog open onOpenChange={(open) => !open && onClose()} size="md" title={`Add entries to ${release.name}`} footer={<DialogClose><Button>Done</Button></DialogClose>}>
      <SearchBox
        label="Search entries"
        value={q}
        onCommit={(next) => {
          setQ(next);
          setPage(1);
        }}
      />
      {/* Rows from the previous page or search stay on screen while the next
          one loads; their buttons are off so a press cannot add the wrong entry. */}
      {found.isError && !found.data ? (
        <LoadError what="entries" onRetry={() => void found.refetch()} />
      ) : (
        <ul className="rl-pick rl-pick-scroll" aria-busy={found.isPending || found.isPlaceholderData}>
          {found.isPending && <li className="pg-mut">Loading entries…</li>}
          {found.data && rows.length === 0 && (
            <li className="pg-mut">{found.data.total > 25 ? 'No entries you can add on this page.' : 'No entries you can add match.'}</li>
          )}
          {rows.map((e) => (
            <li key={e.id}>
              <Pressable type="button" className="rl-pick-btn" busy={add.isPending || found.isPlaceholderData} disabled={inRelease.has(e.id)} onClick={() => add.mutate(e.id)}>
                <span className="rl-pick-name">
                  <bdi>{e.title || 'Untitled'}</bdi> <span className="rl-lang">{e.lang.toUpperCase()}</span>
                </span>
                <span className="pg-mut">{inRelease.has(e.id) ? 'Added' : 'Add'}</span>
              </Pressable>
            </li>
          ))}
        </ul>
      )}
      {found.data && found.data.total > 25 && (
        <Pagination compact page={page} perPage={25} total={found.data.total} disabled={found.isPlaceholderData} onPageChange={setPage} />
      )}
    </Dialog>
  );
}

function CompareDialog({ releaseId, entry, onClose }: { releaseId: string; entry: ReleaseEntry; onClose: () => void }) {
  const compare = useQuery(compareQuery(releaseId, entry.entry_id));
  const c = compare.data;
  return (
    <Dialog open onOpenChange={(open) => !open && onClose()} size="lg" title={`Compare “${entry.title || 'Untitled'}”`} description={`Version ${entry.pinned_version} in the release, and the latest version.`} footer={<DialogClose><Button>Close</Button></DialogClose>}>
      {compare.isPending && <p className="pg-mut">Loading…</p>}
      {compare.isError && <p className="pg-mut">Could not load the comparison.</p>}
      {c && (
        <dl className="rl-compare">
          <dt>Title{c.title_changed ? ' · changed' : ''}</dt>
          <dd>
            <span className="rl-old">{c.pinned.title}</span>
            {c.title_changed && <span className="rl-new">{c.latest.title}</span>}
          </dd>
          <dt>Excerpt{c.excerpt_changed ? ' · changed' : ''}</dt>
          <dd>
            <span className="rl-old">{c.pinned.excerpt || '(empty)'}</span>
            {c.excerpt_changed && <span className="rl-new">{c.latest.excerpt || '(empty)'}</span>}
          </dd>
          <dt>Body</dt>
          <dd>{c.body_changed ? 'The body changed. Open the entry to read the latest version.' : 'Unchanged.'}</dd>
          <dt>Comments</dt>
          <dd>
            {commentPinText({
              pinClosed: c.pinned.comments_closed,
              liveClosed: c.live_comments_closed,
              draftClosed: c.latest.comments_closed,
              draftDiffers: c.comments_closed_changed,
              liveEntry: entry.stage === 'published',
            })}
          </dd>
        </dl>
      )}
    </Dialog>
  );
}

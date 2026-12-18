import { useMutation, useQueries, useQuery, useQueryClient } from '@tanstack/react-query';
import { useState } from 'react';
import { errorText } from '../api';
import { ReleaseNameDialog, StatusBadge, useReleaseTime } from '../release-ui';
import { addToRelease, createRelease, type Release, releaseKeys, releaseListQuery, releaseQuery, removeFromRelease } from '../releases';
import { closeToast, showToast } from '../toast';
import { Button } from '../ui/Button';
import { Dialog, DialogClose } from '../ui/Overlay';

// The editor's "Add to release": the open and scheduled releases, or a new one.
// The confirmation toast carries Undo, which takes the entry out again, only
// when the entry was not in that release before.
export function AddToReleaseDialog({
  entryId,
  title,
  open,
  onOpenChange,
}: {
  entryId: string;
  title: string;
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  const queryClient = useQueryClient();
  const list = useQuery({ ...releaseListQuery('joinable'), enabled: open });
  const releases = list.data?.data ?? [];
  // The list carries no entries, so the details show which release already
  // holds this entry; adding it there again would only re-pin it.
  const details = useQueries({ queries: releases.map((r) => ({ ...releaseQuery(r.id), enabled: open })) });
  const holding = new Set(
    details.flatMap((d) => (d.data?.entries?.some((e) => e.entry_id === entryId) ? [d.data.id] : [])),
  );
  const time = useReleaseTime();
  const [naming, setNaming] = useState(false);
  const refresh = (id: string) =>
    Promise.all([
      queryClient.invalidateQueries({ queryKey: releaseKeys.lists() }),
      queryClient.invalidateQueries({ queryKey: releaseKeys.detail(id) }),
    ]);
  const undo = useMutation({
    mutationFn: (release: Release) => removeFromRelease(release.id, entryId),
    onSuccess: (_, release) => {
      void refresh(release.id);
      showToast(`Removed from ${release.name}`);
    },
  });
  function added(release: Release, joined: boolean) {
    void refresh(release.id);
    if (!joined) {
      showToast(`Updated in ${release.name} to the latest version`);
      return;
    }
    const id = `release-add-${release.id}-${entryId}`;
    showToast(
      `Added to ${release.name}`,
      {
        label: 'Undo',
        onClick: () => {
          closeToast(id);
          undo.mutate(release);
        },
      },
      { id },
    );
  }
  const add = useMutation({
    mutationFn: async (release: Release) => {
      // Read the release fresh: the marks in the picker may be stale, and
      // Undo must never remove an entry the release held before.
      const before = await queryClient.fetchQuery({ ...releaseQuery(release.id), staleTime: 0 });
      const joined = !(before.entries ?? []).some((e) => e.entry_id === entryId);
      return { release: await addToRelease(release.id, entryId), joined };
    },
    meta: { errorToast: false },
    onSuccess: ({ release, joined }) => {
      onOpenChange(false);
      added(release, joined);
    },
    onError: (err) => showToast(`Not added: ${errorText(err)}`),
  });
  return (
    <>
      <Dialog
        open={open}
        onOpenChange={(next) => {
          if (!add.isPending) onOpenChange(next);
        }}
        size="sm"
        title="Add to release"
        description={`Add “${title || 'Untitled'}” to a release, and it goes live together with the other entries in it.`}
        footer={
          <DialogClose>
            <Button disabled={add.isPending}>Cancel</Button>
          </DialogClose>
        }
      >
        <ul className="rl-pick" aria-busy={list.isPending}>
          {list.isPending && <li className="pg-mut">Loading releases…</li>}
          {list.isError && <li className="pg-mut">Could not load releases.</li>}
          {releases.map((release) => (
            <li key={release.id}>
              <button type="button" className="rl-pick-btn" disabled={add.isPending || holding.has(release.id)} onClick={() => add.mutate(release)}>
                <span className="rl-pick-name">{release.name}</span>
                {holding.has(release.id) ? (
                  <span className="pg-mut">Already in it</span>
                ) : release.publish_at ? (
                  <span className="pg-mut">{time(release.publish_at)}</span>
                ) : (
                  <StatusBadge status={release.status} />
                )}
              </button>
            </li>
          ))}
          <li>
            <button
              type="button"
              className="rl-pick-btn rl-pick-new"
              disabled={add.isPending}
              onClick={() => {
                onOpenChange(false);
                setNaming(true);
              }}
            >
              New release…
            </button>
          </li>
        </ul>
      </Dialog>
      {naming && (
        <ReleaseNameDialog
          title="New release"
          description={`“${title || 'Untitled'}” goes in it.`}
          submitLabel="Create and add"
          onClose={() => setNaming(false)}
          onSave={async (name) => {
            const created = await createRelease(name);
            void queryClient.invalidateQueries({ queryKey: releaseKeys.lists() });
            let release: Release;
            try {
              release = await addToRelease(created.id, entryId);
            } catch (err) {
              setNaming(false);
              showToast(`Release created, but the entry was not added: ${errorText(err)}`);
              return;
            }
            setNaming(false);
            added(release, true);
          }}
        />
      )}
    </>
  );
}

import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { useState } from 'react';
import { errorText } from '../api';
import { ReleaseNameDialog, StatusBadge, useReleaseTime } from '../release-ui';
import { addToRelease, createRelease, entryReleasesQuery, type Release, releaseKeys, releaseListQuery, removeFromRelease } from '../releases';
import { closeToast, showToast } from '../toast';
import { Button, Pressable } from '../ui/Button';
import { Dialog, DialogClose } from '../ui/Overlay';

// The editor's "Add to release": the open and scheduled releases, or a new one.
// The confirmation toast carries Undo, which takes the entry out again, only
// when the server says this add created the membership.
export function AddToReleaseDialog({
  entryId,
  title,
  mayPublish,
  open,
  onOpenChange,
}: {
  entryId: string;
  title: string;
  // Whether the user may publish the entry, which a scheduled release needs.
  mayPublish: boolean;
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  const queryClient = useQueryClient();
  const list = useQuery({ ...releaseListQuery('joinable'), enabled: open });
  const releases = list.data?.data ?? [];
  // Which release already holds this entry, read fresh on each open.
  const held = useQuery({ ...entryReleasesQuery(entryId), enabled: open, staleTime: 0 });
  const holding = new Set((held.data ?? []).map((r) => r.id));
  const time = useReleaseTime();
  const [naming, setNaming] = useState(false);
  const refresh = (id: string) =>
    Promise.all([
      queryClient.invalidateQueries({ queryKey: releaseKeys.lists() }),
      queryClient.invalidateQueries({ queryKey: releaseKeys.detail(id) }),
      queryClient.invalidateQueries({ queryKey: releaseKeys.forEntry(entryId) }),
    ]);
  const undo = useMutation({
    mutationFn: (release: Release) => removeFromRelease(release.id, entryId),
    onSuccess: (_, release) => {
      void refresh(release.id);
      showToast(`Removed from ${release.name}`);
    },
  });
  function added(release: Release, created: boolean) {
    void refresh(release.id);
    if (!created) {
      showToast(`Already in ${release.name}`);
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
    mutationFn: (release: Release) => addToRelease(release.id, entryId),
    meta: { errorToast: false },
    onSuccess: ({ release, created }) => {
      onOpenChange(false);
      added(release, created);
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
              <Pressable type="button" className="rl-pick-btn" busy={add.isPending} disabled={held.isPending || holding.has(release.id) || (release.status === 'scheduled' && !mayPublish)} onClick={() => add.mutate(release)}>
                <span className="rl-pick-name">{release.name}</span>
                {holding.has(release.id) ? (
                  <span className="pg-mut">Already in it</span>
                ) : release.status === 'scheduled' && !mayPublish ? (
                  <span className="pg-mut">Already scheduled: ask someone who can publish this entry to add it</span>
                ) : release.publish_at ? (
                  <span className="pg-mut">{time(release.publish_at)}</span>
                ) : (
                  <StatusBadge status={release.status} />
                )}
              </Pressable>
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
            let result: Awaited<ReturnType<typeof addToRelease>>;
            try {
              result = await addToRelease(created.id, entryId);
            } catch (err) {
              setNaming(false);
              showToast(`Release created, but the entry was not added: ${errorText(err)}`);
              return;
            }
            setNaming(false);
            added(result.release, result.created);
          }}
        />
      )}
    </>
  );
}

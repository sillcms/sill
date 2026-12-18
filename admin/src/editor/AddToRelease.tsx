import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { useState } from 'react';
import { errorText } from '../api';
import { ReleaseNameDialog, StatusBadge, useReleaseTime } from '../release-ui';
import { addToRelease, createRelease, joinable, type Release, releaseKeys, releaseListQuery, removeFromRelease } from '../releases';
import { closeToast, showToast } from '../toast';
import { Button } from '../ui/Button';
import { Dialog, DialogClose } from '../ui/Overlay';

// The editor's "Add to release": the open and scheduled releases, or a new one.
// The confirmation toast carries Undo, which takes the entry out again.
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
  const list = useQuery({ ...releaseListQuery, enabled: open });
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
  function added(release: Release) {
    void refresh(release.id);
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
    onSuccess: (release) => {
      onOpenChange(false);
      added(release);
    },
    onError: (err) => showToast(`Not added: ${errorText(err)}`),
  });
  const releases = joinable(list.data?.data ?? []);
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
              <button type="button" className="rl-pick-btn" disabled={add.isPending} onClick={() => add.mutate(release)}>
                <span className="rl-pick-name">{release.name}</span>
                {release.publish_at ? <span className="pg-mut">{time(release.publish_at)}</span> : <StatusBadge status={release.status} />}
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
            added(release);
          }}
        />
      )}
    </>
  );
}

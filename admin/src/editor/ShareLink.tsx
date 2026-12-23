import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { useState } from 'react';
import { formatDateTime } from '../format';
import {
  type CreatedPreviewLink,
  type PreviewLink,
  previewLinksQuery,
  revokePreviewLink,
  sharePreviewLink,
} from '../preview';
import { showToast } from '../toast';
import { Badge } from '../ui/Badge';
import { Button } from '../ui/Button';
import { Dialog } from '../ui/Overlay';
import { LoadError } from '../ui/Page';

function statusLabel(link: PreviewLink): { tone: 'ok' | 'warn' | 'default'; label: string } {
  if (link.status === 'active') return { tone: 'ok', label: 'On' };
  if (link.status === 'expired') return { tone: 'warn', label: 'Expired' };
  if (link.status === 'suspended') return { tone: 'warn', label: 'Paused' };
  return { tone: 'default', label: 'Off' };
}

export function SharePreviewDialog({
  entryId,
  open,
  onOpenChange,
}: {
  entryId: string;
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  const queryClient = useQueryClient();
  const links = useQuery({ ...previewLinksQuery(entryId), enabled: open });
  const [created, setCreated] = useState<CreatedPreviewLink | null>(null);
  const [revoking, setRevoking] = useState<PreviewLink | null>(null);
  const share = useMutation({
    mutationFn: () => sharePreviewLink(entryId),
    gcTime: 0,
    onSuccess: (link) => {
      setCreated(link);
      void queryClient.invalidateQueries({ queryKey: previewLinksQuery(entryId).queryKey });
    },
    meta: { errorMessage: 'Could not create the share link.' },
  });
  const revoke = useMutation({
    mutationFn: (link: PreviewLink) => revokePreviewLink(entryId, link.id),
    onSuccess: () => {
      showToast('Link turned off.');
      void queryClient.invalidateQueries({ queryKey: previewLinksQuery(entryId).queryKey });
    },
    onSettled: () => setRevoking(null),
    meta: { errorMessage: 'Could not turn off the link.' },
  });
  const active = links.data?.filter((l) => l.status === 'active') ?? [];
  const inactive = links.data?.filter((l) => l.status !== 'active') ?? [];

  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        // The new link's URL is only revealed once, so do not reshow it on
        // reopen.
        if (!next) setCreated(null);
        onOpenChange(next);
      }}
      title="Share this preview"
      description="Anyone with the link can see the latest saved draft, without signing in. They cannot edit it."
      actions={<Button size="sm" variant="primary" disabled={share.isPending} onClick={() => share.mutate()}>New link</Button>}
    >
      {created && (
        <div className="ed-share-new">
          <label className="ui-label" htmlFor="share-link-url">Preview link</label>
          <div className="ed-share-url">
            <input id="share-link-url" className="ui-inp pg-mono" readOnly value={created.url} onFocus={(e) => e.currentTarget.select()} />
            <Button
              size="sm"
              onClick={() =>
                Promise.resolve()
                  .then(() => navigator.clipboard.writeText(created.url))
                  .then(
                    () => showToast('Link copied.'),
                    () => showToast('Could not copy. Select the link and copy it by hand.'),
                  )
              }
            >
              Copy
            </Button>
          </div>
          <p className="ui-help">Copy it now — it is not shown again. Expires {formatDateTime(created.expires_at)}.</p>
        </div>
      )}
      {links.isError && !links.data ? (
        <LoadError what="share links" onRetry={() => void links.refetch()} />
      ) : links.isPending ? (
        <span className="pg-skel" />
      ) : active.length + inactive.length === 0 ? (
        <p className="pg-empty">No share links yet.</p>
      ) : (
        <div className="ed-share-list">
          {links.data.map((link) => {
            const status = statusLabel(link);
            return (
              <div key={link.id} className="ed-share-row">
                <div className="ed-share-info">
                  <strong>
                    Link <Badge tone={status.tone}>{status.label}</Badge>
                  </strong>
                  <small>
                    Expires {formatDateTime(link.expires_at)} · Opened {link.open_count} {link.open_count === 1 ? 'time' : 'times'}
                    {link.last_opened_at ? ` · last ${formatDateTime(link.last_opened_at)}` : ''}
                    {link.status === 'suspended' && ' · Doesn’t open: the person who made it can no longer share this entry'}
                  </small>
                </div>
                {(link.status === 'active' || link.status === 'suspended') && (
                  <Button size="sm" disabled={revoke.isPending} onClick={() => setRevoking(link)}>Turn off…</Button>
                )}
              </div>
            );
          })}
        </div>
      )}
      <Dialog
        open={revoking !== null}
        onOpenChange={(open2) => !open2 && setRevoking(null)}
        size="sm"
        role="alertdialog"
        title="Turn off this link?"
        description="Anyone using it sees an error instead of the draft. This cannot be undone."
        footer={
          <>
            <Button onClick={() => setRevoking(null)}>Keep it on</Button>
            <Button variant="danger" disabled={revoke.isPending} onClick={() => revoking && revoke.mutate(revoking)}>
              Turn off
            </Button>
          </>
        }
      />
    </Dialog>
  );
}

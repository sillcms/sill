import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { useState } from 'react';
import { formatDateTime } from '../format';
import {
  type CreatedPreviewLink,
  previewLinksQuery,
  revokePreviewLink,
  sharePreviewLink,
} from '../preview';
import { PreviewLinkList } from '../preview-link-list';
import { showToast } from '../toast';
import { Button } from '../ui/Button';
import { Dialog } from '../ui/Overlay';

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
  const share = useMutation({
    mutationFn: () => sharePreviewLink(entryId),
    gcTime: 0,
    onSuccess: (link) => {
      setCreated(link);
      void queryClient.invalidateQueries({ queryKey: previewLinksQuery(entryId).queryKey });
    },
    meta: { errorMessage: 'Could not create the share link.' },
  });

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
      <PreviewLinkList
        links={links}
        revoke={(link) => revokePreviewLink(entryId, link.id)}
        empty="No share links yet."
        suspended="the person who made it can no longer share this entry"
        revokeEffect="Anyone using it sees an error instead of the draft."
      />
    </Dialog>
  );
}

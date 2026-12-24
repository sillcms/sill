import { useMutation } from '@tanstack/react-query';
import { useState } from 'react';
import { formatDateTime } from './format';
import type { PreviewLink } from './preview';
import { showToast } from './toast';
import { Badge } from './ui/Badge';
import { Button } from './ui/Button';
import { Dialog } from './ui/Overlay';
import { LoadError } from './ui/Page';
import './preview-links.css';

function statusLabel(link: PreviewLink): { tone: 'ok' | 'warn' | 'default'; label: string } {
  if (link.status === 'active') return { tone: 'ok', label: 'On' };
  if (link.status === 'expired') return { tone: 'warn', label: 'Expired' };
  if (link.status === 'suspended') return { tone: 'warn', label: 'Not working' };
  return { tone: 'default', label: 'Off' };
}

// The share links of an entry or a release. Without revoke the list is
// read-only. suspended says what its maker lost when a link stopped working; the
// API does not say whether it was that or the token or app the link was made with.
export function PreviewLinkList({
  links,
  revoke,
  empty,
  suspended,
  revokeEffect,
}: {
  links: { data: PreviewLink[] | undefined; isError: boolean; refetch: () => Promise<unknown> };
  revoke?: (link: PreviewLink) => Promise<unknown>;
  empty: string;
  suspended: string;
  revokeEffect: string;
}) {
  const [revoking, setRevoking] = useState<PreviewLink | null>(null);
  const turnOff = useMutation({
    mutationFn: async (link: PreviewLink) => revoke?.(link),
    onSuccess: () => showToast('Link turned off.'),
    // After a failure too: someone else may have turned the link off.
    onSettled: () => {
      void links.refetch();
      setRevoking(null);
    },
    meta: { errorMessage: 'Could not turn off the link.' },
  });
  if (!links.data) return links.isError ? <LoadError what="share links" onRetry={() => void links.refetch()} /> : <span className="pg-skel" />;
  if (links.data.length === 0) return <p className="pg-empty">{empty}</p>;
  return (
    <div className="plink-list">
      {links.data.map((link) => {
        const status = statusLabel(link);
        return (
          <div key={link.id} className="plink-row">
            <div className="plink-info">
              <strong>
                Link <Badge tone={status.tone}>{status.label}</Badge>
              </strong>
              <small>
                ID <span className="pg-mono">{link.id}</span> · Created {formatDateTime(link.created_at)} · Expires {formatDateTime(link.expires_at)} · Opened {link.open_count} {link.open_count === 1 ? 'time' : 'times'}
                {link.last_opened_at ? ` · last ${formatDateTime(link.last_opened_at)}` : ''}
                {link.status === 'suspended' &&
                  ` · Doesn’t open: ${suspended}, or the API token or app that made it lost its access. It opens again if the person gets that right back. A token or app that stopped working does not come back: make a new link.`}
              </small>
            </div>
            {revoke && (link.status === 'active' || link.status === 'suspended') && (
              <Button size="sm" disabled={turnOff.isPending} onClick={() => setRevoking(link)}>Turn off…</Button>
            )}
          </div>
        );
      })}
      <Dialog
        open={revoking !== null}
        onOpenChange={(open) => !open && setRevoking(null)}
        size="sm"
        role="alertdialog"
        title="Turn off this link?"
        description={revoking ? `Link ${revoking.id}. ${revokeEffect} This cannot be undone.` : undefined}
        footer={
          <>
            <Button onClick={() => setRevoking(null)}>Keep it on</Button>
            <Button variant="danger" disabled={turnOff.isPending} onClick={() => revoking && turnOff.mutate(revoking)}>
              Turn off
            </Button>
          </>
        }
      />
    </div>
  );
}

import { useQueryClient } from '@tanstack/react-query';
import { useState } from 'react';
import { ApiError, api, errorText } from './api';
import { isNetworkRefusal, networkBlock, useNetworkBlock } from './network-block';
import { Button } from './ui/Button';
import { Dialog } from './ui/Overlay';
import './network-access.css';

// Covers the whole admin, sign-in page included, while the caller's network is
// not allowed. The page under it stays mounted, so unsaved text is still there
// after connecting to the right network.
export function NetworkBlockedPage({ router }: { router: { invalidate: () => Promise<void> } }) {
  const address = useNetworkBlock();
  if (address === undefined) return null;
  return <Blocked address={address} router={router} />;
}

function Blocked({ address, router }: { address: string; router: { invalidate: () => Promise<void> } }) {
  const queryClient = useQueryClient();
  const [trying, setTrying] = useState(false);
  const [answer, setAnswer] = useState('');

  async function tryAgain() {
    setTrying(true);
    setAnswer('');
    try {
      // Needs no session, so it works for someone who is signed out too.
      await api('/session/options');
    } catch (err) {
      const refused = err instanceof ApiError && isNetworkRefusal(err.problem);
      setAnswer(!refused ? errorText(err) : networkBlock.get() === address ? 'Still not allowed.' : 'This address is not allowed either.');
      setTrying(false);
      return;
    }
    networkBlock.clear();
    // Everything that asked while blocked was refused, on any screen.
    void queryClient.invalidateQueries();
    await router.invalidate();
  }

  return (
    <Dialog
      open
      onOpenChange={() => {}}
      role="alertdialog"
      size="sm"
      opaqueBackdrop
      title={
        <>
          <span className="sill-mark sill-wordmark net-brand" aria-hidden />
          Connect to your company network
        </>
      }
      description="This admin opens only from networks your company allows. Turn on the VPN, then try again."
      footer={
        <Button variant="primary" autoFocus busy={trying} onClick={() => void tryAgain()}>
          Try again
        </Button>
      }
    >
      <div>
        <dl className="net-you">
          <dt>Your address now</dt>
          <dd className="net-range">{address}</dd>
        </dl>
        <div role="alert">{answer && <p className="ui-error net-answer">{answer}</p>}</div>
      </div>
      <p className="pg-note">If you were working here, text you haven't saved stays in this tab. If you are on the right network, send this address to your administrator.</p>
    </Dialog>
  );
}

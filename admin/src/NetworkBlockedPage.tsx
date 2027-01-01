import { useQueryClient } from '@tanstack/react-query';
import { useState } from 'react';
import { ApiError, api, errorText } from './api';
import { isNetworkRefusal, type NetworkBlock, networkBlock, useNetworkBlock } from './network-block';
import { Button } from './ui/Button';
import { Dialog } from './ui/Overlay';
import './network-access.css';

const PAGES = {
  network_not_allowed: {
    title: 'Connect to your company network',
    description: 'This admin opens only from networks your company allows. Turn on the VPN, then try again.',
    note: "If you were working here, text you haven't saved stays in this tab. If you are on the right network, send this address to your administrator.",
    again: 'Still not allowed.',
  },
  gateway_required: {
    title: "Open the admin through your company's sign-in",
    description: "This admin opens only through your company's sign-in page. Use the address your company gave you for it.",
    note: "If you came that way, your company's sign-in may have ended. Open the admin in a new tab to sign in again, then try again here. Text you haven't saved stays in this tab.",
    again: "This request didn't come through your company's sign-in either.",
  },
  gateway_unavailable: {
    title: "Sill can't check your company's sign-in",
    description: 'Nothing is wrong with your account. Sill could not reach the sign-in service to check it. Try again in a minute.',
    note: "If you were working here, text you haven't saved stays in this tab.",
    again: 'Still no answer from the sign-in service.',
  },
};

// Covers the whole admin, sign-in page included, while the caller's network is
// not allowed or the company's gateway didn't let the request through. The page
// under it stays mounted, so unsaved text is still there afterwards.
export function NetworkBlockedPage({ router }: { router: { invalidate: () => Promise<void> } }) {
  const block = useNetworkBlock();
  if (!block) return null;
  return <Blocked key={block.code} block={block} router={router} />;
}

function Blocked({ block, router }: { block: NetworkBlock; router: { invalidate: () => Promise<void> } }) {
  const queryClient = useQueryClient();
  const page = PAGES[block.code];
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
      setAnswer(!refused ? errorText(err) : networkBlock.get() === block ? page.again : 'This address is not allowed either.');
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
          {page.title}
        </>
      }
      description={page.description}
      footer={
        <Button variant="primary" autoFocus busy={trying} onClick={() => void tryAgain()}>
          Try again
        </Button>
      }
    >
      <div>
        {block.code === 'network_not_allowed' && (
          <dl className="net-you">
            <dt>Your address now</dt>
            <dd className="net-range">{block.address}</dd>
          </dl>
        )}
        <div role="alert">{answer && <p className="ui-error net-answer">{answer}</p>}</div>
      </div>
      <p className="pg-note">{page.note}</p>
    </Dialog>
  );
}

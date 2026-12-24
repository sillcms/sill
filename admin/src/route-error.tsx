import { type ErrorComponentProps, useRouter } from '@tanstack/react-router';
import { useEffect } from 'react';
import { ApiError } from './api';
import { isStaleChunkError, reloadForStaleChunk } from './stale-chunk';
import { Button } from './ui/Button';
import './ui/page.css';

const BUSY_RETRY_MS = 5_000;

// RouteError is the router's defaultErrorComponent: a loader, beforeLoad or
// component that throws shows this instead of a blank page.
export function RouteError({ error, reset }: ErrorComponentProps) {
  const router = useRouter();
  const stale = isStaleChunkError(error);
  const busy = error instanceof ApiError && error.status === 503;

  useEffect(() => {
    if (stale) reloadForStaleChunk();
  }, [stale]);

  // The API answers 503 to every request while a backup is being restored, so
  // a page opened then has to load by itself once the restore ends.
  useEffect(() => {
    if (!busy) return;
    const id = window.setInterval(() => void router.invalidate().finally(reset), BUSY_RETRY_MS);
    return () => window.clearInterval(id);
  }, [busy, router, reset]);

  function retry() {
    // A failed import stays failed for the life of the page; only a reload fetches it again.
    if (stale) return window.location.reload();
    // invalidate reruns the loaders; reset alone would render the same error again.
    void router.invalidate().finally(reset);
  }

  // ApiError carries the Problem detail, which is written for editors; any
  // other message can carry internal detail.
  const message = stale
    ? 'A new version of the admin is available. Reload to continue.'
    : error instanceof ApiError
      ? error.message
      : 'This page could not be loaded.';

  return (
    <div className="pg-empty" role="alert">
      <p className="pg-empty-t">{message}</p>
      <div className="pg-empty-b">
        <Button size="sm" onClick={retry}>
          {stale ? 'Reload' : 'Retry'}
        </Button>
      </div>
    </div>
  );
}

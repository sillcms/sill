import { type QueryClient, useQueryClient } from '@tanstack/react-query';
import { useEffect, useSyncExternalStore } from 'react';
import type { components } from '../../web/src/lib/api/admin-schema';
import { deployKeys } from './deploys';
import { entryKeys } from './entries';
import { homeKeys } from './home';
import { shellKeys } from './nav';
import { notificationKeys } from './notifications';
import { toolKeys } from './tools';
import { translationKeys } from './translations';

export type AdminEvent = components['schemas']['AdminEvent'];

// live flips with the stream's readyState so the notification query knows
// whether it still has to poll.
let live = false;
const liveSubscribers = new Set<() => void>();

function setLive(next: boolean) {
  if (live === next) return;
  live = next;
  for (const notify of liveSubscribers) notify();
}

export function adminEventsLive(): boolean {
  return live;
}

export function useAdminEventsLive(): boolean {
  return useSyncExternalStore(
    (notify) => {
      liveSubscribers.add(notify);
      return () => {
        liveSubscribers.delete(notify);
      };
    },
    () => live,
  );
}

// The entry editor subscribes here to see an event for the entry it has open
// instead of watching a query key for it.
type EventListener = (event: AdminEvent) => void;
const eventListeners = new Set<EventListener>();

export function onAdminEvent(listener: EventListener): () => void {
  eventListeners.add(listener);
  return () => {
    eventListeners.delete(listener);
  };
}

function dispatch(event: AdminEvent) {
  for (const listener of [...eventListeners]) listener(event);
}

// Every event is a thin pointer; the matching queries refetch the record.
function invalidate(queryClient: QueryClient, event: AdminEvent) {
  switch (event.type) {
    case 'notification':
      void queryClient.invalidateQueries({ queryKey: notificationKeys.all });
      break;
    case 'entry.changed':
      void queryClient.invalidateQueries({ queryKey: entryKeys.lists() });
      void queryClient.invalidateQueries({ queryKey: shellKeys.countsAll() });
      void queryClient.invalidateQueries({ queryKey: homeKeys.all });
      // The event carries no translation group, so every group and
      // translation view refetches.
      void queryClient.invalidateQueries({ queryKey: entryKeys.groups() });
      void queryClient.invalidateQueries({ queryKey: translationKeys.all });
      // detail covers the open entry, its revisions and review threads.
      if (event.entry_id) void queryClient.invalidateQueries({ queryKey: entryKeys.detail(event.entry_id) });
      break;
    case 'review.changed':
      void queryClient.invalidateQueries({ queryKey: entryKeys.lists() });
      void queryClient.invalidateQueries({ queryKey: homeKeys.all });
      if (event.entry_id) void queryClient.invalidateQueries({ queryKey: entryKeys.detail(event.entry_id) });
      break;
    case 'job.changed':
      void queryClient.invalidateQueries({ queryKey: toolKeys.all });
      if (event.kind === 'deploy') {
        void queryClient.invalidateQueries({ queryKey: homeKeys.live() });
        void queryClient.invalidateQueries({ queryKey: deployKeys.all });
      }
      break;
  }
}

// After a reconnect the stream admits no cursor, so anything that could have
// changed while it was down refetches once.
function reconcile(queryClient: QueryClient) {
  void queryClient.invalidateQueries({ queryKey: notificationKeys.all });
  void queryClient.invalidateQueries({ queryKey: entryKeys.all });
  void queryClient.invalidateQueries({ queryKey: shellKeys.countsAll() });
  void queryClient.invalidateQueries({ queryKey: homeKeys.all });
  void queryClient.invalidateQueries({ queryKey: toolKeys.all });
  void queryClient.invalidateQueries({ queryKey: translationKeys.all });
  void queryClient.invalidateQueries({ queryKey: deployKeys.all });
}

const HANDLED_TYPES = ['notification', 'entry.changed', 'review.changed', 'job.changed'] as const;

// attach wires an open event source's listeners to the query client and the
// editor's subscriber list; the returned cleanup clears the live flag.
export function attachAdminEvents(
  addEventListener: (type: string, handler: (event: MessageEvent) => void) => void,
  queryClient: QueryClient,
): () => void {
  let connectedOnce = false;
  // The server sends rotate before its planned close. The close then fires one
  // error; a second error before the next connected is a failed reconnect.
  let planned: 'no' | 'rotate' | 'closed' = 'no';
  addEventListener('connected', () => {
    setLive(true);
    // The first connected event opens the stream; a later one means a
    // reconnect, which reconciles unless it followed a planned close.
    if (connectedOnce && planned !== 'closed') reconcile(queryClient);
    connectedOnce = true;
    planned = 'no';
  });
  addEventListener('rotate', () => {
    planned = 'rotate';
  });
  addEventListener('error', () => {
    setLive(false);
    planned = planned === 'rotate' ? 'closed' : 'no';
  });
  for (const type of HANDLED_TYPES) {
    addEventListener(type, (message) => {
      let event: AdminEvent;
      try {
        event = JSON.parse(message.data);
      } catch {
        return;
      }
      dispatch(event);
      invalidate(queryClient, event);
    });
  }
  return () => setLive(false);
}

// Mounted once in the shell: opens the admin event stream and turns each
// event into the query invalidations for what it changed. EventSource
// reconnects itself (the server asks for a 2s retry) and a reconnect that
// did not follow a rotate event reconciles what was missed.
export function useAdminEvents() {
  const queryClient = useQueryClient();
  useEffect(() => {
    const source = new EventSource('/api/v1/admin/events');
    const detach = attachAdminEvents((type, handler) => source.addEventListener(type, handler), queryClient);
    return () => {
      detach();
      source.close();
    };
  }, [queryClient]);
}

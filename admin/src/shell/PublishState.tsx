import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Link } from '@tanstack/react-router';
import { useEffect, useRef, useState } from 'react';
import { CloudUpload } from 'lucide-react';
import { api, type Profile } from '../api';
import { invalidatePublishState, publishStateKeys, type PublishStatus } from '../publish-state-query';
import { can } from '../capabilities';
import { publishingAccess, publishingErrorMessage, republishSite } from '../deploys';
import { formatDateTime } from '../format';
import { showToast } from '../toast';
import { Button } from '../ui/Button';
import { Popover } from '../ui/Overlay';
import './publish-state.css';

const updates = (count: number) => (count === 1 ? '1 update' : `${count} updates`);

function useDocumentVisible(): boolean {
  const [visible, setVisible] = useState(() => !document.hidden);
  useEffect(() => {
    const onChange = () => setVisible(!document.hidden);
    document.addEventListener('visibilitychange', onChange);
    return () => document.removeEventListener('visibilitychange', onChange);
  }, []);
  return visible;
}

function serverTime(status: PublishStatus, dataUpdatedAt: number, at = Date.now()): number {
  return Date.parse(status.now) + at - dataUpdatedAt;
}

function activeInterval(status: PublishStatus, dataUpdatedAt: number): number {
  if (status.state === 'publishing') return 3000;
  if (!status.goes_live_at) return 30_000;
  return Date.parse(status.goes_live_at) - serverTime(status, dataUpdatedAt) <= 5000 ? 3000 : 30_000;
}

function countdownText(goesLiveAt: string, serverNow: number): string {
  const left = Math.max(0, Math.ceil((Date.parse(goesLiveAt) - serverNow) / 1000));
  return `${Math.floor(left / 60)}:${String(left % 60).padStart(2, '0')}`;
}

export function publishStateText(status: PublishStatus, serverNow = Date.parse(status.now)): string {
  if (status.state === 'waiting' && !status.count) {
    return status.goes_live_at ? `Site publishes in ${countdownText(status.goes_live_at, serverNow)}` : 'Site waits to publish';
  }
  if (status.state === 'waiting') {
    if (!status.goes_live_at) return `${updates(status.count)} ${status.count === 1 ? 'waits' : 'wait'} to go live`;
    const verb = status.count === 1 ? 'goes' : 'go';
    return `${updates(status.count)} ${verb} live in ${countdownText(status.goes_live_at, serverNow)}`;
  }
  if (status.state === 'publishing') {
    const more = status.more === 1 ? '1 more waits' : `${status.more} more wait`;
    return `Publishing${status.count ? ` ${updates(status.count)}` : ''}…${status.more ? ` ${more}` : ''}`;
  }
  if (status.state === 'failed' && !status.count) return 'Publish failed';
  if (status.state === 'failed') return `${updates(status.count)} ${status.count === 1 ? 'is' : 'are'} not live`;
  if (status.state === 'held') return `${updates(status.count)} wait${status.count === 1 ? 's' : ''} for Publish now`;
  return '';
}

function liveMessage(count: number): string {
  if (!count) return 'Site is live';
  return `${updates(count)} ${count === 1 ? 'is' : 'are'} live`;
}

export function PublishState({ user }: { user: Profile }) {
  const queryClient = useQueryClient();
  const visible = useDocumentVisible();
  const [now, setNow] = useState(() => Date.now());
  const [live, setLive] = useState<{ count: number; until: number } | null>(null);
  const [announcement, setAnnouncement] = useState('');
  const outstanding = useRef<number | null>(null);
  const announcedState = useRef<string | undefined>(undefined);
  const { data, dataUpdatedAt } = useQuery({
    queryKey: publishStateKeys.all,
    queryFn: async ({ signal }) => (await api<{ data: PublishStatus }>('/publish-status', { signal })).data,
    enabled: visible,
    refetchInterval: (query) => {
      if (!visible) return false;
      const status = query.state.data;
      if (!status) return 30_000;
      if (live) return 3000;
      return activeInterval(status, query.state.dataUpdatedAt);
    },
  });
  const [open, setOpen] = useState(false);
  const publishNow = useMutation({
    mutationFn: () => republishSite(),
    onSuccess: () => {
      invalidatePublishState(queryClient);
      setOpen(false);
    },
    onError: (err) => showToast(publishingErrorMessage(err, 'Publish now')),
  });
  useEffect(() => {
    if (!data) return;
    if (data.state === 'waiting' || data.state === 'publishing' || data.state === 'failed') {
      outstanding.current = Math.max(outstanding.current ?? 0, data.count + data.more);
      setLive(null);
    } else if (data.state === 'idle' && outstanding.current !== null) {
      setLive({ count: outstanding.current, until: Date.now() + 6000 });
      outstanding.current = null;
    }
  }, [data]);
  useEffect(() => {
    if (!live) return;
    const timer = setTimeout(() => setLive(null), Math.max(0, live.until - Date.now()));
    return () => clearTimeout(timer);
  }, [live]);
  useEffect(() => {
    if (!data?.goes_live_at) return;
    const untilLastFive = Date.parse(data.goes_live_at) - serverTime(data, dataUpdatedAt) - 5000;
    if (untilLastFive <= 0) return;
    const timer = setTimeout(() => void queryClient.invalidateQueries({ queryKey: publishStateKeys.all }), untilLastFive);
    return () => clearTimeout(timer);
  }, [data, dataUpdatedAt, queryClient]);
  useEffect(() => {
    if (data?.state !== 'waiting') return;
    const timer = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(timer);
  }, [data?.state]);
  const liveText = live ? liveMessage(live.count) : '';
  const displayState = data?.state === 'idle' && liveText ? 'live' : data?.state;
  useEffect(() => {
    if (!data || displayState === announcedState.current) return;
    announcedState.current = displayState;
    if (displayState === 'waiting') {
      setAnnouncement(data.count ? `${updates(data.count)} ${data.count === 1 ? 'is' : 'are'} waiting to go live` : 'The site is waiting to publish');
    } else if (displayState === 'publishing') {
      setAnnouncement(data.count ? `Publishing ${updates(data.count)}` : 'Publishing');
    } else if (displayState === 'failed' || displayState === 'held') {
      setAnnouncement(publishStateText(data));
    } else if (displayState === 'live') {
      setAnnouncement(liveText);
    } else if (displayState === 'idle') {
      setAnnouncement('');
    }
  }, [data, displayState, liveText]);
  const serverNow = data ? serverTime(data, dataUpdatedAt, Math.max(now, dataUpdatedAt)) : 0;
  const text = data && data.state !== 'idle' ? publishStateText(data, serverNow) : liveText;
  const liveRegion = (
    <div className="visually-hidden" data-publish-state-live aria-live="polite" aria-atomic="true">
      {announcement}
    </div>
  );
  if (!data || !text) return liveRegion;
  const number = data.state === 'idle' ? live?.count : data.count + data.more;
  const mayPublish = can(user, 'deploys:run') || can(user, 'deploys:manage');
  return (
    <>
      {liveRegion}
      <Popover
        label="Publish state"
        open={open}
        onOpenChange={setOpen}
        align="end"
        trigger={
          <button type="button" className="shell-ps" aria-label={text}>
            <CloudUpload size={16} aria-hidden />
            <span className="shell-ps-text">{text}</span>
            {number ? <span className="shell-ps-count" aria-hidden>{number}</span> : null}
          </button>
        }
      >
        <div className="shell-ps-pop">
          <div className="shell-ps-h">{text}</div>
          {data.state === 'failed' && data.goes_live_at && (
            <p className="shell-ps-next">
              Sill tries again by itself: <time dateTime={new Date(data.goes_live_at).toISOString()}>{formatDateTime(data.goes_live_at)}</time>
            </p>
          )}
          {data.changes.length > 0 && (
            <ul className="shell-ps-list">
              {data.changes.map((change, index) => {
                const summary = change.summary.trim() || 'A change';
                return (
                  <li key={`${change.created_at}-${index}`} className="shell-ps-i">
                    {change.entry_id ? (
                      <Link to="/entries/$id" params={{ id: change.entry_id }} className="shell-ps-summary" onClick={() => setOpen(false)}>
                        {summary}
                      </Link>
                    ) : (
                      <span className="shell-ps-summary">{summary}</span>
                    )}
                    <span className="shell-ps-meta">
                      {change.actor?.name.trim() || 'System'} · <time dateTime={change.created_at}>{formatDateTime(change.created_at)}</time>
                    </span>
                  </li>
                );
              })}
            </ul>
          )}
          {data.hidden > 0 && <p className="shell-ps-hidden">{data.hidden === 1 ? '1 more change' : `${data.hidden} more changes`}</p>}
          <div className="shell-ps-actions">
            {mayPublish && (
              <Button size="sm" onClick={() => publishNow.mutate()} busy={publishNow.isPending}>
                Publish now
              </Button>
            )}
            {publishingAccess(user).page && (
              <Link to="/publishing" className="shell-ps-publishing" onClick={() => setOpen(false)}>
                Publishing
              </Link>
            )}
          </div>
        </div>
      </Popover>
    </>
  );
}

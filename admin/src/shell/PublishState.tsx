import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Link } from '@tanstack/react-router';
import { useEffect, useRef, useState } from 'react';
import { CloudUpload } from 'lucide-react';
import { api, type Profile } from '../api';
import { invalidatePublishState, publishStateKeys, type PublishStatus } from '../publish-state-query';
import { can } from '../capabilities';
import { siteQuery } from '../nav';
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

// A static site publishes about 30 seconds after a change, so a calm tab asks
// often enough to show other people's countdown.
const CALM_MS = { static: 10_000, live: 30_000 };

function activeInterval(status: PublishStatus, dataUpdatedAt: number, calm: number): number {
  if (status.state === 'publishing') return 3000;
  if (!status.goes_live_at) return calm;
  return Date.parse(status.goes_live_at) - serverTime(status, dataUpdatedAt) <= 5000 ? 3000 : calm;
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

// What this tab saw since the status appeared: the most updates outstanding,
// and the build it saw last: whether it was the only one, and its count unless
// more waited behind it.
interface Trail {
  most: number;
  run: number | null;
  onlyRun: boolean;
  number: number | null;
}

interface Seen {
  status?: PublishStatus;
  trail?: Trail;
  live?: { text: string; number: number | null };
}

function see({ trail, live }: Seen, status: PublishStatus): Seen {
  if (status.state === 'held') return { status, ...(trail && { trail }) };
  if (status.state === 'idle') {
    if (!trail) return { status, ...(live && { live }) };
    if (!trail.most) return { status, live: { text: 'Site is live', number: null } };
    const certain = trail.onlyRun && trail.number === trail.most && trail.run === status.run_id;
    if (!certain) return { status, live: { text: 'All updates are live', number: null } };
    return { status, live: { text: `${updates(trail.most)} ${trail.most === 1 ? 'is' : 'are'} live`, number: trail.most } };
  }
  const next = { ...(trail ?? { run: null, onlyRun: true, number: null }), most: Math.max(trail?.most ?? 0, status.count + status.more) };
  if (status.state === 'publishing') {
    next.onlyRun &&= next.run === null || next.run === status.run_id;
    next.run = status.run_id;
    next.number = status.more ? null : status.count;
  }
  return { status, trail: next };
}

export function PublishState({ user }: { user: Profile }) {
  const queryClient = useQueryClient();
  const visible = useDocumentVisible();
  const [now, setNow] = useState(() => Date.now());
  const [seen, setSeen] = useState<Seen>({});
  const [open, setOpen] = useState(false);
  const [announcement, setAnnouncement] = useState('');
  const announcedState = useRef<string | undefined>(undefined);
  const calm = CALM_MS[useQuery(siteQuery).data?.effective_render_mode === 'static' ? 'static' : 'live'];
  const live = seen.live;
  const { data, dataUpdatedAt } = useQuery({
    queryKey: publishStateKeys.all,
    queryFn: async ({ signal }) => (await api<{ data: PublishStatus }>('/publish-status', { signal })).data,
    enabled: visible,
    refetchInterval: (query) => {
      if (!visible) return false;
      const status = query.state.data;
      if (!status) return calm;
      if (live) return 3000;
      return activeInterval(status, query.state.dataUpdatedAt, calm);
    },
  });
  // During render, not in an effect: a frame without a text would take the
  // button away, and the focus with it.
  if (data && data !== seen.status) setSeen(see(seen, data));
  const publishNow = useMutation({
    mutationFn: () => republishSite(),
    onSuccess: () => {
      invalidatePublishState(queryClient);
      setOpen(false);
    },
    onError: (err) => showToast(publishingErrorMessage(err, 'Publish now')),
  });
  useEffect(() => {
    if (!live) return;
    const timer = setInterval(() => {
      if (!open && !document.activeElement?.closest('.shell-ps')) setSeen(({ live: _, ...rest }) => rest);
    }, 6000);
    return () => clearInterval(timer);
  }, [live, open]);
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
  const liveText = live?.text ?? '';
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
  const number = data.state === 'idle' ? live?.number : data.count + data.more;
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

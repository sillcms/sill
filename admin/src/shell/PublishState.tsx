import { useQuery, useQueryClient, type QueryClient } from '@tanstack/react-query';
import { useEffect, useRef, useState } from 'react';
import { CloudUpload } from 'lucide-react';
import type { components } from '../../../web/src/lib/api/admin-schema';
import { api, type Profile } from '../api';
import './publish-state.css';

export type PublishStatus = components['schemas']['PublishStatus'];

export const publishStateKeys = {
  all: ['publish-state'] as const,
};

export function invalidatePublishState(queryClient: QueryClient) {
  void queryClient.invalidateQueries({ queryKey: publishStateKeys.all });
}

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
  if (status.state !== 'waiting' || !status.goes_live_at) return 30_000;
  return Date.parse(status.goes_live_at) - serverTime(status, dataUpdatedAt) <= 5000 ? 3000 : 30_000;
}


function countdownText(status: PublishStatus, serverNow: number): string {
  if (!status.goes_live_at) return '0:00';
  const left = Math.max(0, Math.ceil((Date.parse(status.goes_live_at) - serverNow) / 1000));
  return `${Math.floor(left / 60)}:${String(left % 60).padStart(2, '0')}`;
}

export function publishStateText(status: PublishStatus, serverNow = Date.parse(status.now)): string {
  if (status.state === 'waiting') {
    const verb = status.count === 1 ? 'goes' : 'go';
    return `${updates(status.count)} ${verb} live in ${countdownText(status, serverNow)}`;
  }
  if (status.state === 'publishing') {
    const more = status.more === 1 ? '1 more waits' : `${status.more} more wait`;
    return `Publishing ${updates(status.count)}…${status.more ? ` ${more}` : ''}`;
  }
  if (status.state === 'failed') return `${updates(status.count)} ${status.count === 1 ? 'is' : 'are'} not live`;
  if (status.state === 'held') return `${updates(status.count)} wait${status.count === 1 ? 's' : ''} for Publish now`;
  return '';
}

export function PublishState({ user }: { user: Profile }) {
  void user;
  const queryClient = useQueryClient();
  const visible = useDocumentVisible();
  const [now, setNow] = useState(() => Date.now());
  const [live, setLive] = useState<{ count: number; until: number } | null>(null);
  const outstanding = useRef(0);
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
  useEffect(() => {
    if (!data) return;
    if (data.state === 'waiting' || data.state === 'publishing') {
      outstanding.current = Math.max(outstanding.current, data.count + data.more);
      setLive(null);
    } else if (data.state === 'idle' && outstanding.current > 0) {
      setLive({ count: outstanding.current, until: Date.now() + 6000 });
      outstanding.current = 0;
    }
  }, [data]);
  useEffect(() => {
    if (!live) return;
    const timer = setTimeout(() => setLive(null), Math.max(0, live.until - Date.now()));
    return () => clearTimeout(timer);
  }, [live]);
  useEffect(() => {
    if (!data || data.state !== 'waiting' || !data.goes_live_at) return;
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
  const liveText = live ? `${updates(live.count)} ${live.count === 1 ? 'is' : 'are'} live` : '';
  if (!data || (data.state === 'idle' && !liveText)) return null;
  const serverNow = serverTime(data, dataUpdatedAt, now);
  const text = data.state === 'idle' ? liveText : publishStateText(data, serverNow);
  if (!text) return null;
  return (
    <button type="button" className="shell-ps" aria-label={text}>
      <CloudUpload size={16} aria-hidden />
      <span className="shell-ps-text">{text}</span>
      <span className="shell-ps-count" aria-hidden>{data.count}</span>
    </button>
  );
}

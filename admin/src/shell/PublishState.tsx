import { useQuery, type QueryClient } from '@tanstack/react-query';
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

function countdownText(status: PublishStatus): string {
  if (!status.goes_live_at) return '0:00';
  const left = Math.max(0, Math.ceil((Date.parse(status.goes_live_at) - Date.parse(status.now)) / 1000));
  return `${Math.floor(left / 60)}:${String(left % 60).padStart(2, '0')}`;
}

export function publishStateText(status: PublishStatus): string {
  if (status.state === 'waiting') return `${updates(status.count)} go live in ${countdownText(status)}`;
  return '';
}

export function PublishState({ user }: { user: Profile }) {
  void user;
  const { data } = useQuery({
    queryKey: publishStateKeys.all,
    queryFn: async ({ signal }) => (await api<{ data: PublishStatus }>('/publish-status', { signal })).data,
    refetchInterval: 30_000,
  });
  if (!data || data.state === 'idle') return null;
  const text = publishStateText(data);
  if (!text) return null;
  return (
    <button type="button" className="shell-ps" aria-label={text}>
      <CloudUpload size={16} aria-hidden />
      <span className="shell-ps-text">{text}</span>
      <span className="shell-ps-count" aria-hidden>{data.count}</span>
    </button>
  );
}

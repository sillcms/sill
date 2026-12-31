import { ApiError, api } from './api';
import type { DeployRun } from './deploys';

const POLL_MS = 3000;
const WATCH_MS = 5 * 60_000;

export type EntryPublishState = 'waiting' | 'succeeded' | 'failed' | 'unavailable';

export async function fetchDeployRuns(limit = 100, signal?: AbortSignal): Promise<DeployRun[]> {
  const params = new URLSearchParams({ limit: String(limit) });
  return (await api<{ data: DeployRun[] }>(`/deploys?${params}`, signal ? { signal } : {})).data;
}

// The runs are newest first, so the first one that started with the write and
// names the entry is the write's own publish. A run already going when the
// write committed cannot hold it.
export function runHoldingEntryPublish(runs: readonly DeployRun[], entryId: string, since: string): DeployRun | undefined {
  const writtenAt = Date.parse(since);
  return runs.find((run) => run.entry_ids.includes(entryId) && Date.parse(run.started_at) >= writtenAt);
}

export async function entryPublishState(entryId: string, since: string, signal?: AbortSignal): Promise<EntryPublishState> {
  let runs: DeployRun[];
  try {
    runs = await fetchDeployRuns(100, signal);
  } catch (err) {
    if (err instanceof ApiError && (err.status === 401 || err.status === 403)) return 'unavailable';
    return 'waiting';
  }
  const run = runHoldingEntryPublish(runs, entryId, since);
  if (!run || run.status === 'running') return 'waiting';
  return run.status === 'succeeded' ? 'succeeded' : 'failed';
}

// Polls until the publish settles, the reader may not see deploy runs, or five
// minutes pass. The first read is immediate; later ones wait three seconds.
export function watchEntryPublish(entryId: string, since: string, onSettled: (state: 'succeeded' | 'failed') => void): () => void {
  const controller = new AbortController();
  const started = Date.now();
  let stopped = false;
  let timer: ReturnType<typeof setTimeout> | undefined;
  const stop = () => {
    stopped = true;
    controller.abort();
    if (timer !== undefined) clearTimeout(timer);
  };
  const check = async () => {
    if (stopped) return;
    if (Date.now() - started >= WATCH_MS) {
      stop();
      return;
    }
    const state = await entryPublishState(entryId, since, controller.signal);
    if (stopped) return;
    if (state === 'unavailable') {
      stop();
      return;
    }
    if (state !== 'waiting') {
      stop();
      onSettled(state);
      return;
    }
    timer = setTimeout(() => void check(), POLL_MS);
  };
  void check();
  return stop;
}

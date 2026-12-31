import { ApiError, api, storedIdSegment } from './api';
import type { DeployRun } from './deploys';
import type { Entry } from './entries';
import type { AdminSite } from './nav';

const POLL_MS = 3000;
const WATCH_MS = 5 * 60_000;

export type SettledPublish = 'done' | 'failed' | 'overtaken' | 'held';
type EntryPublishState = SettledPublish | 'waiting' | 'unavailable';

// The newest run that started with or after the write and holds a change of the
// entry. A run already going when the write was committed can't hold it.
async function runHoldingChange(entry: string, since: string, signal: AbortSignal): Promise<DeployRun | undefined> {
  const params = new URLSearchParams({ entry, since, limit: '1' });
  return (await api<{ data: DeployRun[] }>(`/deploys?${params}`, { signal })).data[0];
}

// One run can hold several people's changes to the same entry, so a finished
// run counts as this change only while the entry is still live, or still off
// the site, as the change left it. A run also succeeds when the upload to the
// host was switched off after the editor loaded, so that is read again.
async function entryPublishState(entryId: string, since: string, live: boolean, signal: AbortSignal): Promise<EntryPublishState> {
  try {
    const run = await runHoldingChange(entryId, since, signal);
    if (!run || run.status === 'running') return 'waiting';
    if (run.status !== 'succeeded') return 'failed';
    const [entry, site] = await Promise.all([
      api<{ data: Entry }>(`/entries/${storedIdSegment(entryId)}`, { signal }),
      api<{ data: AdminSite }>('/site', { signal }),
    ]);
    if (site.data.automatic_publishing === false) return 'held';
    return (entry.data.status === 'published') === live ? 'done' : 'overtaken';
  } catch (err) {
    return err instanceof ApiError && [401, 403, 404].includes(err.status) ? 'unavailable' : 'waiting';
  }
}

// Polls until the publish settles, the reader may not see its state, or five
// minutes pass. The first read is immediate; later ones wait three seconds.
export function watchEntryPublish(entryId: string, since: string, live: boolean, onSettled: (state: SettledPublish) => void): () => void {
  const controller = new AbortController();
  let timer: ReturnType<typeof setTimeout> | undefined;
  const stop = () => {
    controller.abort();
    clearTimeout(timer);
    clearTimeout(deadline);
  };
  const deadline = setTimeout(stop, WATCH_MS);
  const check = async () => {
    const state = await entryPublishState(entryId, since, live, controller.signal);
    if (controller.signal.aborted) return;
    if (state === 'waiting') {
      timer = setTimeout(() => void check(), POLL_MS);
      return;
    }
    stop();
    if (state !== 'unavailable') onSettled(state);
  };
  void check();
  return stop;
}

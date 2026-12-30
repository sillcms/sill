import { queryOptions } from '@tanstack/react-query';
import type { components } from '../../web/src/lib/api/admin-schema';
import { ApiError, api, type Fetcher } from './api';
import { can, type HasCapabilities } from './capabilities';
import type { BadgeTone } from './ui/Badge';

export type DeployRun = components['schemas']['Deploy'];
export type DeployHook = components['schemas']['DeployHook'];
export type DeployHookInput = components['schemas']['DeployHookInput'];

export const HISTORY_PAGE_SIZE = 20;

export const deployKeys = {
  all: ['deploys'] as const,
  history: (page: number) => [...deployKeys.all, 'list', { page }] as const,
  hooks: () => [...deployKeys.all, 'hooks'] as const,
};

// One row past the page is asked for, so "Next" knows whether another page
// exists: the history endpoint returns no total.
export async function fetchDeployHistory(page: number, signal?: AbortSignal, fetcher?: Fetcher) {
  const params = new URLSearchParams({
    limit: String(HISTORY_PAGE_SIZE + 1),
    offset: String((page - 1) * HISTORY_PAGE_SIZE),
  });
  const runs = (await api<{ data: DeployRun[] }>(`/deploys?${params}`, signal ? { signal } : {}, fetcher)).data;
  return { runs: runs.slice(0, HISTORY_PAGE_SIZE), hasNext: runs.length > HISTORY_PAGE_SIZE };
}

export const deployHistoryQuery = (page: number) =>
  queryOptions({
    queryKey: deployKeys.history(page),
    queryFn: ({ signal }) => fetchDeployHistory(page, signal),
  });

export const deployHooksQuery = queryOptions({
  queryKey: deployKeys.hooks(),
  queryFn: async ({ signal }) => (await api<{ data: DeployHook[] }>('/deploy-hooks', { signal })).data,
});

export function republishSite(fetcher?: Fetcher) {
  return api<void>('/deploys', { method: 'POST' }, fetcher);
}

export function retryDeploy(id: number, fetcher?: Fetcher) {
  return api<void>(`/deploys/${id}/retry`, { method: 'POST' }, fetcher);
}

export function purgeAddresses(paths: string[], fetcher?: Fetcher) {
  return api<void>('/cache/purge', { method: 'POST', body: JSON.stringify({ paths }) }, fetcher);
}

export function updateDeployHook(name: string, input: DeployHookInput, fetcher?: Fetcher) {
  return api<{ data: DeployHook }>(
    `/deploy-hooks/${encodeURIComponent(name)}`,
    { method: 'PATCH', body: JSON.stringify(input) },
    fetcher,
  ).then((r) => r.data);
}

export function runDeployHook(name: string, fetcher?: Fetcher) {
  return api<void>(`/deploy-hooks/${encodeURIComponent(name)}/run`, { method: 'POST' }, fetcher);
}

// What each part of the Publishing page needs, from the guard of the route
// behind it: POST /deploys, the history, the live state and the self-hosted
// files take deploys:run or deploys:manage, POST /cache/purge
// cache:purge_paths, the hooks routes deploys:manage, and POST /cache/clear
// settings:manage. The page and its navigation item show when any section is
// available.
export function publishingAccess(who: HasCapabilities) {
  const run = can(who, 'deploys:run') || can(who, 'deploys:manage');
  const sections = {
    republish: run,
    purge: can(who, 'cache:purge_paths'),
    history: run,
    siteZip: run,
    hooks: can(who, 'deploys:manage'),
    clearAll: can(who, 'settings:manage'),
  };
  return { page: Object.values(sections).some(Boolean), ...sections };
}

// POST /deploys/:id/retry refuses hook, cache_purge and unknown runs and runs
// still going, and a cache clear also needs settings:manage.
export function canRunAgain(run: DeployRun, who: HasCapabilities): boolean {
  if (run.status === 'running' || !can(who, 'deploys:manage')) return false;
  if (run.kind === 'publish' || run.kind === 'republish') return true;
  return run.kind === 'cache_clear' && can(who, 'settings:manage');
}

export function hasRunningRun(runs: readonly DeployRun[]): boolean {
  return runs.some((run) => run.status === 'running');
}

const kindLabels: Record<DeployRun['kind'], string> = {
  unknown: 'Publish',
  publish: 'Publish',
  republish: 'Republish',
  hook: 'Deploy hook',
  cache_clear: 'Cache clear',
  cache_purge: 'Cache purge',
};

// The "What" column: the hook a hook run called, else the run's summary, or
// its kind for rows recorded before summaries were.
export function runWhat(run: DeployRun): string {
  if (run.kind === 'hook' && run.hook_name) return `Ran hook ${run.hook_name}`;
  if (run.summary.trim()) return run.summary.trim();
  return kindLabels[run.kind];
}

export function runKindLabel(run: DeployRun): string {
  return kindLabels[run.kind];
}

export function runActorLabel(run: DeployRun): string {
  const name = run.actor?.name.trim() || 'System';
  const admin = run.impersonator?.name.trim();
  return admin ? `${name} (by ${admin}, viewing as)` : name;
}

export function runStatus(run: DeployRun): { label: string; tone: BadgeTone } {
  if (run.status === 'running') return { label: 'Running', tone: 'info' };
  if (run.status === 'succeeded') return { label: 'Succeeded', tone: 'ok' };
  return { label: 'Failed', tone: 'err' };
}

export function pageCount(done: number | null, total: number | null): string | undefined {
  if (done === null && total === null) return undefined;
  if (done !== null && total !== null) return `${done} of ${total} pages`;
  const n = done ?? total ?? 0;
  return `${n} ${n === 1 ? 'page' : 'pages'}`;
}

// The details line under a run: progress while running, where and why a
// failed run stopped, a hook's HTTP answer, or the page count.
export function runDetails(run: DeployRun): string[] {
  const out: string[] = [];
  const pages = pageCount(run.pages_done, run.pages_total);
  if (run.status === 'failed') {
    if (run.failed_page) out.push(`Stopped at ${run.failed_page}`);
    if (run.failure_reason) out.push(run.failure_reason);
  }
  if (pages) out.push(pages);
  if (run.kind === 'hook' && run.http_status !== null) out.push(`HTTP ${run.http_status}`);
  return out;
}

export type AddressList = { paths: string[]; invalid: string[] };

export const MAX_PURGE_PATHS = 50;
export const MAX_PURGE_PATH_LENGTH = 2048;

// Addresses are typed one per line or separated by spaces or commas. A full
// URL is reduced to its path, since an editor often pastes one from the site.
export function parseAddresses(text: string): AddressList {
  const paths: string[] = [];
  const invalid: string[] = [];
  for (const raw of text.split(/[\s,]+/)) {
    if (!raw) continue;
    let path = raw;
    if (/^https?:\/\//i.test(raw)) {
      try {
        path = new URL(raw).pathname;
      } catch {
        invalid.push(raw);
        continue;
      }
    }
    if (!path.startsWith('/') || path.startsWith('//') || [...path].length > MAX_PURGE_PATH_LENGTH) {
      invalid.push(raw);
      continue;
    }
    if (!paths.includes(path)) paths.push(path);
  }
  return { paths, invalid };
}

function waitText(err: ApiError): string {
  const secs = err.retryAfter;
  if (!secs) return 'Wait a minute and try again.';
  return secs < 60 ? `Try again in ${secs} ${secs === 1 ? 'second' : 'seconds'}.` : `Try again in ${Math.ceil(secs / 60)} minutes.`;
}

// The toast for a failed publishing action. 429 names the wait from
// Retry-After, 409 explains a run that cannot start, 403 says who may.
export function publishingErrorMessage(err: unknown, action: string): string {
  if (!(err instanceof ApiError)) return 'Could not reach the server.';
  if (err.status === 429) return `${action}: too many requests. ${waitText(err)}`;
  if (err.status === 403) return `${action}: your role does not allow this.`;
  if (err.status === 409) return `${action}: ${conflictText(err)}`;
  if (err.status >= 500) return `${action}: the server had an error. Try again.`;
  return `${action}: ${err.message}`;
}

function conflictText(err: ApiError): string {
  const detail = err.message.trim();
  if (!detail) return 'it cannot run right now.';
  return detail.endsWith('.') ? detail : `${detail}.`;
}

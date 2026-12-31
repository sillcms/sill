/// <reference types="bun" />
import { holder } from './test-capabilities';
import { describe, expect, test } from 'bun:test';
import { ApiError } from './api';
import {
  canRunAgain,
  type DeployHook,
  type DeployRun,
  fetchDeployHistory,
  HISTORY_PAGE_SIZE,
  hasRunningRun,
  parseAddresses,
  publishingAccess,
  publishingErrorMessage,
  purgeAddresses,
  republishSite,
  retryDeploy,
  runActorLabel,
  runDeployHook,
  runDetails,
  runWhat,
  updateDeployHook,
} from './deploys';

function run(over: Partial<DeployRun> = {}): DeployRun {
  return {
    id: 1,
    kind: 'publish',
    status: 'succeeded',
    actor: { id: 'u1', name: 'Ada Admin' },
    upload_skipped: false,
    summary: 'Published About',
    started_at: '2026-12-17T10:00:00Z',
    finished_at: '2026-12-17T10:00:04Z',
    duration_ms: 4000,
    pages_total: 12,
    pages_done: 12,
    failed_page: '',
    failure_reason: '',
    hook_name: '',
    http_status: null,
    ...over,
  };
}

// The status text c.SendStatus writes on a 202 with no body.
const accepted = () => new Response('Accepted', { status: 202 });

describe('publishingAccess', () => {
  test('an editor republishes and clears addresses but sees the history but no hooks or clear everything', () => {
    expect(publishingAccess(holder('editor'))).toEqual({
      page: true,
      republish: true,
      purge: true,
      history: true,
      siteZip: true,
      hooks: false,
      clearAll: false,
    });
  });

  test.each([
    ['deploys:run', { page: true, republish: true, purge: false, history: true, siteZip: true, hooks: false, clearAll: false }],
    ['deploys:manage', { page: true, republish: true, purge: false, history: true, siteZip: true, hooks: true, clearAll: false }],
    ['cache:purge_paths', { page: true, republish: false, purge: true, history: false, siteZip: false, hooks: false, clearAll: false }],
    ['settings:manage', { page: true, republish: false, purge: false, history: false, siteZip: false, hooks: false, clearAll: true }],
  ])('a token with only %s gets just the sections its routes allow', (capability, want) => {
    expect(publishingAccess({ capabilities: [capability] })).toEqual(want);
  });

  test('an administrator sees every section', () => {
    expect(Object.values(publishingAccess(holder('administrator'))).every(Boolean)).toBe(true);
  });

  test('authors and contributors cannot open the page', () => {
    expect(publishingAccess(holder('author')).page).toBe(false);
    expect(publishingAccess(holder('contributor')).page).toBe(false);
    expect(publishingAccess({ capabilities: [] }).page).toBe(false);
  });
});

describe('canRunAgain', () => {
  test('an administrator runs a finished publish, republish or cache clear again', () => {
    expect(canRunAgain(run({ kind: 'publish' }), holder('administrator'))).toBe(true);
    expect(canRunAgain(run({ kind: 'republish', status: 'failed' }), holder('administrator'))).toBe(true);
    expect(canRunAgain(run({ kind: 'cache_clear' }), holder('administrator'))).toBe(true);
  });

  test('runs the API refuses get no Run again', () => {
    expect(canRunAgain(run({ status: 'running' }), holder('administrator'))).toBe(false);
    expect(canRunAgain(run({ kind: 'hook' }), holder('administrator'))).toBe(false);
    expect(canRunAgain(run({ kind: 'cache_purge' }), holder('administrator'))).toBe(false);
    expect(canRunAgain(run({ kind: 'unknown' }), holder('administrator'))).toBe(false);
  });

  test('an editor never gets Run again', () => {
    expect(canRunAgain(run(), holder('editor'))).toBe(false);
  });
});

describe('row text', () => {
  test('runWhat names the hook, else the summary, else the kind', () => {
    expect(runWhat(run({ summary: '  Published About ' }))).toBe('Published About');
    expect(runWhat(run({ kind: 'hook', summary: '9 changes', hook_name: 'netlify' }))).toBe('Ran hook netlify');
    expect(runWhat(run({ kind: 'unknown', summary: '' }))).toBe('Publish');
  });

  test('runActorLabel names the system for a run with no actor', () => {
    expect(runActorLabel(run())).toBe('Ada Admin');
    expect(runActorLabel(run({ actor: null }))).toBe('System');
  });

  test('runActorLabel names the administrator who was viewing as the actor', () => {
    const viewed = run({ impersonator: { id: 'u2', name: 'Root Admin' } });
    expect(runActorLabel(viewed)).toBe('Ada Admin (by Root Admin, viewing as)');
  });

  test('runDetails shows where and why a run failed, progress and a hook status', () => {
    expect(
      runDetails(run({ status: 'failed', failed_page: '/blog/x', failure_reason: 'The build failed.', pages_done: 3, pages_total: null })),
    ).toEqual(['Stopped at /blog/x', 'The build failed.', '3 pages']);
    expect(runDetails(run({ status: 'running', pages_done: 4, pages_total: 10 }))).toEqual(['4 of 10 pages']);
    expect(runDetails(run({ kind: 'hook', pages_done: null, pages_total: null, http_status: 204 }))).toEqual(['HTTP 204']);
  });

  test('hasRunningRun spots a run in progress', () => {
    expect(hasRunningRun([run(), run({ id: 2, status: 'running' })])).toBe(true);
    expect(hasRunningRun([run()])).toBe(false);
  });
});

describe('parseAddresses', () => {
  test('takes lines, spaces and commas, keeps order and drops repeats', () => {
    expect(parseAddresses('/about\n/blog/hello, /about  /contact')).toEqual({
      paths: ['/about', '/blog/hello', '/contact'],
      invalid: [],
    });
  });

  test('reduces a pasted URL to its path', () => {
    expect(parseAddresses('https://example.test/about?x=1').paths).toEqual(['/about']);
  });

  test('rejects what the API rejects', () => {
    expect(parseAddresses('about //evil.example /ok').invalid).toEqual(['about', '//evil.example']);
    expect(parseAddresses(`/${'a'.repeat(2048)}`).invalid).toHaveLength(1);
  });
});

describe('publishingErrorMessage', () => {
  test('a 429 names the wait from Retry-After', () => {
    expect(publishingErrorMessage(new ApiError(429, 'x', undefined, [], {}, 42), 'Republish')).toBe(
      'Republish: too many requests. Try again in 42 seconds.',
    );
    expect(publishingErrorMessage(new ApiError(429, 'x', undefined, [], {}, 120), 'Republish')).toBe(
      'Republish: too many requests. Try again in 2 minutes.',
    );
    expect(publishingErrorMessage(new ApiError(429, 'x'), 'Republish')).toBe(
      'Republish: too many requests. Wait a minute and try again.',
    );
  });

  test('409, 403 and 5xx get their own sentences', () => {
    expect(publishingErrorMessage(new ApiError(409, 'deploy run is still running'), 'Run again')).toBe(
      'Run again: deploy run is still running.',
    );
    expect(publishingErrorMessage(new ApiError(403, 'forbidden'), 'Run again')).toBe('Run again: your role does not allow this.');
    expect(publishingErrorMessage(new ApiError(500, 'boom'), 'Run again')).toBe('Run again: the server had an error. Try again.');
    expect(publishingErrorMessage(new Error('offline'), 'Run again')).toBe('Could not reach the server.');
  });
});

describe('requests', () => {
  test('api reads Retry-After on a 429', async () => {
    const err = await republishSite(async () =>
      new Response(JSON.stringify({ detail: 'too many deploys' }), { status: 429, headers: { 'Retry-After': '17' } }),
    ).catch((e: unknown) => e);
    expect(err).toBeInstanceOf(ApiError);
    expect(err instanceof ApiError && err.retryAfter).toBe(17);
  });

  test('the history asks for one row past the page and reports whether more exist', async () => {
    let seen = '';
    const rows = Array.from({ length: HISTORY_PAGE_SIZE + 1 }, (_, i) => run({ id: i + 1 }));
    const got = await fetchDeployHistory(2, undefined, async (url) => {
      seen = url;
      return Response.json({ data: rows });
    });
    expect(seen).toBe(`/api/v1/admin/deploys?limit=${HISTORY_PAGE_SIZE + 1}&offset=${HISTORY_PAGE_SIZE}`);
    expect(got.runs).toHaveLength(HISTORY_PAGE_SIZE);
    expect(got.hasNext).toBe(true);
    const last = await fetchDeployHistory(1, undefined, async () => Response.json({ data: rows.slice(0, 3) }));
    expect(last.hasNext).toBe(false);
  });

  test('writes hit the right addresses and accept a bodiless 202', async () => {
    const calls: Array<[string, string | undefined, unknown]> = [];
    const fetcher = async (url: string, init: RequestInit) => {
      calls.push([url, init.method, init.body]);
      return accepted();
    };
    await republishSite(fetcher);
    await retryDeploy(7, fetcher);
    await purgeAddresses(['/about'], fetcher);
    await runDeployHook('my hook', fetcher);
    expect(calls).toEqual([
      ['/api/v1/admin/deploys', 'POST', undefined],
      ['/api/v1/admin/deploys/7/retry', 'POST', undefined],
      ['/api/v1/admin/cache/purge', 'POST', JSON.stringify({ paths: ['/about'] })],
      ['/api/v1/admin/deploy-hooks/my%20hook/run', 'POST', undefined],
    ]);
  });

  test('updateDeployHook patches only the fields given', async () => {
    let body: unknown;
    const hook: DeployHook = { name: 'netlify', url: 'https://api.netlify.com/…abcd', enabled: false, runs: 'manual', last_run: null };
    const got = await updateDeployHook('netlify', { enabled: false }, async (url, init) => {
      body = init.body;
      expect(url).toBe('/api/v1/admin/deploy-hooks/netlify');
      expect(init.method).toBe('PATCH');
      return Response.json({ data: hook });
    });
    expect(body).toBe(JSON.stringify({ enabled: false }));
    expect(got).toEqual(hook);
  });
});

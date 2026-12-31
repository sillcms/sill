import { zodResolver } from '@hookform/resolvers/zod';
import { keepPreviousData, noop, useMutation, useQuery, useQueryClient, useSuspenseQuery } from '@tanstack/react-query';
import { createFileRoute } from '@tanstack/react-router';
import { useEffect, useRef, useState } from 'react';
import { useForm } from 'react-hook-form';
import { z } from 'zod';
import { useAdminEventsLive } from '../../admin-events';
import { checkSecondStep } from '../../account-security';
import { ApiError, sessionQuery } from '../../api';
import {
  cacheKeys,
  cacheStatusQuery,
  cdnTestErrorMessage,
  cdnTestResultMessage,
  clearCacheErrorMessage,
  clearSiteCache,
  purgeStatusLabel,
  setCDNPurge,
  testCDNConnection,
} from '../../cache';
import {
  canRunAgain,
  type DeployHook,
  type DeployRun,
  deployHistoryQuery,
  deployHooksQuery,
  deployKeys,
  HISTORY_PAGE_SIZE,
  hasRunningRun,
  MAX_PURGE_PATHS,
  pageCount,
  parseAddresses,
  publishingAccess,
  publishingErrorMessage,
  purgeAddresses,
  republishSite,
  retryDeploy,
  runActorLabel,
  runDeployHook,
  runDetails,
  runKindLabel,
  runStatus,
  runWhat,
  updateDeployHook,
} from '../../deploys';
import { invalidatePublishState } from '../../publish-state-query';
import {
  createSiteZip,
  siteZipAddress,
  siteZipFileCount,
  siteZipKeys,
  siteZipMadeAt,
  siteZipMissingText,
  siteZipQuery,
  siteZipDownloadURL,
} from '../../sitezip';
import { can, type HasCapabilities } from '../../capabilities';
import { formatDateTime } from '../../format';
import { durationText, homeKeys, liveDeployQuery, type DeployLiveState } from '../../home';
import { PublishingHostCard } from '../../publishing-host-card';
import { connectionFailure, isPublishingHostFailure, publishingHostKeys, publishingHostStatusQuery } from '../../publishing-host';
import { showToast } from '../../toast';
import { Badge } from '../../ui/Badge';
import { Button } from '../../ui/Button';
import { Switch } from '../../ui/Choice';
import { Field, Textarea } from '../../ui/Field';
import { Dialog } from '../../ui/Overlay';
import { Card, EmptyState, LoadError, Page, PageHeader, PrevNext, SkeletonRows } from '../../ui/Page';
import { Select } from '../../ui/Select';
import '../../publishing.css';

const PublishingSearch = z.object({
  page: z.number().int().positive().default(1).catch(1),
});

export const Route = createFileRoute('/_app/publishing')({
  validateSearch: PublishingSearch,
  loaderDeps: ({ search }) => ({ page: search.page }),
  loader: ({ context, deps }) => {
    const me = context.queryClient.getQueryData(sessionQuery.queryKey);
    if (!me) return;
    const access = publishingAccess(me);
    if (access.history) {
      void context.queryClient.query(deployHistoryQuery(deps.page)).catch(noop);
      void context.queryClient.query(liveDeployQuery).catch(noop);
    }
    if (access.hooks) void context.queryClient.query(deployHooksQuery).catch(noop);
  },
  component: PublishingPage,
});

// While the event stream is down, the page polls until a run it started or
// sees running has finished.
const POLL_MS = 3000;
const WATCH_MS = 60_000;

function PublishingPage() {
  const { data: me } = useSuspenseQuery(sessionQuery);
  const access = publishingAccess(me);
  const hostStatus = useQuery({ ...publishingHostStatusQuery, enabled: access.history && can(me, 'integrations:read') });
  const queryClient = useQueryClient();
  const [watchUntil, setWatchUntil] = useState(0);
  const watch = () => setWatchUntil(Date.now() + WATCH_MS);

  const republish = useMutation({
    mutationFn: () => republishSite(),
    meta: { errorMessage: (err) => publishingErrorMessage(err, 'Republish') },
    onSuccess: () => {
      showToast('Republish queued.');
      watch();
      void queryClient.invalidateQueries({ queryKey: deployKeys.all });
      void queryClient.invalidateQueries({ queryKey: homeKeys.live() });
      invalidatePublishState(queryClient);
    },
  });

  if (!access.page) {
    return (
      <Page>
        <PageHeader title="Publishing" />
        <p className="pg-alert" role="alert">
          Your role cannot publish the site.
        </p>
      </Page>
    );
  }

  const connection = hostStatus.data?.connection;
  const uploadAvailable = hostStatus.data?.upload_available === true;
  const connectedHostPublishes = Boolean(uploadAvailable && hostStatus.data?.connected && connection?.enabled && !connection.restored);
  // An environment connection's card explains no failure, whatever is stored.
  const hostCardFailure = connectedHostPublishes && !hostStatus.data?.environment && connection && isPublishingHostFailure(connection.kind, connectionFailure(connection) ?? '') ? connectionFailure(connection) : null;
  const hostPublishes = Boolean(uploadAvailable && (hostStatus.data?.environment || connectedHostPublishes));
  return (
    <Page className="pb">
      <PageHeader
        title="Publishing"
        sub="What was published, when and by whom. Republish the site or clear cached pages."
        actions={
          access.republish && (
            <Button variant="primary" onClick={() => republish.mutate()} busy={republish.isPending}>
              {republish.isPending ? 'Queuing…' : hostPublishes ? 'Publish now' : 'Republish site'}
            </Button>
          )
        }
      />
      {access.history && (
        <>
          <PublishingHostCard />
          <LiveStatusCard hostCardFailure={hostCardFailure} />
          <HistoryCard hostCardFailure={hostCardFailure} who={me} watchUntil={watchUntil} onQueued={watch} />
        </>
      )}
      {access.siteZip && <SiteZipCard />}
      {(access.purge || access.clearAll) && <ClearCacheCard purge={access.purge} clearAll={access.clearAll} onQueued={watch} />}
      {access.hooks && <HooksCard onQueued={watch} />}
      {access.clearAll && <CDNCard />}
    </Page>
  );
}


// A browser that skipped the second step at sign-in proves it before the
// download: a refused link would save the error as the ZIP.
function SiteZipDownloadLink() {
  const check = useMutation({
    mutationFn: checkSecondStep,
    onSuccess: () => window.location.assign(siteZipDownloadURL),
    meta: { errorMessage: 'Could not start the download. Try again.' },
  });
  return (
    <a
      className="ui-btn ui-btn-primary"
      href={siteZipDownloadURL}
      download
      onClick={(event) => {
        event.preventDefault();
        if (!check.isPending) check.mutate();
      }}
    >
      Download
    </a>
  );
}

function SiteZipCard() {
  const queryClient = useQueryClient();
  const query = useQuery({
    ...siteZipQuery,
    refetchInterval: (q) => (q.state.data?.status === 'running' ? POLL_MS : false),
  });
  const create = useMutation({
    mutationFn: () => createSiteZip(),
    meta: { errorMessage: (err) => publishingErrorMessage(err, 'Create files') },
    onSuccess: async (state) => {
      // A status asked for before this answer would overwrite it and end the polling.
      await queryClient.cancelQueries({ queryKey: siteZipKeys.status() });
      showToast('File creation queued.');
      queryClient.setQueryData(siteZipKeys.status(), state);
    },
    onError: (err) => {
      if (err instanceof ApiError && err.status === 409) void queryClient.invalidateQueries({ queryKey: siteZipKeys.status() });
    },
  });

  if (query.isError) {
    return (
      <Card title="Host it yourself" description="Get the finished site as plain files and upload them to any web server or web space.">
        <LoadError what="the self-hosted files" onRetry={() => void query.refetch()} />
      </Card>
    );
  }
  if (!query.data) {
    return (
      <Card title="Host it yourself" description="Get the finished site as plain files and upload them to any web server or web space.">
        <span className="pg-skel" aria-hidden />
        <span className="pg-skel" aria-hidden />
      </Card>
    );
  }

  const state = query.data;
  const hasFile = state.created_at !== undefined && state.created_at !== '';
  const unavailable = state.status === 'unavailable';
  const building = state.status === 'running';
  const label = state.status === 'none' && !hasFile ? 'Create files' : 'Create again';
  return (
    <Card title="Host it yourself" description="Get the finished site as plain files and upload them to any web server or web space.">
      <div className="pb-zip">
        {state.site_url && (
          <dl className="pg-dl">
            <div className="pg-dl-row">
              <dt>Made for</dt>
              <dd>
                <bdi>{siteZipAddress(state.site_url)}</bdi>. Links and the site map use this address, so change it first if the site will live
                elsewhere.
              </dd>
            </div>
          </dl>
        )}
        {unavailable && (
          <p className="pg-alert" role="status">
            {siteZipMissingText(state.missing)}
          </p>
        )}
        {state.status === 'failed' && (
          <p className="pg-alert" role="status">
            {state.failure_reason || 'The file creation failed.'}
            {state.failed_page ? ` The build stopped at ${state.failed_page}.` : ''}
          </p>
        )}
        {building && (
          <div className="pb-zip-building" role="status">
            <div className="pb-zip-build-head">
              <span>Building the pages</span>
              <span className="ui-num">
                {state.pages_total ? `${state.pages_done ?? 0} of ${state.pages_total}` : `${state.pages_done ?? 0} pages`}
              </span>
            </div>
            {state.pages_total ? (
              <progress value={state.pages_done ?? 0} max={state.pages_total} aria-label="Build progress" />
            ) : (
              <progress aria-label="Build progress" />
            )}
          </div>
        )}
        {hasFile ? (
          <>
            <div className="pb-zip-file">
              <div className="pb-zip-file-text">
                <span className="pb-zip-name">site.zip</span>
                <span className="pb-zip-meta">
                  {siteZipFileCount(state.files)}, made{' '}
                  <time dateTime={state.created_at}>{siteZipMadeAt(state.created_at ?? '', new Date())}</time>
                </span>
              </div>
              <div className="pb-zip-actions">
                <SiteZipDownloadLink />
                {!unavailable && !building && (
                  <Button onClick={() => create.mutate()} busy={create.isPending}>
                    {create.isPending ? 'Queuing…' : label}
                  </Button>
                )}
              </div>
            </div>
            <ol className="pb-zip-steps">
              <li>Unpack the ZIP file.</li>
              <li>Upload everything in it to the folder your web server shows to visitors.</li>
              <li>Open your site and check a few pages.</li>
            </ol>
            <p className="pg-note">The files don’t change after an edit in Sill. Create and upload them again when you want visitors to see it.</p>
          </>
        ) : !unavailable && !building ? (
          <div>
            <Button onClick={() => create.mutate()} busy={create.isPending}>
              {create.isPending ? 'Queuing…' : label}
            </Button>
          </div>
        ) : null}
      </div>
    </Card>
  );
}

function LiveStatusCard({ hostCardFailure }: { hostCardFailure: string | null }) {
  const query = useQuery(liveDeployQuery);
  if (query.isError) {
    return (
      <Card title="Live site">
        <LoadError what="the live site status" onRetry={() => void query.refetch()} />
      </Card>
    );
  }
  if (!query.data) {
    return (
      <Card title="Live site">
        <span className="pg-skel" aria-hidden />
        <span className="pg-skel" aria-hidden />
      </Card>
    );
  }
  const { live, latest_failed: failed, cloudflare_pages: pages } = query.data;
  const failureReason = failed?.failure_reason || 'reason not recorded';
  const failureSentence = failureReason.endsWith('.') ? failureReason : `${failureReason}.`;
  const hostExplainsFailure = Boolean(failed && failed.failure_reason === hostCardFailure);
  return (
    <Card
      title="Live site"
      actions={live || failed ? failed ? <Badge tone="err">Last publish failed</Badge> : <Badge tone="ok">Live</Badge> : undefined}
    >
      {failed && !hostExplainsFailure && (
        <p className="pg-alert" role="status">
          The publish at <time dateTime={failed.finished_at ?? failed.started_at}>{formatDateTime(failed.finished_at ?? failed.started_at)}</time>{' '}
          failed{failed.failed_page ? ` at ${failed.failed_page}` : ''}: {failureSentence}
        </p>
      )}
      {live ? (
        <dl className="pg-dl">
          <div className="pg-dl-row">
            <dt>{failed ? 'Visitors still see' : 'Last publish'}</dt>
            <dd>
              <time dateTime={live.finished_at ?? live.started_at}>{formatDateTime(live.finished_at ?? live.started_at)}</time>
            </dd>
          </div>
          <div className="pg-dl-row">
            <dt>Started by</dt>
            <dd>{runActorLabel(live)}</dd>
          </div>
          <div className="pg-dl-row">
            <dt>Duration</dt>
            <dd className="ui-num">{durationText(live.duration_ms)}</dd>
          </div>
          <div className="pg-dl-row">
            <dt>Pages</dt>
            <dd className="ui-num">{pageCount(live.pages_done, live.pages_total) ?? 'Not recorded'}</dd>
          </div>
          {pages && <CloudflarePagesRows pages={pages} />}
        </dl>
      ) : (
        <>
          <p className="pg-note">{failed ? 'No successful publish yet.' : 'No publish has run yet.'}</p>
          {pages && (
            <dl className="pg-dl">
              <CloudflarePagesRows pages={pages} />
            </dl>
          )}
        </>
      )}
    </Card>
  );
}

function CloudflarePagesRows({ pages }: { pages: NonNullable<DeployLiveState['cloudflare_pages']> }) {
  let https = false;
  try {
    https = new URL(pages.url).protocol === 'https:';
  } catch {
    https = false;
  }
  return (
    <>
      <div className="pg-dl-row">
        <dt>Cloudflare Pages</dt>
        <dd>
          {pages.url ? (
            https ? (
              <a href={pages.url} target="_blank" rel="noreferrer">
                {pages.url}
              </a>
            ) : (
              pages.url
            )
          ) : (
            'Not uploaded yet'
          )}
        </dd>
      </div>
      <div className="pg-dl-row">
        <dt>Last upload</dt>
        <dd>
          {pages.uploaded_at ? <time dateTime={pages.uploaded_at}>{formatDateTime(pages.uploaded_at)}</time> : 'Never'}
        </dd>
      </div>
      {pages.failure && (
        <div className="pg-dl-row">
          <dt>Last failure</dt>
          <dd>{pages.failure}</dd>
        </div>
      )}
    </>
  );
}

function HistoryCard({ hostCardFailure, who, watchUntil, onQueued }: { hostCardFailure: string | null; who: HasCapabilities; watchUntil: number; onQueued: () => void }) {
  const { page } = Route.useSearch();
  const navigate = Route.useNavigate();
  const queryClient = useQueryClient();
  const eventsLive = useAdminEventsLive();
  const query = useQuery({
    ...deployHistoryQuery(page),
    placeholderData: keepPreviousData,
    refetchInterval: (q) =>
      !eventsLive && (hasRunningRun(q.state.data?.runs ?? []) || Date.now() < watchUntil) ? POLL_MS : false,
  });

  const retry = useMutation({
    mutationFn: (id: number) => retryDeploy(id),
    meta: { errorMessage: (err) => publishingErrorMessage(err, 'Run again') },
    onSuccess: () => {
      showToast('Run queued.');
      // The queued run is the newest row, so it shows on the first page only.
      if (page > 1) void navigate({ search: { page: 1 } });
      onQueued();
      void queryClient.invalidateQueries({ queryKey: deployKeys.all });
      void queryClient.invalidateQueries({ queryKey: homeKeys.live() });
      invalidatePublishState(queryClient);
    },
    onError: (err) => {
      if (err instanceof ApiError && err.status === 409) void queryClient.invalidateQueries({ queryKey: deployKeys.all });
    },
  });

  const runs = query.data?.runs;
  // Without the event stream nothing else says a run finished. A run that
  // starts and ends between polls never appears as running, so the live card
  // and each hook's last run refresh when the newest finished run changes.
  const newestFinished = runs?.find((run) => run.status !== 'running')?.id;
  const seenHistory = useRef(false);
  const lastFinished = useRef<number | undefined>(undefined);
  useEffect(() => {
    if (!runs) return;
    if (!seenHistory.current) {
      seenHistory.current = true;
    } else if (newestFinished !== lastFinished.current && !eventsLive) {
      void queryClient.invalidateQueries({ queryKey: homeKeys.live() });
      void queryClient.invalidateQueries({ queryKey: deployKeys.hooks() });
      void queryClient.invalidateQueries({ queryKey: publishingHostKeys.status() });
    }
    lastFinished.current = newestFinished;
  }, [runs, newestFinished, eventsLive, queryClient]);
  const explainedRun = page === 1 ? runs?.find((run) => run.status === 'failed' && run.failure_reason === hostCardFailure)?.id : undefined;
  return (
    <Card title="History" description="Every publish, republish, cleared address, cache clear and hook run, newest first.">
      {query.isError && !runs ? (
        <LoadError what="the publishing history" onRetry={() => void query.refetch()} />
      ) : runs && runs.length === 0 && page === 1 ? (
        <EmptyState title="Nothing has been published yet." />
      ) : (
        <div className="pb-tbl-wrap">
          <table className="ui-tbl pb-tbl" aria-label="Publishing history">
            <thead>
              <tr>
                <th>Result</th>
                <th>What</th>
                <th>Who</th>
                <th>When</th>
                <th className="ui-num">Duration</th>
                <th>Details</th>
                <th>
                  <span className="ui-sr">Actions</span>
                </th>
              </tr>
            </thead>
            <tbody>
              {!runs ? (
                <SkeletonRows cols={7} />
              ) : (
                runs.map((run) => (
                  <HistoryRow
                    key={run.id}
                    run={run}
                    reasonOnHostCard={run.id === explainedRun}
                    canRetry={canRunAgain(run, who)}
                    retrying={retry.isPending && retry.variables === run.id}
                    onRetry={() => retry.mutate(run.id)}
                  />
                ))
              )}
            </tbody>
          </table>
        </div>
      )}
      {(page > 1 || query.data?.hasNext) && (
        <PrevNext
          label={`Page ${page}`}
          busy={query.isPlaceholderData}
          prevDisabled={page <= 1}
          nextDisabled={!query.data?.hasNext}
          onPrev={() => void navigate({ search: { page: page - 1 } })}
          onNext={() => void navigate({ search: { page: page + 1 } })}
        />
      )}
      {runs && hasRunningRun(runs) && <p className="ui-sr" role="status">A run is in progress.</p>}
      <p className="pg-note">Shows {HISTORY_PAGE_SIZE} runs a page.</p>
    </Card>
  );
}

function HistoryRow({
  reasonOnHostCard,
  run,
  canRetry,
  retrying,
  onRetry,
}: {
  reasonOnHostCard: boolean;
  run: DeployRun;
  canRetry: boolean;
  retrying: boolean;
  onRetry: () => void;
}) {
  const status = runStatus(run);
  const details = runDetails(run).filter((detail) => !reasonOnHostCard || detail !== run.failure_reason);
  return (
    <tr data-status={run.status}>
      <td data-label="Result">
        <Badge tone={status.tone}>{status.label}</Badge>
      </td>
      <td data-label="What" className="pb-what">
        <span>
          <span className="pb-what-t">{runWhat(run)}</span>
          <span className="pb-kind">{runKindLabel(run)}</span>
        </span>
      </td>
      <td data-label="Who">{runActorLabel(run)}</td>
      <td data-label="When">
        <time dateTime={run.started_at}>{formatDateTime(run.started_at)}</time>
      </td>
      <td data-label="Duration" className="ui-num">
        {run.status === 'running' ? '…' : durationText(run.duration_ms)}
      </td>
      <td data-label="Details" className="pb-details">
        {details.length > 0 ? details.join(' · ') : '—'}
      </td>
      <td className="pb-act">
        {canRetry && (
          <Button size="sm" onClick={onRetry} busy={retrying}>
            {retrying ? 'Queuing…' : 'Run again'}
          </Button>
        )}
      </td>
    </tr>
  );
}

const AddressFormSchema = z.object({
  addresses: z.string().superRefine((text, ctx) => {
    const { paths, invalid } = parseAddresses(text);
    if (invalid.length > 0) {
      ctx.addIssue({ code: 'custom', message: `Each address starts with a single /. Check: ${invalid.slice(0, 3).join(', ')}` });
    } else if (paths.length === 0) {
      ctx.addIssue({ code: 'custom', message: 'Enter at least one address, such as /about.' });
    } else if (paths.length > MAX_PURGE_PATHS) {
      ctx.addIssue({ code: 'custom', message: `Clear at most ${MAX_PURGE_PATHS} addresses at a time.` });
    }
  }),
});
type AddressFormValues = z.infer<typeof AddressFormSchema>;

function ClearCacheCard({
  purge: mayPurge,
  clearAll,
  onQueued,
}: {
  purge: boolean;
  clearAll: boolean;
  onQueued: () => void;
}) {
  const queryClient = useQueryClient();
  const [confirming, setConfirming] = useState(false);
  const {
    register,
    handleSubmit,
    reset,
    formState: { errors },
  } = useForm<AddressFormValues>({ resolver: zodResolver(AddressFormSchema), defaultValues: { addresses: '' } });

  const purge = useMutation({
    mutationFn: (paths: string[]) => purgeAddresses(paths),
    meta: { errorMessage: (err) => publishingErrorMessage(err, 'Clear addresses') },
    onSuccess: (_, paths) => {
      showToast(paths.length === 1 ? `Clearing ${paths[0]}.` : `Clearing ${paths.length} addresses.`);
      reset();
      onQueued();
      void queryClient.invalidateQueries({ queryKey: deployKeys.all });
    },
  });

  const clear = useMutation({
    mutationFn: () => clearSiteCache(),
    meta: { errorMessage: clearCacheErrorMessage },
    onSuccess: (status) => {
      queryClient.setQueryData(cacheKeys.status(), status);
      setConfirming(false);
      showToast('Cache clear queued.');
      onQueued();
      void queryClient.invalidateQueries({ queryKey: deployKeys.all });
    },
    onError: () => setConfirming(false),
  });

  return (
    <Card
      title="Clear cached pages"
      description="Pages update on their own when content is published. Clear an address when a change is not showing on the public site."
    >
      <form
        className="pb-purge"
        noValidate
        onSubmit={handleSubmit((values) => purge.mutate(parseAddresses(values.addresses).paths))}
      >
        {mayPurge && (
          <Field
            label="Addresses"
            description="One per line, such as /about or /blog/hello. Up to 50."
            error={errors.addresses?.message}
          >
            <Textarea rows={3} spellCheck={false} placeholder="/about" {...register('addresses')} />
          </Field>
        )}
        <div className="pb-purge-actions">
          {mayPurge && (
            <Button type="submit" variant="primary" busy={purge.isPending}>
              {purge.isPending ? 'Clearing…' : 'Clear addresses'}
            </Button>
          )}
          {clearAll && (
            <Button variant="danger" onClick={() => setConfirming(true)} busy={clear.isPending}>
              Clear everything
            </Button>
          )}
        </div>
      </form>
      {clearAll && (
        <Dialog
          open={confirming}
          onOpenChange={setConfirming}
          size="sm"
          role="alertdialog"
          title="Clear every cached page?"
          description="Visitors get fresh pages, and the site is slower for a moment while the cache fills again."
          footer={
            <>
              <Button onClick={() => setConfirming(false)}>Cancel</Button>
              <Button variant="danger" onClick={() => clear.mutate()} busy={clear.isPending}>
                {clear.isPending ? 'Clearing…' : 'Clear everything'}
              </Button>
            </>
          }
        />
      )}
    </Card>
  );
}

const RUNS_OPTIONS = [
  { value: 'publish', label: 'On every publish' },
  { value: 'manual', label: 'Manual only' },
];

function HooksCard({ onQueued }: { onQueued: () => void }) {
  const query = useQuery(deployHooksQuery);
  if (!query.isError && query.data?.length === 0) {
    return <p className="pg-note"><a href="https://github.com/sillcms/sill/blob/main/docs/guides/caching-and-publishing.md#deploy-hooks" target="_blank" rel="noreferrer">Rebuild on another service</a>: call a service that builds the site itself after each publish.</p>;
  }
  const note = (
    <p className="pg-note">
      To add a hook, set <code>DEPLOY_HOOKS</code> in the server configuration and restart the server.
    </p>
  );
  return (
    <Card title="Rebuild on another service" description="Sill calls these addresses after a publish, so that a service that builds the site itself starts a new build. To upload the finished site to a host, connect it above.">
      {query.isError ? (
        <LoadError what="the deploy hooks" onRetry={() => void query.refetch()} />
      ) : !query.data ? (
        <span className="pg-skel" aria-hidden />
      ) : (
        <ul className="pb-hooks">
          {query.data.map((hook) => (
            <HookRow key={hook.name} hook={hook} onQueued={onQueued} />
          ))}
        </ul>
      )}
      {note}
    </Card>
  );
}

function HookRow({ hook, onQueued }: { hook: DeployHook; onQueued: () => void }) {
  const queryClient = useQueryClient();
  const update = useMutation({
    mutationFn: (input: { enabled?: boolean; runs?: DeployHook['runs'] }) => updateDeployHook(hook.name, input),
    meta: { errorMessage: (err) => publishingErrorMessage(err, `Update ${hook.name}`) },
    onSuccess: (saved) => {
      queryClient.setQueryData(deployKeys.hooks(), (old: DeployHook[] | undefined) =>
        old?.map((h) => (h.name === saved.name ? saved : h)),
      );
    },
  });
  const run = useMutation({
    mutationFn: () => runDeployHook(hook.name),
    meta: { errorMessage: (err) => publishingErrorMessage(err, `Run ${hook.name}`) },
    onSuccess: () => {
      showToast(`${hook.name} queued.`);
      onQueued();
      void queryClient.invalidateQueries({ queryKey: deployKeys.all });
    },
    onError: (err) => {
      if (err instanceof ApiError && err.status === 409) void queryClient.invalidateQueries({ queryKey: deployKeys.hooks() });
    },
  });
  const last = hook.last_run;
  const lastStatus = last && runStatus(last);
  return (
    <li className="pb-hook">
      <div className="pb-hook-h">
        <span className="pb-hook-name">{hook.name}</span>
        <code className="pb-hook-url">{hook.url}</code>
      </div>
      <div className="pb-hook-last">
        {last && lastStatus ? (
          <>
            Last run <Badge tone={lastStatus.tone}>{lastStatus.label}</Badge>{' '}
            <time dateTime={last.started_at}>{formatDateTime(last.started_at)}</time>
            {last.http_status !== null && <span className="ui-num"> · HTTP {last.http_status}</span>}
          </>
        ) : (
          'Not run yet'
        )}
      </div>
      <div className="pb-hook-ctl">
        <Switch checked={hook.enabled} onCheckedChange={(enabled) => update.mutate({ enabled })} disabled={update.isPending}>
          <span className="ui-sr">{hook.name} </span>
          {hook.enabled ? 'On' : 'Off'}
        </Switch>
        <Select
          label={`When ${hook.name} runs`}
          hideLabel
          className="pb-hook-runs"
          options={RUNS_OPTIONS}
          value={hook.runs}
          disabled={update.isPending}
          onValueChange={(v) => {
            if (v === 'publish' || v === 'manual') update.mutate({ runs: v });
          }}
        />
        <Button size="sm" onClick={() => run.mutate()} busy={run.isPending} disabled={!hook.enabled}>
          {run.isPending ? 'Queuing…' : 'Run'}
        </Button>
      </div>
    </li>
  );
}

function CDNCard() {
  const queryClient = useQueryClient();
  const { data, isError, refetch } = useQuery(cacheStatusQuery);

  const toggle = useMutation({
    mutationFn: (enabled: boolean) => setCDNPurge(enabled),
    onSuccess: (status) => {
      queryClient.setQueryData(cacheKeys.status(), status);
      showToast(status.cdn.enabled ? 'CDN purging turned on.' : 'CDN purging turned off.');
    },
  });

  const test = useMutation({
    mutationFn: () => testCDNConnection(),
    meta: { errorToast: false },
  });

  if (isError && !data) {
    return (
      <Card title="CDN purging">
        <LoadError what="the CDN status" onRetry={() => void refetch()} />
      </Card>
    );
  }
  if (!data) return null;
  return (
    <Card
      title="CDN purging"
      description="When content is published, the CDN in front of the site is asked to drop the changed pages. The CDN address and credentials are set on the server."
      footer={
        data.cdn.configured && (
          <Button variant="secondary" onClick={() => test.mutate()} busy={test.isPending}>
            {test.isPending ? 'Testing…' : 'Test connection'}
          </Button>
        )
      }
    >
      <dl className="pg-dl">
        <div className="pg-dl-row">
          <dt>Status</dt>
          <dd>
            {!data.cdn.configured ? (
              <Badge>Not configured</Badge>
            ) : data.cdn.enabled ? (
              <Badge tone="ok">On</Badge>
            ) : (
              <Badge tone="warn">Off</Badge>
            )}
          </dd>
        </div>
        {data.cdn.configured && (
          <div className="pg-dl-row">
            <dt>Last publish</dt>
            <dd>
              {purgeStatusLabel(data.cdn.last_purge)}
              {data.cdn.last_purge && (
                <>
                  {' · '}
                  <time dateTime={data.cdn.last_purge.finished_at ?? data.cdn.last_purge.started_at}>
                    {formatDateTime(data.cdn.last_purge.finished_at ?? data.cdn.last_purge.started_at)}
                  </time>
                </>
              )}
            </dd>
          </div>
        )}
      </dl>
      {data.cdn.configured ? (
        <>
          <Switch checked={data.cdn.enabled} onCheckedChange={(next) => toggle.mutate(next)} disabled={toggle.isPending}>
            Purge the CDN when content is published
          </Switch>
          {!data.cdn.enabled && (
            <p className="pg-note">
              While purging is off, the CDN is told to keep a page for 1 minute only, or for PAGE_CACHE_TTL when that is
              longer. A copy it already had stays until it expires. Clear the cache after turning purging
              back on. Deleted or replaced images are still purged.
            </p>
          )}
        </>
      ) : (
        <p className="pg-note">Set CDN_PURGE_URL and add cdn to PUBLISHERS on the server to purge a CDN.</p>
      )}
      {test.isSuccess && (
        <p role={test.data.ok ? 'status' : 'alert'} className={test.data.ok ? 'pg-note' : 'pg-alert'}>
          {cdnTestResultMessage(test.data)}
        </p>
      )}
      {test.isError && (
        <p role="alert" className="pg-alert">
          {cdnTestErrorMessage(test.error)}
        </p>
      )}
    </Card>
  );
}

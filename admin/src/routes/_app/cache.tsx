import { noop, useMutation, useQuery, useQueryClient, useSuspenseQuery } from '@tanstack/react-query';
import { createFileRoute } from '@tanstack/react-router';
import { ApiError, sessionQuery } from '../../api';
import {
  cacheActorLabel,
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
import { can } from '../../capabilities';
import { formatDateTime } from '../../format';
import { showToast } from '../../toast';
import { Badge } from '../../ui/Badge';
import { Button } from '../../ui/Button';
import { Switch } from '../../ui/Choice';
import { Card, LoadError, Page, PageHeader } from '../../ui/Page';

export const Route = createFileRoute('/_app/cache')({
  loader: ({ context }) => {
    const me = context.queryClient.getQueryData(sessionQuery.queryKey);
    if (me && can(me.role, 'settings:manage')) void context.queryClient.query(cacheStatusQuery).catch(noop);
  },
  component: CachePage,
});

function CachePage() {
  const { data: me } = useSuspenseQuery(sessionQuery);
  const queryClient = useQueryClient();
  const allowed = can(me.role, 'settings:manage');
  const { data, isPending, isError, refetch } = useQuery({ ...cacheStatusQuery, enabled: allowed });

  const clear = useMutation({
    mutationFn: () => clearSiteCache(),
    meta: { errorToast: false },
    onSuccess: (status) => {
      queryClient.setQueryData(cacheKeys.status(), status);
      showToast('Cache clear queued.');
    },
    onError: (err) => {
      if (err instanceof ApiError && err.status === 429) {
        void queryClient.invalidateQueries({ queryKey: cacheKeys.status() });
      }
    },
  });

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

  if (!allowed) {
    return (
      <Page>
        <PageHeader title="Cache" />
        <p className="pg-alert" role="alert">
          Only administrators can manage cache settings.
        </p>
      </Page>
    );
  }

  return (
    <Page>
      <PageHeader title="Cache" sub="Manage cached pages on the public site." />
      {isError && !data ? (
        <LoadError what="the cache status" onRetry={() => void refetch()} />
      ) : isPending ? (
        <Card title="Page cache">
          <span className="pg-skel" aria-hidden />
          <span className="pg-skel" aria-hidden />
        </Card>
      ) : (
        <Card
          title="Page cache"
          description="Cached pages update automatically when content is published. Clear the cache when a change is not showing on the public site."
          footer={
            <Button variant="primary" onClick={() => clear.mutate()} disabled={clear.isPending}>
              {clear.isPending ? 'Clearing…' : 'Clear cache'}
            </Button>
          }
        >
          <dl className="pg-dl">
            <div className="pg-dl-row">
              <dt>Last cleared</dt>
              <dd>
                {data.last_cleared_at ? (
                  <time dateTime={data.last_cleared_at}>{formatDateTime(data.last_cleared_at)}</time>
                ) : (
                  'Never'
                )}
              </dd>
            </div>
            {data.last_cleared_at && (
              <div className="pg-dl-row">
                <dt>Cleared by</dt>
                <dd>{cacheActorLabel(data.last_cleared_by)}</dd>
              </div>
            )}
          </dl>
          {clear.isError && (
            <p role="alert" className="pg-alert">
              {clearCacheErrorMessage(clear.error)}
            </p>
          )}
        </Card>
      )}
      {data && (
        <Card
          title="CDN purging"
          description="When content is published, the CDN in front of the site is asked to drop the changed pages. The CDN address and credentials are set on the server."
          footer={
            data.cdn.configured && (
              <Button variant="secondary" onClick={() => test.mutate()} disabled={test.isPending}>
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
                        {new Date(data.cdn.last_purge.finished_at ?? data.cdn.last_purge.started_at).toLocaleString()}
                      </time>
                    </>
                  )}
                </dd>
              </div>
            )}
          </dl>
          {data.cdn.configured ? (
            <>
              <Switch
                checked={data.cdn.enabled}
                onCheckedChange={(next) => toggle.mutate(next)}
                disabled={toggle.isPending}
              >
                Purge the CDN when content is published
              </Switch>
              {!data.cdn.enabled && (
                <p className="pg-note">
                  Pages that change while purging is off stay cached at the CDN until they expire. Clear the cache
                  after turning it back on. Deleted or replaced images are still purged.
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
      )}
    </Page>
  );
}

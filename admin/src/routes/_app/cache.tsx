import { noop, useMutation, useQuery, useQueryClient, useSuspenseQuery } from '@tanstack/react-query';
import { createFileRoute } from '@tanstack/react-router';
import { ApiError, sessionQuery } from '../../api';
import { cacheActorLabel, cacheKeys, cacheStatusQuery, clearCacheErrorMessage, clearSiteCache } from '../../cache';
import { can } from '../../capabilities';
import { formatDateTime } from '../../format';
import { showToast } from '../../toast';
import { Button } from '../../ui/Button';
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
    </Page>
  );
}

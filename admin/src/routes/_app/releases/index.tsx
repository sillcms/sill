import { keepPreviousData, noop, useQuery, useQueryClient, useSuspenseQuery } from '@tanstack/react-query';
import { createFileRoute, Link, useNavigate } from '@tanstack/react-router';
import { useState } from 'react';
import { z } from 'zod';
import { sessionQuery } from '../../../api';
import { can } from '../../../capabilities';
import { ReleaseNameDialog, StatusBadge, useReleaseTime, useReleaseZone } from '../../../release-ui';
import { createRelease, inTab, readiness, RELEASE_TABS, releaseKeys, releaseListQuery, type ReleaseTab, tabCount } from '../../../releases';
import { Avatar } from '../../../ui/Avatar';
import { Button } from '../../../ui/Button';
import { EmptyState, LoadError, NewAction, Page, PageHeader, SkeletonRows } from '../../../ui/Page';
import { Table } from '../../../ui/Table';
import { Tabs } from '../../../ui/Tabs';

export const Route = createFileRoute('/_app/releases/')({
  validateSearch: z.object({ status: z.enum(RELEASE_TABS).default('open').catch('open') }),
  loaderDeps: ({ search }) => ({ status: search.status }),
  loader: ({ context, deps }) => {
    void context.queryClient.query(releaseListQuery(deps.status)).catch(noop);
  },
  component: ReleasesPage,
});

const TAB_WORDS: Record<ReleaseTab, string> = {
  open: 'Open',
  scheduled: 'Scheduled',
  failed: 'Failed',
  published: 'Published',
  all: 'All',
};

function ReleasesPage() {
  const { status } = Route.useSearch();
  const navigate = Route.useNavigate();
  const { data: me } = useSuspenseQuery(sessionQuery);
  const list = useQuery({ ...releaseListQuery(status), placeholderData: keepPreviousData });
  const time = useReleaseTime();
  const { zone } = useReleaseZone();
  const [creating, setCreating] = useState(false);
  const mayCreate = can(me, 'entries:edit_own');
  // The previous tab's rows stay up while this tab loads, so filter them out.
  const rows = (list.data?.data ?? []).filter((r) => inTab(r, status));
  const none = tabCount(list.data?.counts, 'all') === 0;

  return (
    <Page label="Releases" className="pg-stack">
      {mayCreate && <NewAction label="New release" onClick={() => setCreating(true)} />}
      <PageHeader title="Releases" sub="Group entries that should go live together, at one time." />
      {none ? (
        <EmptyState title="No releases yet">
          <p>Put a page, its post and the translations in one release, and they go live together.</p>
          {mayCreate && (
            <Button variant="primary" onClick={() => setCreating(true)}>
              New release
            </Button>
          )}
        </EmptyState>
      ) : (
        <>
          <div className="rl-tabs">
            <Tabs
              label="Release status"
              value={status}
              onValueChange={(next) => {
                const tab = RELEASE_TABS.find((t) => t === next);
                if (tab) void navigate({ search: { status: tab } });
              }}
              tabs={RELEASE_TABS.map((tab) => {
                const count = tabCount(list.data?.counts, tab);
                return { value: tab, label: TAB_WORDS[tab], ...(count !== undefined && { count }) };
              })}
            />
          </div>
          {list.isError && !list.data ? (
            <div className="ui-tbl-wrap">
              <LoadError what="releases" onRetry={() => void list.refetch()} />
            </div>
          ) : (
            <div className="pg-tbl pg-wide">
              <Table label={`${TAB_WORDS[status]} releases`}>
                <thead>
                  <tr>
                    <th scope="col">Release</th>
                    <th scope="col" className="ui-num">Entries</th>
                    <th scope="col">Status</th>
                    <th scope="col">Publishes</th>
                    <th scope="col">Owner</th>
                  </tr>
                </thead>
                <tbody>
                  {(list.isPending || (list.isPlaceholderData && rows.length === 0)) && <SkeletonRows cols={5} />}
                  {rows.map((release) => (
                    <tr key={release.id}>
                      <td>
                        <Link to="/releases/$id" params={{ id: release.id }} className="rl-name">
                          {release.name}
                        </Link>
                        <span className="pg-sub">{readiness(release)}</span>
                      </td>
                      <td className="ui-num" data-label="Entries">
                        {release.entry_count}
                      </td>
                      <td>
                        <StatusBadge status={release.status} />
                      </td>
                      <td className="pg-mut" data-label="Publishes">
                        {release.publish_at ? <time dateTime={release.publish_at}>{time(release.publish_at)}</time> : 'Not scheduled'}
                      </td>
                      <td>
                        {release.owner ? (
                          <span className="rl-owner">
                            <Avatar name={release.owner.name} {...(release.owner.avatar_url && { src: release.owner.avatar_url })} />
                            {release.owner.name}
                          </span>
                        ) : (
                          <span className="pg-mut">Deleted user</span>
                        )}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </Table>
              {list.data && !list.isPlaceholderData && rows.length === 0 && <EmptyState title={`No ${TAB_WORDS[status].toLowerCase()} releases.`} />}
            </div>
          )}
          <p className="pg-mut rl-foot">Times are {zone}. A release publishes all its entries at once, or none of them.</p>
        </>
      )}
      {creating && <CreateReleaseDialog onClose={() => setCreating(false)} />}
    </Page>
  );
}

function CreateReleaseDialog({ onClose }: { onClose: () => void }) {
  const queryClient = useQueryClient();
  const navigate = useNavigate();
  return (
    <ReleaseNameDialog
      title="New release"
      description="Add entries here or from an entry's Add to release, then schedule the release or publish it by hand."
      submitLabel="Create release"
      onClose={onClose}
      onSave={async (name) => {
        const release = await createRelease(name);
        queryClient.setQueryData(releaseKeys.detail(release.id), release);
        void queryClient.invalidateQueries({ queryKey: releaseKeys.lists() });
        onClose();
        void navigate({ to: '/releases/$id', params: { id: release.id } });
      }}
    />
  );
}

import { useMutation, useQuery, useQueryClient, useSuspenseQuery } from '@tanstack/react-query';
import { createFileRoute, Link, useRouter } from '@tanstack/react-router';
import { Check, Circle } from 'lucide-react';
import { sessionQuery } from '../../api';
import { can } from '../../capabilities';
import { publishingAccess } from '../../deploys';
import { formatDateTime } from '../../format';
import {
  cacheStatsQuery,
  cappedCount,
  dismissSetupChecklist,
  durationText,
  healthReportQuery,
  homeKeys,
  isForbidden,
  liveDeployQuery,
  myAssignmentsQuery,
  pipelineCountsQuery,
  publishWindowQuery,
  publishingSummaryQuery,
  scheduledTime,
  setupChecklistQuery,
  type CacheStats,
  type DeployLiveState,
  type DeployRun,
  type MyAssignments,
  type SetupChecklist,
} from '../../home';
import { useContentLanguage } from '../../shell/Shell';
import { Badge } from '../../ui/Badge';
import { Button } from '../../ui/Button';
import { Card, LoadError, Page } from '../../ui/Page';
import '../../home.css';

export const Route = createFileRoute('/_app/')({
  component: Home,
});

function Home() {
  const { data: user } = useSuspenseQuery(sessionQuery);
  const lang = useContentLanguage();
  return (
    <Page className="hm" label="Home">
      <header className="hm-hero">
        <h1>Welcome, {user.name}</h1>
        <p>Here is what needs attention.</p>
      </header>
      <HomepageNotice />
      <div className="hm-grid">
        <SetupCard />
        <LiveSiteCard allowed={publishingAccess(user).history} />
        <NeedsYouCard />
        <PipelineCard lang={lang} />
        <ThisWeekCard lang={lang} />
        <MetricsCard />
        <HealthCard />
      </div>
    </Page>
  );
}

function HomepageNotice() {
  const { data: user } = useSuspenseQuery(sessionQuery);
  const query = useQuery(setupChecklistQuery);
  if (!can(user, 'settings:manage') || query.data?.has_homepage !== false) return null;
  return (
    <Card>
      <p className="hm-empty">
        Your site has no homepage yet. Visitors see your latest posts. <Link to="/settings">Choose a homepage</Link>
      </p>
    </Card>
  );
}

function LoadingCard({ title }: { title: string }) {
  return (
    <Card title={title}>
      <span className="ui-sr">Loading {title}</span>
      <span className="pg-skel" aria-hidden />
      <span className="pg-skel" aria-hidden />
    </Card>
  );
}

function SetupCard() {
  const { data: user } = useSuspenseQuery(sessionQuery);
  const queryClient = useQueryClient();
  const query = useQuery(setupChecklistQuery);
  const dismiss = useMutation({
    mutationFn: dismissSetupChecklist,
    onSuccess: (checklist) => queryClient.setQueryData(homeKeys.setup(), checklist),
  });

  if (query.isError) {
    if (isForbidden(query.error)) return null;
    return (
      <Card title="Setup checklist" className="hm-card-setup">
        <LoadError what="the setup checklist" onRetry={() => void query.refetch()} />
      </Card>
    );
  }
  if (!query.data) return <LoadingCard title="Setup checklist" />;
  if (query.data.complete || query.data.dismissed) return null;

  const mayDismiss = can(user, 'settings:manage');
  return (
    <Card
      title="Finish setting up your site"
      description="A few first-run steps are left."
      className="hm-card-setup"
      actions={
        mayDismiss ? (
          <Button size="sm" variant="ghost" onClick={() => dismiss.mutate()} busy={dismiss.isPending}>
            {dismiss.isPending ? 'Dismissing…' : 'Dismiss'}
          </Button>
        ) : undefined
      }
    >
      {dismiss.isError && (
        <div className="pg-empty" role="alert">
          <p className="pg-empty-t">Could not dismiss the checklist. Try again.</p>
        </div>
      )}
      <ul className="hm-setup">
        {query.data.items.map((item) => (
          <li key={item.key}>
            <span className={item.done ? 'hm-setup-ic hm-done' : 'hm-setup-ic'} aria-hidden>
              {item.done ? <Check size={14} /> : <Circle size={10} />}
            </span>
            <SetupItem item={item} />
            <span className="hm-setup-state">{item.done ? 'Done' : 'To do'}</span>
          </li>
        ))}
      </ul>
    </Card>
  );
}

const setupLabels: Record<SetupChecklist['items'][number]['key'], string> = {
  site_address: 'Set the site address',
  languages: 'Add another language',
  two_step: 'Turn on two-step verification',
  invite: 'Invite a teammate',
  analytics: 'Connect analytics',
  first_post: 'Publish the first post',
};

function SetupItem({ item }: { item: SetupChecklist['items'][number] }) {
  const router = useRouter();
  const link = item.link;
  const label = setupLabels[item.key];
  if (link === null) return <span className="hm-setup-label">{label}</span>;
  return (
    <a
      className="hm-setup-label hm-setup-link"
      href={link}
      onClick={(event) => {
        event.preventDefault();
        router.history.push(link);
      }}
    >
      {label}
    </a>
  );
}

function LiveSiteCard({ allowed }: { allowed: boolean }) {
  const query = useQuery({ ...liveDeployQuery, enabled: allowed });
  if (!allowed) return null;
  if (query.isError) {
    if (isForbidden(query.error)) return null;
    return (
      <Card title="Live site" className="hm-card-wide">
        <LoadError what="the live site state" onRetry={() => void query.refetch()} />
      </Card>
    );
  }
  if (!query.data) return <LoadingCard title="Live site" />;
  return <LiveSiteState state={query.data} />;
}

function LiveSiteState({ state }: { state: DeployLiveState }) {
  const { live, latest_failed: failed } = state;
  if (!live && !failed) {
    return (
      <Card title="Live site" className="hm-card-wide">
        <p className="hm-empty">No publish has run yet.</p>
      </Card>
    );
  }

  return (
    <Card title="Live site" className="hm-card-wide" actions={failed ? <Badge tone="err">Publish failed</Badge> : <Badge tone="ok">Live</Badge>}>
      {failed && <FailedDeploy deploy={failed} />}
      {live ? <LiveDeployDetails deploy={live} failed={failed !== null} /> : <p className="hm-empty">No successful publish yet.</p>}
    </Card>
  );
}

function FailedDeploy({ deploy }: { deploy: DeployRun }) {
  const at = deploy.finished_at ?? deploy.started_at;
  return (
    <section className="hm-failure" aria-label="Failed publish">
      <dl className="pg-dl">
        <div className="pg-dl-row">
          <dt>Failed</dt>
          <dd>
            <time dateTime={at}>{formatDateTime(at)}</time>
          </dd>
        </div>
        <div className="pg-dl-row">
          <dt>Page reached</dt>
          <dd>{deploy.failed_page || 'Not recorded'}</dd>
        </div>
        <div className="pg-dl-row">
          <dt>Reason</dt>
          <dd>{deploy.failure_reason || 'Not recorded'}</dd>
        </div>
      </dl>
    </section>
  );
}

function LiveDeployDetails({ deploy, failed }: { deploy: DeployRun; failed: boolean }) {
  const at = deploy.finished_at ?? deploy.started_at;
  return (
    <dl className="pg-dl">
      <div className="pg-dl-row">
        <dt>{failed ? 'Visitors still see' : 'Last good publish'}</dt>
        <dd>
          <time dateTime={at}>{formatDateTime(at)}</time>
        </dd>
      </div>
      <div className="pg-dl-row">
        <dt>Build time</dt>
        <dd className="ui-num">{durationText(deploy.duration_ms)}</dd>
      </div>
      <div className="pg-dl-row">
        <dt>Pages</dt>
        <dd className="ui-num">{pageCount(deploy.pages_done, deploy.pages_total)}</dd>
      </div>
    </dl>
  );
}

function pageCount(done: number | null, total: number | null): string {
  if (done === null && total === null) return 'Not recorded';
  if (done !== null && total !== null) return `${done} of ${total}`;
  return String(done ?? total);
}

function NeedsYouCard() {
  const query = useQuery(myAssignmentsQuery);
  if (query.isError) {
    if (isForbidden(query.error)) return null;
    return (
      <Card title="Needs you">
        <LoadError what="your assignments" onRetry={() => void query.refetch()} />
      </Card>
    );
  }
  if (!query.data) return <LoadingCard title="Needs you" />;

  const empty =
    query.data.overdue_drafts.length === 0 &&
    query.data.due_this_week.length === 0 &&
    query.data.reviews_waiting.length === 0 &&
    query.data.missing_alt.count === 0;
  return (
    <Card title="Needs you" description="Work assigned to you, oldest first.">
      {empty ? (
        <p className="hm-empty">Nothing is waiting on you.</p>
      ) : (
        <>
          <div className="hm-stats">
            <Stat label="Overdue drafts" value={cappedCount(query.data.overdue_drafts.length)} />
            <Stat label="Due this week" value={cappedCount(query.data.due_this_week.length)} />
            <Stat label="Reviews waiting" value={cappedCount(query.data.reviews_waiting.length)} />
            <Stat label="Missing alt text" value={query.data.missing_alt.count} />
          </div>
          <AssignedList title="Overdue drafts" entries={query.data.overdue_drafts} />
          <AssignedList title="Due this week" entries={query.data.due_this_week} />
          <ReviewList entries={query.data.reviews_waiting} />
          {query.data.missing_alt.items.length > 0 && (
            <section className="hm-section" aria-label="Missing alt text">
              <h3>Missing alt text</h3>
              <ul className="hm-list">
                {query.data.missing_alt.items.map((item) => (
                  <li key={`${item.media_id}:${item.entry_id}`}>
                    <span className="hm-file">{item.filename}</span>
                    <Link className="hm-entry-title" dir="auto" lang={item.entry_lang} to="/entries/$id" params={{ id: item.entry_id }}>
                      {item.entry_title}
                    </Link>
                  </li>
                ))}
              </ul>
            </section>
          )}
        </>
      )}
    </Card>
  );
}

function AssignedList({ title, entries }: { title: string; entries: MyAssignments['overdue_drafts'] }) {
  if (entries.length === 0) return null;
  return (
    <section className="hm-section" aria-label={title}>
      <h3>{title}</h3>
      <ul className="hm-list">
        {entries.map((entry) => (
          <li key={entry.id}>
            <Link className="hm-entry-title" dir="auto" lang={entry.lang} to="/entries/$id" params={{ id: entry.id }}>
              {entry.title}
            </Link>
            <span className="hm-meta">
              {entry.status} · due <time dateTime={entry.due_at}>{formatDateTime(entry.due_at)}</time>
            </span>
          </li>
        ))}
      </ul>
    </section>
  );
}

function ReviewList({ entries }: { entries: MyAssignments['reviews_waiting'] }) {
  if (entries.length === 0) return null;
  return (
    <section className="hm-section" aria-label="Reviews waiting">
      <h3>Reviews waiting</h3>
      <ul className="hm-list">
        {entries.map((entry) => (
          <li key={entry.id}>
            <Link className="hm-entry-title" dir="auto" lang={entry.lang} to="/entries/$id" params={{ id: entry.id }}>
              {entry.title}
            </Link>
            <span className="hm-meta">
              {entry.status} · sent <time dateTime={entry.submitted_at}>{formatDateTime(entry.submitted_at)}</time>
            </span>
          </li>
        ))}
      </ul>
    </section>
  );
}

function PipelineCard({ lang }: { lang: string | undefined }) {
  const query = useQuery({ ...pipelineCountsQuery(lang), enabled: lang !== undefined });
  if (query.isError) {
    if (isForbidden(query.error)) return null;
    return (
      <Card title="Content pipeline">
        <LoadError what="the content pipeline" onRetry={() => void query.refetch()} />
      </Card>
    );
  }
  if (!query.data) return <LoadingCard title="Content pipeline" />;

  const counts = query.data;
  const agents = Object.entries(counts.by_agent);
  const empty =
    counts.drafts + counts.overdue + counts.scheduled + counts.published_this_week + counts.in_review + counts.changes_requested === 0;
  return (
    <Card title="Content pipeline" description={`Language: ${counts.lang}`}>
      <div className="hm-stats">
        <Stat label="Drafts" value={counts.drafts} />
        <Stat label="Overdue" value={counts.overdue} />
        <Stat label="Scheduled" value={counts.scheduled} />
        <Stat label="In review" value={counts.in_review} />
        <Stat label="Changes requested" value={counts.changes_requested} />
        <Stat label="Published this week" value={counts.published_this_week} />
      </div>
      {agents.length > 0 && (
        <section className="hm-section" aria-label="Agent drafts">
          <h3>Agent drafts</h3>
          <dl className="pg-dl">
            {agents.map(([name, count]) => (
              <div className="pg-dl-row" key={name}>
                <dt>{name}</dt>
                <dd className="ui-num">{count}</dd>
              </div>
            ))}
          </dl>
        </section>
      )}
      {empty && <p className="hm-empty">Nothing is in the pipeline yet.</p>}
    </Card>
  );
}

function ThisWeekCard({ lang }: { lang: string | undefined }) {
  const query = useQuery({ ...publishWindowQuery(lang), enabled: lang !== undefined });
  if (query.isError) {
    if (isForbidden(query.error)) return null;
    return (
      <Card title="Next 7 days">
        <LoadError what="the next 7 days' schedule" onRetry={() => void query.refetch()} />
      </Card>
    );
  }
  if (!query.data) return <LoadingCard title="Next 7 days" />;

  return (
    <Card title="Next 7 days" description="Scheduled new posts and changes to live posts.">
      {query.data.data.length === 0 ? (
        <p className="hm-empty">Nothing is scheduled in the next 7 days.</p>
      ) : (
        <>
          <ul className="hm-list">
            {query.data.data.map((entry) => {
              const when = scheduledTime(entry);
              return (
                <li key={entry.id}>
                  <Link className="hm-entry-title" dir="auto" lang={entry.lang} to="/entries/$id" params={{ id: entry.id }}>
                    {entry.title}
                  </Link>
                  <span className="hm-meta">
                    {entry.scheduled_kind === 'change' ? 'Change' : `New ${entry.type}`}
                    {when && (
                      <>
                        {' · '}
                        <time dateTime={when}>{formatDateTime(when)}</time>
                      </>
                    )}
                  </span>
                </li>
              );
            })}
          </ul>
          {query.data.total > query.data.data.length && <p className="hm-empty">And {query.data.total - query.data.data.length} more in the next 7 days.</p>}
        </>
      )}
    </Card>
  );
}

function MetricsCard() {
  const query = useQuery(publishingSummaryQuery);
  if (query.isError) {
    if (isForbidden(query.error)) return null;
    return (
      <Card title="Metrics">
        <LoadError what="metrics" onRetry={() => void query.refetch()} />
      </Card>
    );
  }
  if (!query.data) return <LoadingCard title="Metrics" />;

  const total = query.data.total;
  const empty = total.current === 0 && total.previous === 0;
  return (
    <Card title="Metrics" description="The last 7 days against the 7 before.">
      <section className="hm-section hm-metric" aria-label="Posts published">
        <h3>Posts published</h3>
        {empty ? (
          <p className="hm-empty">No posts were published in the last 7 days.</p>
        ) : (
          <>
            <div className="hm-metric-main">
              <span className="hm-big ui-num">{total.current}</span>
              <span className="hm-meta">{total.previous} in the previous 7 days</span>
            </div>
            {query.data.languages.length > 0 && (
              <dl className="pg-dl">
                {query.data.languages.map((row) => (
                  <div className="pg-dl-row" key={row.lang}>
                    <dt>{row.lang}</dt>
                    <dd className="ui-num">
                      {row.current} now · {row.previous} before
                    </dd>
                  </div>
                ))}
              </dl>
            )}
          </>
        )}
      </section>
      <CacheHitRate />
    </Card>
  );
}

function CacheHitRate() {
  const query = useQuery(cacheStatsQuery);
  if (query.isError) {
    if (isForbidden(query.error)) return null;
    return <LoadError what="the page cache hit rate" onRetry={() => void query.refetch()} />;
  }
  return (
    <section className="hm-section hm-metric" aria-label="Page cache hit rate">
      <h3>Page cache hit rate</h3>
      {query.data ? (
        <CacheHitRateValue stats={query.data} />
      ) : (
        <>
          <span className="ui-sr">Loading the page cache hit rate</span>
          <span className="pg-skel" aria-hidden />
        </>
      )}
    </section>
  );
}

function CacheHitRateValue({ stats }: { stats: CacheStats }) {
  const now = stats.current.hit_rate;
  const before = stats.previous.hit_rate;
  // Without integrations:read the API leaves out the counts and the rate.
  const counted = stats.current.hits !== undefined;
  if (stats.page_cache === 'off') return <p className="hm-empty">The page cache is turned off on the server.</p>;
  if (stats.page_cache === 'static' && now === null) {
    return <p className="hm-empty">Visitors get the pages of the last build, so this site does not use the page cache.</p>;
  }
  if (!counted) return <p className="hm-empty">Available to people who can see integrations.</p>;
  return (
    <>
      {now === null ? (
        <p className="hm-empty">
          No page requests reached Sill in the last 7 days. New ones show up here within a minute or two.
        </p>
      ) : (
        <div className="hm-metric-main">
          <span className="hm-big ui-num">{percent(now)}</span>
          <span className="hm-meta">{before === null ? 'No page requests' : percent(before)} in the previous 7 days</span>
        </div>
      )}
      <p className="hm-meta">With a CDN in front of the site, pages the CDN answers itself never reach Sill and are not counted.</p>
    </>
  );
}

function percent(rate: number): string {
  return `${Math.round(rate * 100)}%`;
}

const healthLabels = {
  database: 'Database',
  cache: 'Cache',
  jobs: 'Background jobs',
  sitemap: 'Sitemap',
} as const;

const healthStatusLabels = {
  ok: 'OK',
  warning: 'Warning',
  problem: 'Problem',
} as const;

function HealthCard() {
  const query = useQuery(healthReportQuery);
  if (query.isError) {
    if (isForbidden(query.error)) return null;
    return (
      <Card title="Site health">
        <LoadError what="site health" onRetry={() => void query.refetch()} />
      </Card>
    );
  }
  if (!query.data) return <LoadingCard title="Site health" />;

  const attention = query.data.checks.filter((check) => check.status !== 'ok').length;
  const hasProblem = query.data.checks.some((check) => check.status === 'problem');
  const attentionText = attention === 1 ? '1 needs attention' : `${attention} need attention`;
  return (
    <Card
      title="Site health"
      actions={
        attention === 0 ? (
          <Badge tone="ok">All checks passing</Badge>
        ) : (
          <Badge tone={hasProblem ? 'err' : 'warn'}>{attentionText}</Badge>
        )
      }
    >
      <ul className="hm-health">
        {query.data.checks.map((check) => (
          <li key={check.key}>
            <span className="hm-health-name">{healthLabels[check.key]}</span>
            <span className="hm-health-msg">{check.message}</span>
            <Badge tone={check.status === 'problem' ? 'err' : check.status === 'warning' ? 'warn' : 'ok'}>{healthStatusLabels[check.status]}</Badge>
          </li>
        ))}
      </ul>
    </Card>
  );
}

function Stat({ label, value }: { label: string; value: number | string }) {
  return (
    <div className="hm-stat">
      <span className="hm-num ui-num">{value}</span>
      <span className="hm-stat-label">{label}</span>
    </div>
  );
}

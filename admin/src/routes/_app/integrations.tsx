import { useQuery, useSuspenseQuery } from '@tanstack/react-query';
import { createFileRoute, Link } from '@tanstack/react-router';
import { RefreshCw } from 'lucide-react';
import { AnalyticsCard } from '../../analytics-card';
import { sessionQuery } from '../../api';
import { can } from '../../capabilities';
import { DRIVER_STATE, emailSettingsQuery, senderLine } from '../../email';
import { formatDateTime } from '../../format';
import { IntegrationSearch, integrationsQuery } from '../../integrations';
import { Badge, type BadgeTone } from '../../ui/Badge';
import { Button } from '../../ui/Button';
import { Segmented } from '../../ui/Choice';
import { EmptyState, LoadError, Page, PageHeader, Toolbar } from '../../ui/Page';
import { Select } from '../../ui/Select';
import '../../integrations.css';

export const Route = createFileRoute('/_app/integrations')({ validateSearch: IntegrationSearch, component: IntegrationsPage });
const CATEGORIES = [{ value: 'analytics', label: 'Analytics' }, { value: 'messaging', label: 'Messaging' }, { value: 'translation', label: 'Translation' }];
const STATUS = { connected: { label: 'Connected', tone: 'ok' }, attention: { label: 'Needs attention', tone: 'warn' }, not_connected: { label: 'Not connected', tone: 'default' } } satisfies Record<string, { label: string; tone: BadgeTone }>;

function IntegrationsPage() {
  const { data: profile } = useSuspenseQuery(sessionQuery);
  const filters = Route.useSearch();
  const navigate = Route.useNavigate();
  const allowed = can(profile, 'integrations:read');
  const directory = useQuery({ ...integrationsQuery(filters), enabled: allowed });
  if (!allowed) return <Page><PageHeader title="Integrations" /><EmptyState title="Your role cannot view integrations" /></Page>;
  const counts = directory.data?.counts;
  const count = (value: number | undefined) => value === undefined ? '' : ` (${value})`;
  return <Page label="Integrations" className="integration-page">
    <PageHeader title="Integrations" sub="Connect analytics and see the connection status of the services your site uses." actions={<Button busy={directory.isFetching} onClick={() => void directory.refetch()}><RefreshCw size={14} aria-hidden />Refresh directory</Button>} />
    <AnalyticsCard profile={profile} />
    {directory.data && <WebhooksCard {...directory.data.webhooks} manage={can(profile, 'webhooks:manage')} />}
    {can(profile, 'integrations:manage') && <MonitoringCard />}
    {can(profile, 'settings:manage') && <EmailCard />}
    <Toolbar>
      <Segmented label="Connection status" value={filters.status ?? 'all'} onValueChange={(status) => void navigate({ search: { ...filters, status: status === 'connected' || status === 'attention' || status === 'not_connected' ? status : undefined } })} options={[
        { value: 'all', label: `All${count(counts?.total)}` }, { value: 'connected', label: `Connected${count(counts?.connected)}` },
        { value: 'attention', label: `Needs attention${count(counts?.attention)}` }, { value: 'not_connected', label: `Not connected${count(counts?.not_connected)}` },
      ]} />
      <span className="pg-grow" />
      <Select label="Integration category" value={filters.category ?? 'all'} onValueChange={(category) => void navigate({ search: { ...filters, category: category === 'analytics' || category === 'messaging' || category === 'translation' ? category : undefined } })} options={[{ value: 'all', label: 'All categories' }, ...CATEGORIES]} />
    </Toolbar>
    {directory.isPending ? <p role="status">Loading integrations…</p> : directory.isError ? <LoadError what="integrations" onRetry={() => void directory.refetch()} /> : directory.data.items.length === 0 ? <EmptyState title="No integrations match these filters"><Button onClick={() => void navigate({ search: {} })}>Clear filters</Button></EmptyState> : CATEGORIES.map((category) => {
      const items = directory.data.items.filter((item) => item.category === category.value);
      return items.length > 0 && <section className="integration-category" key={category.value} aria-labelledby={`category-${category.value}`}>
        <h2 id={`category-${category.value}`}>{category.label}</h2>
        <ul>{items.map((item) => <li className="integration-row" key={item.provider}>
          <div className="integration-copy"><h3><bdi>{item.name}</bdi></h3><p>{item.description}</p><p className="integration-summary">{item.summary || 'No connection status recorded.'}</p></div>
          <div className="integration-status"><Badge tone={STATUS[item.status].tone}>{STATUS[item.status].label}</Badge>{item.stale && <span className="integration-stale">Status may be out of date</span>}<span>{item.last_checked_at ? <>Checked <time dateTime={item.last_checked_at}>{formatDateTime(item.last_checked_at)}</time></> : 'No check recorded'}</span></div>
        </li>)}</ul>
      </section>;
    })}
  </Page>;
}

function WebhooksCard({ endpoints, off, manage }: { endpoints: number; off: number; manage: boolean }) {
  return <section className="integration-category" aria-labelledby="category-webhooks">
    <h2 id="category-webhooks">Webhooks</h2>
    <ul><li className="integration-row">
      <div className="integration-copy"><h3>Outgoing webhooks</h3><p>Tell your other services when an entry goes live, changes or is taken down.</p><p className="integration-summary">{endpoints === 0 ? 'No endpoints.' : `${endpoints} ${endpoints === 1 ? 'endpoint' : 'endpoints'}`}</p></div>
      <div className="integration-status">{off > 0 ? <Badge tone="warn">{off} turned off</Badge> : endpoints > 0 && <Badge tone="ok">All on</Badge>}<Link className="ui-btn" to="/integrations/webhooks" search={{ view: 'endpoints', page: 1 }}>{manage ? 'Manage webhooks' : 'View webhooks'}</Link></div>
    </li></ul>
  </section>;
}

function MonitoringCard() {
  return <section className="integration-category" aria-labelledby="category-monitoring">
    <h2 id="category-monitoring">Monitoring</h2>
    <ul><li className="integration-row">
      <div className="integration-copy"><h3>Logs and metrics</h3><p>See whether the monitoring service accepts what this server sends, and send a test log.</p></div>
      <div className="integration-status"><Link className="ui-btn" to="/integrations/monitoring">Open monitoring</Link></div>
    </li></ul>
  </section>;
}

function EmailCard() {
  const settings = useQuery(emailSettingsQuery);
  const state = settings.data && DRIVER_STATE[settings.data.driver ?? 'off'];
  return <section className="integration-category" aria-labelledby="category-email">
    <h2 id="category-email">Email</h2>
    <ul><li className="integration-row">
      <div className="integration-copy"><h3>Mail from this site</h3><p>Choose the sender and which notifications are mailed, and see what was not delivered.</p><p className="integration-summary">{settings.isError ? 'Could not load the email status.' : settings.data ? <bdi>{senderLine(settings.data) || 'No sender address.'}</bdi> : 'Loading the email status…'}</p></div>
      <div className="integration-status">{state && <Badge tone={state.tone}>{state.label}</Badge>}<Link className="ui-btn" to="/integrations/email" search={{ view: 'sender' }}>Email settings</Link></div>
    </li></ul>
  </section>;
}

import { useQueries, useQuery, useSuspenseQuery } from '@tanstack/react-query';
import { createFileRoute, Link } from '@tanstack/react-router';
import { ExternalLink } from 'lucide-react';
import {
  type AgentCard,
  agentCards,
  type AgentSettings,
  mcpAddressQuery,
  probeQuery,
  publicURL,
  type Reach,
  readiness,
  sourceURL,
  storedOff,
} from '../../../agents';
import { sessionQuery } from '../../../api';
import { can } from '../../../capabilities';
import { deployHistoryQuery } from '../../../deploys';
import { formatDateTime } from '../../../format';
import { settingsQuery } from '../../../settings';
import { SettingsLayout } from '../../../settings-layout';
import { settingsSections } from '../../../settings-sections';
import { Badge, type BadgeTone } from '../../../ui/Badge';
import { Page, PageHeader } from '../../../ui/Page';
import { settingsLoader } from './index';
import '../../../agents.css';

export const Route = createFileRoute('/_app/settings/agents')({
  loader: settingsLoader,
  component: AgentsPage,
});

function AgentsPage() {
  const { data: me } = useSuspenseQuery(sessionQuery);
  if (!can(me, 'settings:manage')) {
    return (
      <Page>
        <PageHeader title="Agents" />
        <p className="pg-alert" role="alert">
          Only administrators can manage settings.
        </p>
      </Page>
    );
  }
  return <AgentsData showBuilds={can(me, 'deploys:manage')} />;
}

const probed = agentCards.filter((card) => card.probe);

function AgentsData({ showBuilds }: { showBuilds: boolean }) {
  const { data: settings } = useSuspenseQuery(settingsQuery);
  const info = settingsSections.find((item) => item.id === 'agents') ?? settingsSections[0];
  const site = settings.site_url;
  const reaches = useQueries({
    queries: probed.map((card) => ({ ...probeQuery(publicURL(site, card.probe ?? '/')), enabled: site !== '' })),
  });
  const reachOf = new Map(probed.map((card, i) => [card.id, reaches[i]?.data]));
  const { ready, unknown, total } = readiness(probed.map((card) => reachOf.get(card.id)));
  const checking = reaches.some((r) => r.isPending);
  return (
    <SettingsLayout active="agents">
      <Page>
        <PageHeader title={info.label} sub={info.description} />
        <section className="ag-intro" aria-labelledby="ag-intro-title">
          <div>
            <h2 id="ag-intro-title">Everything agents see, in one place</h2>
            <p>
              AI assistants and search engines read your site through these doors. Nothing here changes a setting yet;
              the switches arrive in a later release.
            </p>
            {unknown > 0 && (
              <p>
                Unknown means the site answered, but the browser does not let the admin read the reply from another
                address. Open the link to check it.
              </p>
            )}
          </div>
          <p className="ag-ready" aria-live="polite">
            {site === '' ? 'Set the site address in General to check' : checking ? 'Checking…' : `${ready} of ${total} ready${unknown > 0 ? `, ${unknown} unknown` : ''}`}
          </p>
        </section>
        <div className="ag-grid">
          {agentCards.map((card) => (
            <AgentCardView
              key={card.id}
              card={card}
              site={site}
              settings={settings.agent_settings}
              reach={reachOf.get(card.id)}
              checking={site !== '' && (reaches[probed.indexOf(card)]?.isPending ?? false)}
              showBuilds={showBuilds}
            />
          ))}
        </div>
      </Page>
    </SettingsLayout>
  );
}

function chip(card: AgentCard, settings: AgentSettings, reach: Reach | undefined, checking: boolean): { tone: BadgeTone; text: string } {
  if (card.status === 'not-built') return { tone: 'default', text: 'Not built yet' };
  if (card.status === 'on') return { tone: 'ok', text: 'On' };
  if (card.probe) {
    if (checking) return { tone: 'default', text: 'Checking' };
    if (!reach) return { tone: 'warn', text: 'Unknown' };
    if (reach.state === 'on') return { tone: 'ok', text: 'On' };
    if (reach.state === 'unknown') return { tone: 'warn', text: 'Unknown' };
    return { tone: 'err', text: 'Not reachable' };
  }
  return storedOff(card, settings) ? { tone: 'default', text: 'Off' } : { tone: 'ok', text: 'On' };
}

function AgentCardView({
  card,
  site,
  settings,
  reach,
  checking,
  showBuilds,
}: {
  card: AgentCard;
  site: string;
  settings: AgentSettings;
  reach: Reach | undefined;
  checking: boolean;
  showBuilds: boolean;
}) {
  const status = chip(card, settings, reach, checking);
  const urls = site === '' ? [] : [card.probe, ...(card.extra ?? [])].filter((p) => p !== undefined).map((p) => publicURL(site, p));
  const rows = card.stored?.(settings) ?? [];
  const titleId = `ag-${card.id}`;
  return (
    <article className="pg-card ag-card" aria-labelledby={titleId}>
      <header>
        <h3 id={titleId}>{card.title}</h3>
        <Badge tone={status.tone}>{status.text}</Badge>
      </header>
      <div className="ag-body">
        <p>{card.does}</p>
        <p className="ag-serves">For: {card.serves}</p>
        {reach?.state === 'down' && (
          <p className="ag-down">
            {reach.status ? `The site answered ${reach.status}.` : 'The site did not answer.'}
          </p>
        )}
        {card.id === 'mcp' && <McpDetails site={site} />}
        {card.id === 'markdown-copies' && <p className="ag-serves">Example: any page address with .md on the end.</p>}
        {card.id === 'sitemaps' && showBuilds && <LastBuild />}
        {urls.length > 0 && (
          <ul className="ag-urls" aria-label="Addresses">
            {urls.map((url) => <li key={url}><code>{url}</code></li>)}
          </ul>
        )}
        {rows.length > 0 && (
          <dl className="ag-stored">
            {rows.map((row) => (
              <div key={row.label}>
                <dt>{row.label}</dt>
                <dd>{row.value}</dd>
              </div>
            ))}
          </dl>
        )}
      </div>
      <footer>
        {urls[0] && (
          <a href={urls[0]} target="_blank" rel="noreferrer">
            Open<span className="visually-hidden"> {card.title}</span> <ExternalLink size={13} aria-hidden />
          </a>
        )}
        <a href={sourceURL(card.source)} target="_blank" rel="noreferrer">
          Source<span className="visually-hidden"> of {card.title}</span> <ExternalLink size={13} aria-hidden />
        </a>
      </footer>
    </article>
  );
}

function McpDetails({ site }: { site: string }) {
  const { data, isPending } = useQuery({ ...mcpAddressQuery(site), enabled: site !== '' });
  let address = 'Checking…';
  if (!isPending || site === '') {
    if (data?.state === 'public') address = data.url;
    else if (data?.state === 'unknown') address = 'Unknown: the site did not return its MCP address.';
    else address = 'Private: set MCP_PUBLIC_URL to show an address';
  }
  return (
    <>
      <p className="ag-urls">{data?.state === 'public' ? <code>{address}</code> : address}</p>
      <p className="ag-serves">
        A token's scopes decide what an assistant may do: read scopes let it read content, write scopes let it
        save drafts. Create a token for each assistant in <Link to="/tokens">API tokens</Link>.
      </p>
    </>
  );
}

function LastBuild() {
  const { data } = useQuery(deployHistoryQuery(1));
  const last = data?.runs.find((run) => run.status === 'succeeded' && run.finished_at);
  if (!data) return null;
  return (
    <p className="ag-serves">
      {last?.finished_at ? `Last build: ${formatDateTime(last.finished_at)}` : 'No finished build yet.'}
    </p>
  );
}

import { useQuery, useSuspenseQuery } from '@tanstack/react-query';
import { createFileRoute, Link, useNavigate } from '@tanstack/react-router';
import { ExternalLink } from 'lucide-react';
import type { ReactNode } from 'react';
import { z } from 'zod';
import {
  type AgentCard,
  agentCards,
  type AgentSettings,
  mcpAddressQuery,
  publicURL,
  type Reach,
  reachabilityQuery,
  reachOf,
  sourceURL,
  storedOff,
} from '../../../agents';
import { AgentPolicyForm, AgentSwitchField } from '../../../agent-policy-form';
import { agentCardId, ReadinessPanel } from '../../../agent-readiness-panel';
import { type CloudflareCard, cloudflareCards, cloudflareChecked } from '../../../agents-cloudflare';
import { AgentPreviews, previewTabs } from '../../../agent-previews';
import { sessionQuery } from '../../../api';
import { can } from '../../../capabilities';
import { deployHistoryQuery } from '../../../deploys';
import { formatDateTime } from '../../../format';
import { settingsQuery } from '../../../settings';
import { botName, signedBotsQuery, treatmentLabels, webBotAuthSources } from '../../../signed-bots';
import { SettingsLayout } from '../../../settings-layout';
import { seoCheckCodes } from '../../../seo-check';
import { settingsSections } from '../../../settings-sections';
import { SiteCheckSection } from '../../../site-check';
import { Badge, type BadgeTone } from '../../../ui/Badge';
import { Button } from '../../../ui/Button';
import { EmptyState, LoadError, Page, PageHeader, SkeletonRows } from '../../../ui/Page';
import { Table } from '../../../ui/Table';
import { settingsLoader } from './index';
import '../../../agents.css';
import '../../../site-check.css';

const AgentsSearch = z.object({
  flag: z.enum(seoCheckCodes).optional().catch(undefined),
  page: z.number().int().positive().default(1).catch(1),
  preview: z.uuid().optional().catch(undefined),
  tab: z.enum(previewTabs).default('search').catch('search'),
});

export const Route = createFileRoute('/_app/settings/agents')({
  validateSearch: AgentsSearch,
  loader: settingsLoader,
  component: AgentsPage,
});

function AgentsPage() {
  const { data: me } = useSuspenseQuery(sessionQuery);
  const { flag, page } = Route.useSearch();
  const siteCheck = <SiteCheckSection me={me} flag={flag} page={page} />;
  if (!can(me, 'settings:manage')) {
    return (
      <Page>
        <PageHeader title="Agents" />
        <p className="pg-alert" role="alert">
          Only administrators can manage settings.
        </p>
        {siteCheck}
      </Page>
    );
  }
  return <AgentsData showBuilds={can(me, 'deploys:manage')} siteCheck={siteCheck} />;
}

const probed = agentCards.filter((card) => card.probe);

function AgentsData({ showBuilds, siteCheck }: { showBuilds: boolean; siteCheck: ReactNode }) {
  const { data: settings } = useSuspenseQuery(settingsQuery);
  const info = settingsSections.find((item) => item.id === 'agents') ?? settingsSections[0];
  const site = settings.site_url;
  const { data: reachability, isPending: checking, isError: checkFailed } = useQuery(reachabilityQuery);
  // After a failed refetch the cache still holds the last good answer; it is
  // not shown as current.
  const reaches = new Map(
    probed.map((card) => [card.id, checking ? undefined : reachOf(checkFailed ? undefined : reachability?.paths[card.probe ?? ''])]),
  );
  // Probed cards link to the address the server checked, not the editable setting.
  const checkedSite = reachability?.base_url || site;
  const { preview, tab } = Route.useSearch();
  const navigate = useNavigate({ from: Route.fullPath });
  const unknown = probed.filter((card) => reaches.get(card.id)?.state === 'unknown').length;
  return (
    <SettingsLayout active="agents">
      <Page>
        <PageHeader title={info.label} sub={info.description} />
        <section className="ag-intro" aria-labelledby="ag-intro-title">
          <div>
            <h2 id="ag-intro-title">Everything agents see, in one place</h2>
            <p>
              AI assistants and search engines read your site through these doors. Set what AI may do with your
              content, which crawlers may visit and which files the site publishes for agents, then save once.
            </p>
            {unknown > 0 && (
              <p>
                Unknown means the server could not finish the check: its SITE_URL is not set, or the check failed.
                Open the link to check it.
              </p>
            )}
          </div>
        </section>
        <ReadinessPanel />
        {siteCheck}
        <AgentPolicyForm settings={settings}>
          <div className="ag-grid">
            {agentCards.map((card) => (
              <AgentCardView
                key={card.id}
                card={card}
                site={card.probe ? checkedSite : site}
                settings={settings.agent_settings}
                reach={reaches.get(card.id)}
                checking={checking && card.probe !== undefined}
                showBuilds={showBuilds}
              />
            ))}
          </div>
        </AgentPolicyForm>
        <SignedBotsCard />
        <AgentPreviews
          settings={settings}
          entryId={preview}
          onEntryChange={(id) => void navigate({ search: (prev) => ({ ...prev, preview: id }), replace: true })}
          tab={tab}
          onTabChange={(next) => void navigate({ search: (prev) => ({ ...prev, tab: next }), replace: true })}
        />
        <CloudflareSection />
      </Page>
    </SettingsLayout>
  );
}

function chip(card: AgentCard, settings: AgentSettings, reach: Reach | undefined, checking: boolean): { tone: BadgeTone; text: string } {
  if (card.status === 'not-built') return { tone: 'default', text: 'Not built yet' };
  if (card.status === 'on') return { tone: 'ok', text: 'On' };
  // A file switched off answers 404 on purpose, so the probe is not asked.
  if (storedOff(card, settings)) return { tone: 'default', text: 'Off' };
  if (card.probe) {
    if (checking) return { tone: 'default', text: 'Checking' };
    if (!reach) return { tone: 'warn', text: 'Unknown' };
    if (reach.state === 'on') return { tone: 'ok', text: 'On' };
    if (reach.state === 'unknown') return { tone: 'warn', text: 'Unknown' };
    return { tone: 'err', text: 'Not reachable' };
  }
  return { tone: 'ok', text: 'On' };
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
  const off = storedOff(card, settings);
  const urls = site === '' ? [] : [card.probe, ...(card.extra ?? [])].filter((p) => p !== undefined).map((p) => publicURL(site, p));
  const rows = card.stored?.(settings) ?? [];
  const titleId = `ag-${card.id}`;
  return (
    <article id={agentCardId(card.id)} tabIndex={-1} className="pg-card ag-card" aria-labelledby={titleId}>
      <header>
        <h3 id={titleId}>{card.title}</h3>
        <Badge tone={status.tone}>{status.text}</Badge>
      </header>
      <div className="ag-body">
        <p>{card.does}</p>
        <p className="ag-serves">For: {card.serves}</p>
        {!off && reach?.state === 'down' && (
          <p className="ag-down">
            {reach.status ? `The site answered ${reach.status}.` : 'The site did not return this file.'}
          </p>
        )}
        {card.id === 'mcp' && <McpDetails site={site} />}
        {card.id === 'markdown-copies' && <p className="ag-serves">Example: any page address with .md on the end.</p>}
        {(card.id === 'sitemaps' || card.id === 'llms-txt') && showBuilds && <LastBuild />}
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
        {card.switches && (
          <div className="ag-card-switches">
            {card.switches.map((sw) => <AgentSwitchField key={sw.key} sw={sw} site={site} />)}
          </div>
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
  if (!data) return null;
  const latest = data.runs[0];
  const last = data.runs.find((run) => run.status === 'succeeded' && run.finished_at);
  const base = last?.finished_at ? `Last successful build: ${formatDateTime(last.finished_at)}` : 'No successful build in the recent history.';
  const note = latest && latest.status !== 'succeeded' ? ` The latest run ${latest.status === 'running' ? 'is still running' : 'failed'}.` : '';
  return <p className="ag-serves">{latest ? base + note : 'No builds yet.'}</p>;
}

// Only administrators reach this card: AgentsPage renders AgentsData for
// settings:manage, the capability the signed-bots route requires.
export function SignedBotsCard() {
  const { data, isPending, isError, isFetching, refetch } = useQuery(signedBotsQuery);
  const refreshFailed = isError && data !== undefined && !isFetching;
  return (
    <article className="pg-card ag-card ag-bots" aria-labelledby="ag-bots-title">
      <header>
        <h3 id="ag-bots-title">Signed bots</h3>
        <Badge tone="ok">On</Badge>
      </header>
      <div className="ag-body">
        <p>
          Some crawlers sign each request with Web Bot Auth: the signature names a key, and the key is published in a
          directory on the crawler's own host. Sill checks the signature on every signed request and lists here the
          bots whose signature was valid in the last 30 days.
        </p>
        <p className="ag-serves">
          The name is what the bot declared, the host of its key directory and its key id. A valid signature proves the
          request came from whoever holds that key, not who owns the host, so the names are unverified.
        </p>
        {refreshFailed && (
          <div className="pg-alert" role="alert">
            <p>Could not refresh signed bots. The rows shown may be out of date.</p>
            <Button size="sm" onClick={() => void refetch()}>Try again</Button>
          </div>
        )}
        {isError && !data ? (
          <LoadError what="the signed bots" onRetry={() => void refetch()} />
        ) : (
          <div className="pg-tbl pg-wide pg-stack">
            <Table label="Signed bots">
              <thead>
                <tr>
                  <th scope="col">Bot (unverified)</th>
                  <th scope="col">Key id</th>
                  <th scope="col">Last seen</th>
                  <th scope="col">Requests</th>
                  <th scope="col">Last answer</th>
                </tr>
              </thead>
              <tbody>
                {isPending && <SkeletonRows rows={2} cols={5} />}
                {data?.map((bot) => (
                  <tr key={`${bot.agent} ${bot.key_id}`}>
                    <td>{botName(bot)}</td>
                    <td data-label="Key id">
                      <code>{bot.key_id}</code>
                    </td>
                    <td data-label="Last seen">{formatDateTime(bot.last_seen)}</td>
                    <td data-label="Requests">{bot.count.toLocaleString()}</td>
                    <td data-label="Last answer">{treatmentLabels[bot.last_treatment] ?? bot.last_treatment}</td>
                  </tr>
                ))}
              </tbody>
            </Table>
            {data?.length === 0 && <EmptyState title="No signed bots seen in the last 30 days" />}
          </div>
        )}
      </div>
      <footer>
        {webBotAuthSources.map((source) => (
          <a key={source.url} href={source.url} target="_blank" rel="noreferrer">
            {source.label}<span className="visually-hidden"> for signed bots</span> <ExternalLink size={13} aria-hidden />
          </a>
        ))}
      </footer>
    </article>
  );
}

function CloudflareSection() {
  return (
    <section className="ag-cf" aria-labelledby="ag-cf-title">
      <h2 id="ag-cf-title">Cloudflare</h2>
      <p className="ag-serves">
        If your site runs behind Cloudflare, these features change what agents get. They are set in your Cloudflare
        dashboard, not here.
      </p>
      <div className="ag-grid">
        {cloudflareCards.map((card) => <CloudflareCardView key={card.id} card={card} />)}
      </div>
    </section>
  );
}

function CloudflareCardView({ card }: { card: CloudflareCard }) {
  const titleId = `ag-cf-${card.id}`;
  return (
    <article className="pg-card ag-card" aria-labelledby={titleId}>
      <header>
        <h3 id={titleId}>{card.title}</h3>
      </header>
      <div className="ag-body">
        <p>{card.does}</p>
        <dl className="ag-cf-facts">
          <div>
            <dt>Cost</dt>
            <dd>{card.cost}</dd>
          </div>
          <div>
            <dt>Risk</dt>
            <dd>{card.risk}</dd>
          </div>
          <div>
            <dt>With Sill</dt>
            <dd>{card.ours}</dd>
          </div>
        </dl>
        <p className="ag-serves">Figures checked {cloudflareChecked}.</p>
      </div>
      <footer>
        {card.sources.map((source) => (
          <a key={source.url} href={source.url} target="_blank" rel="noreferrer">
            {source.label}<span className="visually-hidden"> for {card.title}</span> <ExternalLink size={13} aria-hidden />
          </a>
        ))}
      </footer>
    </article>
  );
}

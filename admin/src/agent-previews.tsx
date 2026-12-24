import { useQuery } from '@tanstack/react-query';
import { type ReactNode, useState } from 'react';
import {
  type AgentPreview,
  agentPreviewQuery,
  entryPublicPath,
  jsonLdTypes,
  type PreviewKind,
  previewState,
  searchResultPath,
  shareImageUrl,
  socialCard,
} from './agent-preview';
import { ApiError } from './api';
import { type Entry, entryListQuery, entryQuery } from './entries';
import { languagesQuery } from './languages';
import { siteQuery } from './nav';
import { SearchPreview } from './search-preview';
import type { SiteSettings } from './settings';
import { Badge } from './ui/Badge';
import { Select } from './ui/Select';
import { TabPanel, Tabs } from './ui/Tabs';
import './agent-previews.css';

export const previewTabs = ['search', 'social', 'jsonld', 'markdown', 'llms'] as const;
export type PreviewTab = (typeof previewTabs)[number];

const tabs: { value: PreviewTab; label: string }[] = [
  { value: 'search', label: 'Search result' },
  { value: 'social', label: 'Social card' },
  { value: 'jsonld', label: 'JSON-LD' },
  { value: 'markdown', label: 'Markdown copy' },
  { value: 'llms', label: 'llms.txt' },
];

// Previews of one published entry as search engines, social sites and agents
// get it. The JSON-LD, Markdown and llms.txt tabs go through the API, which
// fetches the public site for the browser.
export function AgentPreviews({
  settings,
  entryId,
  onEntryChange,
  tab,
  onTabChange,
}: {
  settings: SiteSettings;
  entryId: string | undefined;
  onEntryChange: (id: string) => void;
  tab: PreviewTab;
  onTabChange: (tab: PreviewTab) => void;
}) {
  const site = useQuery(siteQuery);
  const list = useQuery(entryListQuery({ page: 1, perPage: 100, status: 'published' }));
  const languages = useQuery(languagesQuery);
  const entry = useQuery({ ...entryQuery(entryId ?? ''), enabled: entryId !== undefined });
  const options = (list.data?.data ?? []).map((e) => ({ value: e.id, label: `${e.title || 'Untitled'} (${e.lang}, /${e.slug})` }));
  let picked: ReactNode = <p className="pg-note">Pick an entry to see its previews.</p>;
  if (entryId !== undefined) {
    if (entry.isError) picked = <p className="pg-alert" role="alert">{errorText(entry.error)}</p>;
    else if (entry.data && entry.data.status !== 'published') {
      picked = <p className="pg-note">This entry is not published, so the public site has nothing to show for it. Pick a published entry.</p>;
    } else if (entry.data) picked = undefined;
    else picked = <p className="pg-note">Loading…</p>;
  }
  const withEntry = (render: (e: Entry) => ReactNode) => picked ?? (entry.data ? render(entry.data) : null);
  return (
    <section className="pg-card ag-previews" aria-labelledby="ag-previews-title">
      <div className="pg-card-h">
        <div className="pg-card-ht">
          <h2 id="ag-previews-title">Previews</h2>
          <p>How a published entry looks to search engines, social sites and agents. Nothing here changes the entry.</p>
        </div>
      </div>
      <div className="pg-card-b">
        <Select
          label="Entry"
          options={options}
          {...(entryId !== undefined && { value: entryId })}
          onValueChange={onEntryChange}
          placeholder={list.isPending ? 'Loading entries…' : 'Choose a published entry'}
          description="The 100 most recent published entries."
        />
        {list.isError && <p className="pg-alert" role="alert">{errorText(list.error)}</p>}
        <Tabs label="Preview" tabs={tabs} value={tab} onValueChange={(next) => onTabChange(previewTabs.find((t) => t === next) ?? 'search')}>
          <TabPanel value="search">
            <div className="ag-preview">
              {withEntry((e) => {
                const card = socialCard(e, settings);
                // The language prefix comes from the languages list, so the
                // address waits for it rather than showing a path without one.
                let path = 'Loading address…';
                if (languages.isError) path = 'Address unavailable';
                else if (languages.data) {
                  const homepage = settings.languages[e.lang]?.home_entry_id === e.id;
                  path = searchResultPath(site.data?.site_url, entryPublicPath(e, languages.data, homepage));
                }
                return (
                  <>
                    <span className="ui-label" id="ag-serp-label">Search result</span>
                    <SearchPreview labelledBy="ag-serp-label" path={path} title={card.title} description={card.description} />
                  </>
                );
              })}
            </div>
          </TabPanel>
          <TabPanel value="social">
            <div className="ag-preview">{withEntry((e) => <SocialCardView entry={e} settings={settings} siteUrl={site.data?.site_url} />)}</div>
          </TabPanel>
          <TabPanel value="jsonld">
            <div className="ag-preview">{withEntry((e) => <FetchedPreview kind="jsonld" target={e.id} settings={settings} />)}</div>
          </TabPanel>
          <TabPanel value="markdown">
            <div className="ag-preview">{withEntry((e) => <FetchedPreview kind="markdown" target={e.id} settings={settings} />)}</div>
          </TabPanel>
          <TabPanel value="llms">
            <LlmsPreview settings={settings} />
          </TabPanel>
        </Tabs>
      </div>
    </section>
  );
}

function SocialCardView({ entry, settings, siteUrl }: { entry: Entry; settings: SiteSettings; siteUrl: string | undefined }) {
  const card = socialCard(entry, settings);
  const image = shareImageUrl(card.image, siteUrl);
  return (
    <>
      <article className="ag-social">
        {image && <img src={image} alt="" />}
        <h3>{card.title}</h3>
        {card.description && <p>{card.description}</p>}
      </article>
      {!card.image && <p className="pg-note">No share image is set in this entry's SEO tab.</p>}
      {card.image && !image && <p className="pg-note">Set the site address to preview the share image.</p>}
    </>
  );
}

function LlmsPreview({ settings }: { settings: SiteSettings }) {
  const languages = useQuery(languagesQuery);
  const active = (languages.data ?? []).filter((l) => l.active);
  const [lang, setLang] = useState<string | undefined>(undefined);
  const current = lang ?? settings.default_language;
  return (
    <div className="ag-preview">
      <Select
        label="Language"
        options={active.map((l) => ({ value: l.code, label: `${l.name} (${l.code})` }))}
        value={current}
        onValueChange={setLang}
        description="The site serves one llms.txt with a section for each language."
      />
      <FetchedPreview kind="llms" target={current} settings={settings} />
    </div>
  );
}

function FetchedPreview({ kind, target, settings }: { kind: PreviewKind; target: string; settings: SiteSettings }) {
  const { data, isPending, isError, error } = useQuery(agentPreviewQuery(kind, target));
  if (isPending) return <p className="pg-note">Fetching from the public site…</p>;
  if (isError) return <p className="pg-alert" role="alert">{errorText(error)}</p>;
  return <PreviewBody kind={kind} preview={data} settings={settings} />;
}

export function PreviewBody({ kind, preview, settings }: { kind: PreviewKind; preview: AgentPreview; settings: SiteSettings }) {
  const state = previewState(kind, preview, settings.agent_settings);
  const status = preview.status ? `${preview.path} answered ${preview.status}` : preview.path;
  if (state.state === 'off') {
    return (
      <>
        <p className="ag-preview-status">
          <Badge>Off</Badge> Switched off in Agents settings.
        </p>
        <p className="pg-note">{status}.</p>
      </>
    );
  }
  if (state.state !== 'ok') {
    return (
      <p className="ag-preview-status">
        <Badge tone="err">Not reachable</Badge> {state.message} <code>{preview.path}</code>
      </p>
    );
  }
  const cut = preview.truncated && <p className="pg-note">The file was cut off at 256 KB.</p>;
  if (kind === 'jsonld') {
    const blocks = preview.json_ld ?? [];
    const types = jsonLdTypes(blocks);
    return (
      <>
        <p className="pg-note">{status}.</p>
        {cut}
        {blocks.length === 0 ? (
          <p className="pg-note">{preview.truncated ? 'No JSON-LD found in the first 256 KB.' : 'The page has no JSON-LD.'}</p>
        ) : (
          <>
            <ul className="ag-preview-types" aria-label="Types in the graph">
              {types.map((t) => <li key={t}><Badge>{t}</Badge></li>)}
            </ul>
            <pre className="ag-preview-text" tabIndex={0} aria-label="JSON-LD">{JSON.stringify(blocks.length === 1 ? blocks[0] : blocks, null, 2)}</pre>
          </>
        )}
      </>
    );
  }
  return (
    <>
      <p className="pg-note">{status}.</p>
      {cut}
      <pre className="ag-preview-text" tabIndex={0} aria-label={kind === 'llms' ? 'llms.txt' : 'Markdown copy'}>{preview.body ?? ''}</pre>
    </>
  );
}

function errorText(err: unknown): string {
  return err instanceof ApiError ? err.message : 'The preview could not be loaded.';
}

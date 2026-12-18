import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { useRef, useState } from 'react';
import { formatDateTime } from './format';
import { formatBytes } from './media-library';
import { siteQuery } from './nav';
import { showToast } from './toast';
import { createExport, type ExportInput, exportsQuery, operationActive, TOOL_PAGE_SIZE, toolKeys } from './tools';
import { Badge } from './ui/Badge';
import { Button } from './ui/Button';
import { Checkbox, RadioCard, RadioGroup, Switch } from './ui/Choice';
import { EmptyState, LoadError, PrevNext, Toolbar } from './ui/Page';

export function ExportsPanel({ page, onPage }: { page: number; onPage: (page: number) => void }) {
  const client = useQueryClient();
  const site = useQuery(siteQuery);
  const history = useQuery(exportsQuery(page));
  const [format, setFormat] = useState<'json' | 'wxr'>('json');
  const [pages, setPages] = useState(true);
  const [posts, setPosts] = useState(true);
  const [allLanguages, setAllLanguages] = useState(true);
  const [langs, setLangs] = useState<string[]>([]);
  const [drafts, setDrafts] = useState(false);
  const [media, setMedia] = useState(false);
  const request = useRef<{ body: string; key: string } | null>(null);
  const create = useMutation({
    mutationFn: ({ input, key }: { input: ExportInput; key: string }) => createExport(input, key),
    onSuccess: () => { request.current = null; void client.invalidateQueries({ queryKey: toolKeys.all }); showToast('Export queued. The download appears when it is ready.'); },
    onError: () => { void client.invalidateQueries({ queryKey: toolKeys.all }); },
    meta: { errorMessage: 'Could not queue the export. Check the run history before trying again.' },
  });
  const codes = site.data?.languages.map((language) => language.code) ?? [];
  return <section className="ops-panel" aria-label="Content export">
    <form className="ops-export-form" onSubmit={(event) => {
      event.preventDefault();
      if ((!pages && !posts) || (!allLanguages && langs.length === 0)) return;
      const types: Array<'page' | 'post'> = [];
      if (pages) types.push('page'); if (posts) types.push('post');
      const input: ExportInput = { format, types, langs: allLanguages ? [] : langs, include_drafts: drafts, include_media: media };
      const body = JSON.stringify(input);
      if (!request.current || request.current.body !== body) request.current = { body, key: crypto.randomUUID() };
      onPage(1);
      create.mutate({ input, key: request.current.key });
    }}>
      <h2>New export</h2><p className="ui-help">Download your content without changing the site. Trashed entries are excluded.</p>
      <fieldset className="ops-fields" disabled={create.isPending}>
        <legend className="ui-sr">Export options</legend>
        <RadioGroup disabled={create.isPending} label="Export format" value={format} onValueChange={(value) => setFormat(value === 'wxr' ? 'wxr' : 'json')}><RadioCard value="json" title="Sill JSON Lines" description="Entries, rich text and SEO in the format Sill's entry importer reads." /><RadioCard value="wxr" title="WordPress (WXR)" description="A WordPress export with entries as HTML, terms and authors. Author email addresses are not included." /></RadioGroup>
        <div className="ops-export-filters"><fieldset><legend>Content types</legend><Checkbox disabled={create.isPending} checked={pages} onCheckedChange={setPages}>Pages</Checkbox><Checkbox disabled={create.isPending} checked={posts} onCheckedChange={setPosts}>Posts</Checkbox>{!pages && !posts && <p className="ops-error">Choose at least one content type.</p>}</fieldset>
          <fieldset><legend>Languages</legend><Checkbox disabled={create.isPending} checked={allLanguages} onCheckedChange={(checked) => { setAllLanguages(checked); setLangs(checked ? [] : codes); }}>All languages</Checkbox>
            {codes.map((code) => <Checkbox disabled={create.isPending} key={code} checked={allLanguages || langs.includes(code)} onCheckedChange={(checked) => { const current = allLanguages ? codes : langs; setAllLanguages(false); setLangs(checked ? [...new Set([...current, code])] : current.filter((language) => language !== code)); }}><bdi>{code.toUpperCase()}</bdi></Checkbox>)}
            {!allLanguages && langs.length === 0 && <p className="ops-error">Choose at least one language.</p>}
          </fieldset></div>
        <Switch disabled={create.isPending} checked={media} onCheckedChange={setMedia}>Include referenced media files</Switch><p className="ui-help">With media, the download is a ZIP containing the export, local media and an integrity manifest.</p>
        <Switch disabled={create.isPending} checked={drafts} onCheckedChange={setDrafts}>Include drafts and private entries</Switch>{drafts && <p className="ops-warning">This file can contain content that is not public. Keep the download private.</p>}
        <div className="ops-form-footer"><p className="ui-help">Matching entry counts are recorded when the export is queued.</p><Button type="submit" variant="primary" disabled={create.isPending || (!pages && !posts) || (!allLanguages && langs.length === 0)}>{create.isPending ? 'Queuing export…' : 'Start export'}</Button></div>
      </fieldset>
    </form>
    <Toolbar><h2>Run history</h2><span className="pg-grow" /><Button disabled={history.isFetching} onClick={() => void history.refetch()}>Refresh</Button></Toolbar>
    {history.isPending ? <p role="status">Loading exports…</p> : history.isError ? <LoadError what="export history" onRetry={() => void history.refetch()} /> : history.data.length === 0 ? <EmptyState title="No exports yet"><p>Choose a format and start an export above.</p></EmptyState> : <ul className="ops-list">{history.data.slice(0, TOOL_PAGE_SIZE).map((run) => <li key={run.id}>
      <div className="ops-copy"><strong><time dateTime={run.created_at}>{formatDateTime(run.created_at)}</time></strong><p className="ui-help">{run.format === 'json' ? 'JSON Lines' : 'WordPress WXR'}{run.filters.include_media && ' + media ZIP'} · {run.total} entries · {formatBytes(run.size_bytes)}</p><p className="ui-help">{Object.entries(run.counts.types).map(([type, total]) => `${total} ${type === 'page' ? 'pages' : 'posts'}`).join(' · ')}</p><p className="ui-help">{Object.entries(run.counts.languages).map(([lang, total]) => `${lang.toUpperCase()}: ${total}`).join(' · ')}</p>{run.expires_at && <p className="ui-help">Kept until {formatDateTime(run.expires_at)}</p>}{run.error && <p className="ops-error">{run.error}</p>}</div>
      <div className="ops-result"><Badge tone={run.status === 'failed' ? 'err' : run.downloadable ? 'ok' : 'default'}>{run.downloadable ? 'Ready' : run.status === 'succeeded' ? 'Expired' : run.status}</Badge>{operationActive(run) && <><progress max={Math.max(1, run.total)} value={run.progress} aria-label="Entries exported" /><span className="ui-help">{run.progress} of {run.total} entries</span></>}</div>
      {run.downloadable && <a className="ui-btn ui-btn-sm" href={`/api/v1/admin/exports/${run.id}/download`} download>Download</a>}
    </li>)}</ul>}
    <PrevNext label={`Page ${page}`} prevDisabled={page === 1 || history.isFetching} nextDisabled={history.isFetching || (history.data?.length ?? 0) <= TOOL_PAGE_SIZE} onPrev={() => onPage(page - 1)} onNext={() => onPage(page + 1)} />
  </section>;
}

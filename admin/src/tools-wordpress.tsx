import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { useRef, useState } from 'react';
import { formatDateTime } from './format';
import { formatBytes } from './media-library';
import { showToast } from './toast';
import { type ImportRun, importRunQuery, operationActive, retryWordPressImport, scanWordPress, startWordPressImport, toolKeys } from './tools';
import { Badge } from './ui/Badge';
import { Button } from './ui/Button';
import { Field, Input } from './ui/Field';
import { Dialog } from './ui/Overlay';
import { LoadError, Toolbar } from './ui/Page';

const LABELS = { queued: 'Queued', running: 'Running', scanned: 'Ready to import', succeeded: 'Complete', failed: 'Failed' };

export function WordPressPanel({ runId, onRun }: { runId: string | undefined; onRun: (id: string) => void }) {
  const client = useQueryClient();
  const [file, setFile] = useState<File | null>(null);
  const [fileError, setFileError] = useState('');
  const [confirming, setConfirming] = useState(false);
  const requestKey = useRef<string | undefined>(undefined);
  const run = useQuery({ ...importRunQuery(runId ?? ''), enabled: !!runId });
  const scan = useMutation({ mutationFn: ({ file, key }: { file: File; key: string }) => scanWordPress(file, key), meta: { errorMessage: 'Could not upload the export for scanning.' } });
  const start = useMutation({
    mutationFn: startWordPressImport,
    onSuccess: (saved) => { client.setQueryData(importRunQuery(saved.id).queryKey, saved); setConfirming(false); showToast('Content import queued.'); },
    meta: { errorMessage: 'Could not start the import. Refresh the run before trying again.' },
  });
  const retry = useMutation({ mutationFn: retryWordPressImport, onSuccess: () => { void client.invalidateQueries({ queryKey: toolKeys.all }); showToast('Run queued to resume from its checkpoint.'); }, meta: { errorMessage: 'Could not resume this run. Refresh its status before trying again.' } });
  const current = run.data;
  return <section className="ops-panel" aria-label="WordPress content import">
    <h2>Import from WordPress</h2><p className="ui-help">Start with a WXR export. Scan it first without changing content, then review what can be imported. Themes, plugin settings and user passwords are not part of this import.</p>
    <form className="ops-scan" onSubmit={(event) => {
      event.preventDefault(); if (!file || fileError) return;
      requestKey.current ??= crypto.randomUUID();
      scan.mutate({ file, key: requestKey.current }, { onSuccess: (saved) => { client.setQueryData(importRunQuery(saved.id).queryKey, saved); onRun(saved.id); showToast('Scan queued. Your site content is unchanged.'); } });
    }}>
      <Field label="WordPress WXR file" error={fileError}><Input type="file" accept=".xml,text/xml,application/xml" disabled={scan.isPending} onChange={(event) => {
        const next = event.target.files?.[0] ?? null;
        setFile(next); requestKey.current = undefined;
        setFileError(next && next.size > 64 * 1024 * 1024 ? 'Choose a WXR export no larger than 64 MiB. Do not trim content out to make it fit.' : '');
      }} /></Field>
      <p className="ui-help">A complete WordPress WXR export, up to 64 MiB. Scanning creates no entries, users, terms, media or redirects.</p>
      <Button type="submit" variant="primary" busy={scan.isPending} disabled={!file || !!fileError}>{scan.isPending ? 'Uploading export…' : 'Scan export'}</Button>
    </form>
    {runId && (run.isPending ? <p role="status">Loading the import run…</p> : run.isError ? <LoadError what="the import run" onRetry={() => void run.refetch()} /> : current && <>
      <Toolbar><h2>{current.mode === 'scan' ? 'Scan report' : 'Import run'}</h2><Badge tone={current.status === 'failed' ? 'err' : current.status === 'succeeded' || current.status === 'scanned' ? 'ok' : 'default'}>{LABELS[current.status]}</Badge><span className="pg-grow" /><Button disabled={run.isFetching} onClick={() => void run.refetch()}>Refresh</Button></Toolbar>
      <p><strong><bdi>{current.filename}</bdi></strong> · {formatBytes(current.size_bytes)} · Started {formatDateTime(current.created_at)}</p>
      <p className="ui-help">This run is in the page address, so you can bookmark it and return later.</p>
      {operationActive(current) && <p role="status">{current.mode === 'scan' ? 'Scanning export' : 'Importing content'}{current.checkpoint ? `: ${current.checkpoint.elements_done} objects processed (${current.checkpoint.phase}).` : '. Waiting for the worker.'}</p>}
      {current.error && <p className="ops-error" role="alert">{current.error}</p>}
      {current.report && <ScanReport report={current.report} />}
      {current.import_report && <ImportReport report={current.import_report} />}
      {current.mode === 'scan' && current.status === 'scanned' && <div className="ops-form-footer"><p className="ui-help">Importing can create public entries and contributor accounts, and fetch attachment URLs. Take a backup first.</p><Button variant="primary" onClick={() => setConfirming(true)}>Review and import…</Button></div>}
      {current.status === 'failed' && <Button busy={retry.isPending} onClick={() => retry.mutate(current.id)}>{retry.isPending ? 'Queuing resume…' : 'Resume failed run'}</Button>}
    </>)}
    <Dialog open={confirming} onOpenChange={(open) => { if (!start.isPending) setConfirming(open); }} role="alertdialog" title="Import this WordPress content?" description="This writes to your site. Published WordPress entries can become public, new authors become contributors without usable passwords, and media is fetched from public attachment URLs. Unsupported content remains skipped." footer={<><Button disabled={start.isPending} onClick={() => setConfirming(false)}>Cancel</Button><Button variant="primary" disabled={start.isPending || !current || current.mode !== 'scan' || current.status !== 'scanned'} onClick={() => { if (current) start.mutate(current.id, { onSuccess: (saved) => onRun(saved.id) }); }}>{start.isPending ? 'Starting import…' : 'Import content'}</Button></>}>
      <p className="ops-confirm">{current && <><bdi>{current.filename}</bdi>. </>}Have a current backup before continuing. Existing accounts are linked by email without changing their passwords or roles.</p>
    </Dialog>
  </section>;
}

function ScanReport({ report }: { report: NonNullable<ImportRun['report']> }) {
  return <div className="ops-report">
    <h3>Found in the export</h3><dl className="ops-metrics"><div><dt>Posts</dt><dd>{report.posts}</dd></div><div><dt>Pages</dt><dd>{report.pages}</dd></div><div><dt>Authors</dt><dd>{report.authors}</dd></div><div><dt>Media attachments</dt><dd>{report.media}</dd></div><div><dt>Categories</dt><dd>{report.categories}</dd></div><div><dt>Tags</dt><dd>{report.tags}</dd></div><div><dt>Menus</dt><dd>{report.menus}</dd></div><div><dt>Comments</dt><dd>{report.comments}</dd></div></dl>
    <p className="ui-help">{report.permalinks.kept} published paths match Sill. {report.permalinks.need_redirect} differ and need a redirect review before going live.</p>
    {report.comments > 0 && <p className="ops-warning">Comments are counted but are not imported.</p>}
    {report.unsupported_content > 0 && <div className="ops-warning"><strong>{report.unsupported_content} objects use unsupported page-builder content.</strong><p>These are not automatically converted.</p><ul>{(report.unsupported ?? []).map((item) => <li key={`${item.type}-${item.post_id}`}><bdi>{item.title}</bdi> ({item.type}): {item.builders.join(', ')}. {item.reason}</li>)}</ul></div>}
    {Object.keys(report.unsupported_post_types ?? {}).length > 0 && <div className="ops-warning"><h3>Unsupported content types</h3><ul>{Object.entries(report.unsupported_post_types).map(([type, count]) => <li key={type}><bdi>{type}</bdi>: {count} objects, not imported</li>)}</ul></div>}
  </div>;
}

function ImportReport({ report }: { report: NonNullable<ImportRun['import_report']> }) {
  return <div className="ops-report"><h3>Import results</h3>
    <dl className="ops-metrics"><div><dt>Entries created</dt><dd>{report.entries_created}</dd></div><div><dt>Entries already imported</dt><dd>{report.entries_skipped}</dd></div><div><dt>Media copied</dt><dd>{report.media_created}</dd></div><div><dt>Media already imported</dt><dd>{report.media_skipped}</dd></div><div><dt>Contributor accounts created</dt><dd>{report.users_created}</dd></div><div><dt>Existing accounts linked</dt><dd>{report.users_existing}</dd></div><div><dt>Terms created</dt><dd>{report.terms_created}</dd></div><div><dt>Menus created</dt><dd>{report.menus_created}</dd></div></dl>
    <p className="ui-help">{report.objects_skipped} unsupported or out-of-scope objects skipped. {report.menus_skipped} menus and {report.menu_items_skipped} navigation items skipped.</p>
    {(report.account_follow_up ?? []).length > 0 && <section className="ops-warning"><h3>Accounts needing follow-up</h3><p>Finish these accounts with the appropriate password reset or account access process.</p><ul>{report.account_follow_up.map((item) => <li key={item.source_id}><bdi>{item.login}</bdi> (<bdi>{item.email}</bdi>): {item.reason}</li>)}</ul></section>}
    {(report.entry_errors ?? []).length > 0 && <details><summary>{(report.entry_errors ?? []).length} posts and pages could not be imported</summary><ul>{(report.entry_errors ?? []).map((item) => <li key={item.source_id}>WordPress {item.type} {item.source_id} (<bdi>{item.title}</bdi>): {item.reason}</li>)}</ul></details>}
    {(report.media_errors ?? []).length > 0 && <details><summary>{report.media_errors.length} attachments could not be copied</summary><ul>{report.media_errors.map((item) => <li key={item.source_id}>WordPress attachment {item.source_id}: {item.reason}</li>)}</ul></details>}
    {(report.menu_errors ?? []).length > 0 && <details><summary>{report.menu_errors.length} menus could not be imported</summary><ul>{report.menu_errors.map((item) => <li key={item.source_id}><bdi>{item.menu}</bdi> at <bdi>{item.location}</bdi>: {item.reason}</li>)}</ul></details>}
    {(report.menu_item_errors ?? []).length > 0 && <details><summary>{report.menu_item_errors.length} navigation items could not be imported</summary><ul>{report.menu_item_errors.map((item) => <li key={item.source_id}>WordPress item {item.source_id}: {item.reason}</li>)}</ul></details>}
  </div>;
}

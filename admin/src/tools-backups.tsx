import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { useState } from 'react';
import { checkSecondStep } from './account-security';
import { formatDateTime } from './format';
import { formatBytes } from './media-library';
import { showToast } from './toast';
import { type Backup, backupStatusQuery, backupsQuery, createBackup, createDrill, deleteBackup, operationActive, restoreBackup, restorePreviewQuery, TOOL_PAGE_SIZE, toolKeys } from './tools';
import { Badge } from './ui/Badge';
import { Button } from './ui/Button';
import { Field, Input } from './ui/Field';
import { Dialog } from './ui/Overlay';
import { EmptyState, LoadError, PrevNext, Toolbar } from './ui/Page';

// A browser that skipped the second step at sign-in proves it before the
// download: a refused link would save the error as the file.
function DownloadLink({ href }: { href: string }) {
  const check = useMutation({ mutationFn: checkSecondStep, onSuccess: () => window.location.assign(href), meta: { errorMessage: 'Could not start the download. Try again.' } });
  return <a className="ui-btn ui-btn-sm" href={href} download onClick={(event) => { event.preventDefault(); if (!check.isPending) check.mutate(); }}>Download</a>;
}

export function BackupsPanel({ page, onPage }: { page: number; onPage: (page: number) => void }) {
  const client = useQueryClient();
  const status = useQuery(backupStatusQuery);
  const backups = useQuery(backupsQuery(page));
  const [removing, setRemoving] = useState<Backup | null>(null);
  const [restoring, setRestoring] = useState<Backup | null>(null);
  const refresh = () => client.invalidateQueries({ queryKey: toolKeys.all });
  const create = useMutation({ mutationFn: createBackup, onSuccess: () => { void refresh(); showToast('Backup queued.'); }, meta: { errorMessage: 'Could not queue a backup. Refresh the history before trying again.' } });
  const drill = useMutation({ mutationFn: createDrill, onSuccess: () => { void refresh(); showToast('Restore check queued. Your live site is unchanged.'); }, meta: { errorMessage: 'Could not start the restore check.' } });
  const remove = useMutation({ mutationFn: deleteBackup, onSuccess: () => { setRemoving(null); void refresh(); showToast('Backup deleted.'); }, meta: { errorMessage: 'Could not delete the backup.' } });
  const current = status.data;
  return <section className="ops-panel" aria-label="Backups and restore">
    <Toolbar><h2>Backups and restore</h2><span className="pg-grow" /><Button busy={backups.isFetching || status.isFetching} onClick={() => { void backups.refetch(); void status.refetch(); }}>Refresh</Button><Button variant="primary" busy={create.isPending} disabled={!current || !!current.problem || operationActive(current.last_backup) || operationActive(current.restore)} onClick={() => { onPage(1); create.mutate(); }}>Back up now</Button></Toolbar>
    {status.isError ? <LoadError what="backup status" onRetry={() => void status.refetch()} /> : status.isPending ? <p role="status">Loading backup status…</p> : <>
      {status.data.problem && <p className="ops-warning" role="alert">{status.data.problem}</p>}
      <dl className="ops-metrics"><div><dt>Last backup</dt><dd>{status.data.last_backup ? formatDateTime(status.data.last_backup.created_at) : 'No backups yet'}</dd></div><div><dt>Next scheduled</dt><dd>{status.data.next_run_at ? formatDateTime(status.data.next_run_at) : 'Not scheduled'}</dd></div><div><dt>Retention</dt><dd>{status.data.retention_days} days</dd></div><div><dt>Storage used</dt><dd>{formatBytes(status.data.storage.used_bytes)} · {status.data.storage.files} files</dd></div></dl>
      <div className="ops-drill"><div><h3>Restore check</h3><p className="ui-help">Restores a backup into a temporary database and checks files. It does not replace your live site.</p>{status.data.last_drill ? <><p><Badge tone={status.data.last_drill.status === 'failed' || status.data.last_drill.result === 'problems' ? 'warn' : status.data.last_drill.result === 'passed' ? 'ok' : 'default'}>{status.data.last_drill.result || status.data.last_drill.status}</Badge> · {formatDateTime(status.data.last_drill.created_at)}</p><p className="ui-help">{status.data.last_drill.tables_checked} tables and {status.data.last_drill.files_checked} files checked.</p>{operationActive(status.data.last_drill) && <progress max={100} value={status.data.last_drill.progress} aria-label="Restore check progress" />}{status.data.last_drill.error && <p className="ops-error">{status.data.last_drill.error}</p>}{(status.data.last_drill.problems ?? []).length > 0 && <ul>{status.data.last_drill.problems.map((problem, index) => <li key={index}><bdi>{problem.subject}</bdi>: {problem.detail}</li>)}</ul>}</> : <p className="ui-help">No restore check recorded.</p>}</div><Button busy={drill.isPending} disabled={!current?.last_backup?.downloadable || operationActive(current.last_drill) || operationActive(current.restore)} onClick={() => drill.mutate()}>Run a restore check</Button></div>
      {operationActive(status.data.restore) && <p role="status">A site restore is {status.data.restore?.status}. You may need to sign in again when it finishes.</p>}
    </>}
    {backups.isPending ? <p role="status">Loading backups…</p> : backups.isError ? <LoadError what="backups" onRetry={() => void backups.refetch()} /> : backups.data.length === 0 ? <EmptyState title="No backups yet"><p>Create a backup before a major change or import.</p></EmptyState> : <ul className="ops-list">
      {backups.data.slice(0, TOOL_PAGE_SIZE).map((backup) => <li key={backup.id}>
        <div className="ops-copy"><strong><time dateTime={backup.created_at}>{formatDateTime(backup.created_at)}</time></strong><p className="ui-help">{backup.kind === 'pre_restore' ? 'Before restore' : backup.kind === 'scheduled' ? 'Scheduled' : 'Manual'} · {formatBytes(backup.size_bytes)} · Schema {backup.schema_version}</p>{backup.expires_at && <p className="ui-help">Kept until {formatDateTime(backup.expires_at)}</p>}{backup.error && <p className="ops-error">{backup.error}</p>}</div>
        <div className="ops-result"><Badge tone={backup.status === 'succeeded' ? 'ok' : backup.status === 'failed' ? 'err' : 'default'}>{backup.status === 'succeeded' ? 'Complete' : backup.status}</Badge>{operationActive(backup) && <progress value={backup.progress} max={100} aria-label="Backup progress" />}</div>
        <div className="ops-actions">{backup.downloadable && <><DownloadLink href={`/api/v1/admin/backups/${backup.id}/download`} /><Button size="sm" onClick={() => setRestoring(backup)}>Restore…</Button></>}<Button size="sm" variant="ghost" disabled={operationActive(backup)} onClick={() => setRemoving(backup)}>Delete…</Button></div>
      </li>)}
    </ul>}
    <PrevNext label={`Page ${page}`} busy={backups.isFetching} prevDisabled={page === 1} nextDisabled={(backups.data?.length ?? 0) <= TOOL_PAGE_SIZE} onPrev={() => onPage(page - 1)} onNext={() => onPage(page + 1)} />
    <Dialog open={!!removing} onOpenChange={(open) => { if (!open && !remove.isPending) setRemoving(null); }} role="alertdialog" title="Delete this backup?" description="The backup file will be permanently removed. Your current site is unchanged, but you cannot restore from this copy afterward." footer={<><Button busy={remove.isPending} onClick={() => setRemoving(null)}>Cancel</Button><Button variant="danger" busy={remove.isPending} disabled={!removing} onClick={() => { if (removing) remove.mutate(removing.id); }}>{remove.isPending ? 'Deleting…' : 'Delete backup'}</Button></>}>{removing && <p className="ops-confirm">Backup from {formatDateTime(removing.created_at)}.</p>}</Dialog>
    {restoring && <RestoreDialog backup={restoring} onClose={() => setRestoring(null)} onRestored={() => { setRestoring(null); void refresh(); }} />}
  </section>;
}

function RestoreDialog({ backup, onClose, onRestored }: { backup: Backup; onClose: () => void; onRestored: () => void }) {
  const preview = useQuery(restorePreviewQuery(backup.id));
  const [confirm, setConfirm] = useState('');
  const restore = useMutation({ mutationFn: () => restoreBackup(backup.id, confirm), onSuccess: () => { onRestored(); showToast('Restore queued. You may need to sign in again after it finishes.'); }, meta: { errorMessage: 'Could not start the restore. Refresh its status before trying again.' } });
  return <Dialog open onOpenChange={(open) => { if (!open && !restore.isPending) onClose(); }} role="alertdialog" title="Restore this backup?" description="This replaces the current database and media with the selected backup. Changes made since that backup can be lost." footer={<><Button busy={restore.isPending} onClick={onClose}>Cancel</Button><Button variant="danger" busy={restore.isPending} disabled={!preview.data?.can_restore || confirm !== preview.data.confirm_phrase} onClick={() => restore.mutate()}>{restore.isPending ? 'Starting restore…' : 'Restore site'}</Button></>}>
    {preview.isPending ? <p role="status">Checking restore impact…</p> : preview.isError ? <LoadError what="the restore preview" onRetry={() => void preview.refetch()} /> : <div className="ops-restore">
      <p>Backup from <strong>{formatDateTime(preview.data.backup.created_at)}</strong>.</p>
      <dl className="ops-metrics"><div><dt>Entries created since</dt><dd>{preview.data.impact.entries_created}</dd></div><div><dt>Entries updated since</dt><dd>{preview.data.impact.entries_updated}</dd></div><div><dt>Entries published since</dt><dd>{preview.data.impact.entries_published}</dd></div><div><dt>Media uploaded since</dt><dd>{preview.data.impact.media_uploaded}</dd></div></dl>
      {preview.data.problems.length > 0 && <ul className="ops-error">{preview.data.problems.map((problem, index) => <li key={index}>{problem}</li>)}</ul>}
      <ol>{preview.data.steps.map((step, index) => <li key={index}>{step}</li>)}</ol>
      {preview.data.can_restore && <Field label={`Type ${preview.data.confirm_phrase} to confirm`}><Input autoComplete="off" value={confirm} disabled={restore.isPending} onChange={(event) => setConfirm(event.target.value)} /></Field>}
    </div>}
  </Dialog>;
}

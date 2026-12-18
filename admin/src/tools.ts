import { queryOptions } from '@tanstack/react-query';
import type { components } from '../../web/src/lib/api/admin-schema';
import { api } from './api';
import { can, type HasCapabilities } from './capabilities';

export type Backup = components['schemas']['Backup'];
export type BackupStatus = components['schemas']['BackupStatus'];
export type RestorePreview = components['schemas']['RestorePreview'];
export type RestoreRun = components['schemas']['RestoreRun'];
export type ExportInput = components['schemas']['ExportInput'];
export type ExportRun = components['schemas']['ExportRun'];
export type ImportRun = components['schemas']['ImportRun'];
export const TOOL_PAGE_SIZE = 20;

// Each panel shows only with the capability its API routes require.
const TOOL_SECTIONS = [
  { value: 'backups', label: 'Backups and restore', capability: 'backups:manage' },
  { value: 'exports', label: 'Export', capability: 'exports:manage' },
  { value: 'wordpress', label: 'WordPress import', capability: 'imports:manage' },
  { value: 'webhooks', label: 'Webhooks', capability: 'webhooks:manage' },
] as const;
export type ToolView = (typeof TOOL_SECTIONS)[number]['value'];

export function toolSections(who: HasCapabilities) {
  return TOOL_SECTIONS.filter((section) => can(who, section.capability));
}
export const toolKeys = { all: ['tools'] as const };
export const operationActive = (run: { status: string } | null | undefined) => run?.status === 'queued' || run?.status === 'running';
export const backupsQuery = (page: number) => queryOptions({
  queryKey: [...toolKeys.all, 'backups', page],
  queryFn: async ({ signal }) => (await api<{ data: Backup[] }>(`/backups?limit=${TOOL_PAGE_SIZE + 1}&offset=${(page - 1) * TOOL_PAGE_SIZE}`, { signal })).data,
  refetchInterval: (query) => query.state.data?.some(operationActive) ? 2_000 : false,
});
export const backupStatusQuery = queryOptions({
  queryKey: [...toolKeys.all, 'backup-status'],
  queryFn: async ({ signal }) => (await api<{ data: BackupStatus }>('/backups/status', { signal })).data,
  refetchInterval: (query) => {
    const data = query.state.data;
    return data && [data.last_backup, data.last_drill, data.restore].some(operationActive) ? 2_000 : false;
  },
});
export const exportsQuery = (page: number) => queryOptions({
  queryKey: [...toolKeys.all, 'exports', page],
  queryFn: async ({ signal }) => (await api<{ data: ExportRun[] }>(`/exports?limit=${TOOL_PAGE_SIZE + 1}&offset=${(page - 1) * TOOL_PAGE_SIZE}`, { signal })).data,
  refetchInterval: (query) => query.state.data?.some(operationActive) ? 2_000 : false,
});
export const importRunQuery = (id: string) => queryOptions({
  queryKey: [...toolKeys.all, 'import', id],
  queryFn: async ({ signal }) => (await api<{ data: ImportRun }>(`/imports/wordpress/runs/${id}`, { signal })).data,
  refetchInterval: (query) => operationActive(query.state.data) ? 2_000 : false,
});
export const restorePreviewQuery = (id: string) => queryOptions({
  queryKey: [...toolKeys.all, 'restore-preview', id],
  queryFn: async ({ signal }) => (await api<{ data: RestorePreview }>(`/backups/${id}/restore-preview`, { signal })).data,
  retry: false,
});
export const createBackup = async () => (await api<{ data: Backup }>('/backups', { method: 'POST' })).data;
export const deleteBackup = (id: string) => api<void>(`/backups/${id}`, { method: 'DELETE' });
export const createDrill = async () => (await api<{ data: RestoreRun }>('/backups/drills', { method: 'POST' })).data;
export const restoreBackup = async (id: string, confirm: string) => (await api<{ data: RestoreRun }>(`/backups/${id}/restore`, { method: 'POST', body: JSON.stringify({ confirm }) })).data;
export const createExport = async (input: ExportInput, requestKey: string) => (await api<{ data: ExportRun }>('/exports', { method: 'POST', headers: { 'Idempotency-Key': requestKey }, body: JSON.stringify(input) })).data;
export async function scanWordPress(file: File, requestKey: string): Promise<ImportRun> {
  const body = new FormData(); body.set('file', file);
  return (await api<{ data: ImportRun }>('/imports/wordpress/wxr', { method: 'POST', headers: { 'Idempotency-Key': requestKey }, body })).data;
}
export const startWordPressImport = async (id: string) => (await api<{ data: ImportRun }>(`/imports/wordpress/runs/${id}/import`, { method: 'POST' })).data;
export const retryWordPressImport = async (id: string) => (await api<{ data: ImportRun }>(`/imports/wordpress/runs/${id}/retry`, { method: 'POST' })).data;

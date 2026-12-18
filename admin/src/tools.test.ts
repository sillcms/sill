import { holder } from './test-capabilities';
import { afterEach, expect, test } from 'bun:test';
import { createExport, restoreBackup, scanWordPress, startWordPressImport, toolSections } from './tools';

const realFetch = globalThis.fetch;
afterEach(() => { globalThis.fetch = realFetch; });
function capture() {
  const calls: Array<{ url: string; init: RequestInit | undefined }> = [];
  globalThis.fetch = Object.assign(async (input: RequestInfo | URL, init?: RequestInit) => {
    calls.push({ url: String(input), init });
    return Response.json({ data: {} });
  }, { preconnect: realFetch.preconnect });
  return calls;
}

test('exports send explicit filters and an idempotency key through the authenticated API', async () => {
  const calls = capture();
  await createExport({ format: 'json', types: ['page'], langs: ['en'], include_drafts: false, include_media: true }, 'export-ui-check');
  expect(calls).toHaveLength(1);
  expect(calls[0]?.url).toBe('/api/v1/admin/exports');
  expect(calls[0]?.init).toMatchObject({ method: 'POST', credentials: 'same-origin', headers: { 'Idempotency-Key': 'export-ui-check', 'X-CMS-CSRF': '1' }, body: JSON.stringify({ format: 'json', types: ['page'], langs: ['en'], include_drafts: false, include_media: true }) });
});

test('WXR scanning uses multipart without a hardcoded boundary and does not start an import', async () => {
  const calls = capture();
  await scanWordPress(new File(['<rss/>'], 'content.xml', { type: 'application/xml' }), 'scan-ui-check');
  expect(calls).toHaveLength(1);
  expect(calls[0]?.url).toBe('/api/v1/admin/imports/wordpress/wxr');
  expect(calls[0]?.init?.body).toBeInstanceOf(FormData);
  const headers = new Headers(calls[0]?.init?.headers);
  expect(headers.get('Content-Type')).toBeNull();
  expect(headers.get('X-CMS-CSRF')).toBe('1');
  expect(headers.get('Idempotency-Key')).toBe('scan-ui-check');
});

test('importing requires a separate request for the scanned run', async () => {
  const calls = capture();
  await startWordPressImport('00000000-0000-4000-8000-000000000001');
  expect(calls[0]?.url).toBe('/api/v1/admin/imports/wordpress/runs/00000000-0000-4000-8000-000000000001/import');
  expect(calls[0]?.init?.method).toBe('POST');
});

test('restore sends the confirmation phrase and never bypasses compatibility checks', async () => {
  const calls = capture();
  await restoreBackup('00000000-0000-4000-8000-000000000002', 'RESTORE SITE');
  expect(calls).toHaveLength(1);
  expect(calls[0]?.init?.body).toBe(JSON.stringify({ confirm: 'RESTORE SITE' }));
  expect(calls[0]?.url).toBe('/api/v1/admin/backups/00000000-0000-4000-8000-000000000002/restore');
});

test('each tools panel follows its own capability', () => {
  expect(toolSections(holder('editor'))).toEqual([]);
  expect(toolSections(holder('administrator')).map((section) => section.value)).toEqual(['backups', 'exports', 'wordpress', 'webhooks']);
});

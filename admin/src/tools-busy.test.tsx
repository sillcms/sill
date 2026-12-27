/// <reference types="bun" />
import './test-dom';
import { afterEach, expect, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { BackupsPanel } from './tools-backups';
import { WordPressPanel } from './tools-wordpress';

const realFetch = globalThis.fetch;
afterEach(() => {
  globalThis.fetch = realFetch;
  document.body.innerHTML = '';
});

const stamp = '2026-01-01T00:00:00Z';
const backup = { id: 'b1', kind: 'manual', status: 'succeeded', created_at: stamp, size_bytes: 1, schema_version: 1, downloadable: false, progress: 100 };
const run = { id: 'r1', mode: 'scan', status: 'scanned', filename: 'export.xml', size_bytes: 1, created_at: stamp };

// Reads answer; a write never does, so its button stays busy.
function fakeApi() {
  const writes: string[] = [];
  const fetch = async (input: RequestInfo | URL, init?: RequestInit) => {
    const path = new URL(String(input), 'http://localhost').pathname.replace('/api/v1/admin', '');
    const method = init?.method ?? 'GET';
    if (method !== 'GET') {
      writes.push(`${method} ${path}`);
      return new Promise<Response>(() => {});
    }
    if (path === '/backups/status') return Response.json({ data: { retention_days: 7, storage: { used_bytes: 0, files: 0 } } });
    if (path === '/backups') return Response.json({ data: [backup] });
    return Response.json({ data: run });
  };
  globalThis.fetch = Object.assign(fetch, { preconnect: realFetch.preconnect });
  return writes;
}

async function mount(node: React.ReactNode) {
  const host = document.createElement('main');
  document.body.append(host);
  const root = createRoot(host);
  await act(async () => root.render(<QueryClientProvider client={new QueryClient()}>{node}</QueryClientProvider>));
}
const find = (name: string) => [...document.querySelectorAll('button')].find((b) => b.textContent === name);
async function ready(name: string): Promise<HTMLButtonElement> {
  for (let i = 0; i < 100; i++) {
    const found = find(name);
    if (found && !found.disabled) return found;
    await act(async () => new Promise((resolve) => setTimeout(resolve, 10)));
  }
  throw new Error(`no enabled button called ${name}: ${document.body.textContent}`);
}
async function press(el: HTMLButtonElement) {
  await act(async () => {
    el.focus();
    el.click();
  });
  await act(async () => new Promise((resolve) => setTimeout(resolve, 10)));
}
function keptFocus(el: HTMLButtonElement) {
  expect(el.disabled).toBe(false);
  expect(el.getAttribute('aria-busy')).toBe('true');
}

test('Back up now keeps the focus while the backup is queued', async () => {
  const writes = fakeApi();
  await mount(<BackupsPanel page={1} onPage={() => {}} />);
  const el = await ready('Back up now');
  await press(el);
  keptFocus(el);
  await press(el);
  expect(writes).toEqual(['POST /backups']);
});

test('the backup deletion confirmation keeps the focus while it deletes', async () => {
  const writes = fakeApi();
  await mount(<BackupsPanel page={1} onPage={() => {}} />);
  await press(await ready('Delete…'));
  const el = await ready('Delete backup');
  await press(el);
  keptFocus(el);
  await press(el);
  expect(writes).toEqual(['DELETE /backups/b1']);
});

test('the WordPress import confirmation keeps the focus while it starts', async () => {
  const writes = fakeApi();
  await mount(<WordPressPanel runId="r1" onRun={() => {}} />);
  await press(await ready('Review and import…'));
  const el = await ready('Import content');
  await press(el);
  keptFocus(el);
  await press(el);
  expect(writes).toEqual(['POST /imports/wordpress/runs/r1/import']);
});

test('a backup downloads only once this session may do it', async () => {
  let refused = true;
  const asked: string[] = [];
  const went: string[] = [];
  const fetch = async (input: RequestInfo | URL) => {
    const path = new URL(String(input), 'http://localhost').pathname.replace('/api/v1/admin', '');
    if (path === '/backups/status') return Response.json({ data: { retention_days: 7, storage: { used_bytes: 0, files: 0 } } });
    if (path === '/backups') return Response.json({ data: [{ ...backup, downloadable: true }] });
    asked.push(path);
    return refused ? Response.json({ detail: 'second step proof is required', code: 'second_step_required' }, { status: 403 }) : new Response(null, { status: 204 });
  };
  globalThis.fetch = Object.assign(fetch, { preconnect: realFetch.preconnect });
  const realAssign = window.location.assign;
  Object.defineProperty(window.location, 'assign', { configurable: true, value: (to: string) => went.push(to) });
  try {
    await mount(<BackupsPanel page={1} onPage={() => {}} />);
    await ready('Delete…');
    const link = document.querySelector<HTMLAnchorElement>('a[download]');
    if (!link) throw new Error('no download link');
    const follow = async () => { await act(async () => link.click()); await act(async () => new Promise((resolve) => setTimeout(resolve, 20))); };
    await follow();
    expect(went).toEqual([]);
    refused = false;
    await follow();
    expect(went).toEqual(['/api/v1/admin/backups/b1/download']);
    expect(asked).toEqual(['/session/proof', '/session/proof']);
  } finally {
    Object.defineProperty(window.location, 'assign', { configurable: true, value: realAssign });
  }
});

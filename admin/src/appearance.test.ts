import { afterEach, expect, test } from 'bun:test';
import { ApiError } from './api';
import { applyTheme, updateTheme } from './appearance';

const realFetch = globalThis.fetch;
afterEach(() => {
  globalThis.fetch = realFetch;
});

test('appearance applies explicit themes and removes the override for system', () => {
  const root: Pick<HTMLElement, 'dataset'> = { dataset: {} };
  applyTheme('dark', root);
  expect(root.dataset.theme).toBe('dark');
  applyTheme('light', root);
  expect(root.dataset.theme).toBe('light');
  applyTheme('system', root);
  expect(root.dataset.theme).toBeUndefined();
});

test('saving appearance patches only theme through the existing session endpoint', async () => {
  const calls: { url: string; init?: RequestInit | undefined }[] = [];
  globalThis.fetch = Object.assign(async (input: RequestInfo | URL, init?: RequestInit) => {
    calls.push({ url: String(input), init });
    return Response.json({ data: { theme: 'dark' } });
  }, { preconnect: realFetch.preconnect });
  const result = await updateTheme('dark');
  expect(result.theme).toBe('dark');
  expect(calls).toHaveLength(1);
  expect(calls[0]?.url).toBe('/api/v1/admin/session');
  expect(calls[0]?.init?.method).toBe('PATCH');
  expect(calls[0]?.init?.body).toBe(JSON.stringify({ theme: 'dark' }));
  expect(calls[0]?.init?.headers).toMatchObject({ 'X-CMS-CSRF': '1' });
});

test('a rejected appearance update is not reported as saved', async () => {
  globalThis.fetch = Object.assign(async () => Response.json({ detail: 'Could not save appearance.' }, { status: 500 }), {
    preconnect: realFetch.preconnect,
  });
  await expect(updateTheme('light')).rejects.toBeInstanceOf(ApiError);
});

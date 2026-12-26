import { holder } from '../test-capabilities';
import { afterEach, expect, test } from 'bun:test';
import { QueryClient } from '@tanstack/react-query';
import { navGroups } from '../nav';
import { EVENT_MODEL } from '../test-content-model';
import { type ShellSearch, searchItems, searchKeys, shellSearchQuery } from './search';

const data: ShellSearch = {
  lang: 'he',
  entries: [{ id: 'entry/one', type: 'post', lang: 'he', title: 'תפריט חורף', slug: 'winter', status: 'draft', updated_at: '2026-12-15T10:00:00Z' }],
  media: [{ id: 'file/one', filename: 'winter.webp', mime: 'image/webp', size: 12, width: 10, height: 10, alt: '', sha256: '', uploaded_by: null, created_at: '2026-12-15T10:00:00Z', url: '/media/winter.webp', caption: '', folder_id: null, focal_x: null, focal_y: null }],
  settings: [{ key: 'timezone', label: 'Time zone' }],
};
const originalFetch = globalThis.fetch;
afterEach(() => { globalThis.fetch = originalFetch; });

test('search results preserve entry language, group order and safe destinations', () => {
  const items = searchItems(data, [], 'winter');
  expect(items.map((item) => item.group)).toEqual(['Entries', 'Media', 'Settings']);
  expect(items[0]).toMatchObject({ label: 'תפריט חורף', lang: 'he', status: 'draft', href: '/entries/entry%2Fone' });
  expect(items[1]?.href).toBe('/media?file=file%2Fone');
  expect(items[2]?.href).toBe('/settings');
});

test('an entry is named by its type, declared ones included', () => {
  const hit = (type: string) => ({ id: type, type, lang: 'en', title: 'Winter', slug: 'winter', status: 'draft' as const, updated_at: '2026-12-15T10:00:00Z' });
  const found = searchItems({ ...data, entries: [hit('post'), hit('page'), hit('event')], media: [], settings: [] }, [], 'winter', EVENT_MODEL);
  expect(found.map((item) => item.detail)).toEqual(['Post · /winter', 'Page · /winter', 'Event · /winter']);
});

test('navigation results reuse role permissions and preserve page/post filters', () => {
  const admin = navGroups(holder('administrator'), undefined);
  expect(searchItems(undefined, admin, '  POSTS ').map((item) => item.href)).toEqual(['/entries?type=post']);
  expect(searchItems(undefined, admin, 'pages').map((item) => item.href)).toEqual(['/entries?type=page']);
  expect(searchItems(undefined, navGroups(holder('author'), undefined), 'users')).toEqual([]);
  expect(searchItems(undefined, admin, 'users').map((item) => item.href)).toEqual(['/users']);
  expect(searchItems(undefined, admin, 'audit').map((item) => item.href)).toEqual(['/settings/audit-log']);
  expect(searchItems(undefined, navGroups(holder('editor'), undefined), 'audit')).toEqual([]);
});

test('settings navigation includes new sections only for permitted roles and avoids duplicate language links', () => {
  const admin = navGroups(holder('administrator'), undefined);
  expect(searchItems(undefined, admin, 'editorial').map((item) => item.href)).toEqual(['/settings/editorial']);
  expect(searchItems(undefined, admin, 'seo defaults').map((item) => item.href)).toEqual(['/settings/seo']);
  expect(searchItems(undefined, admin, '').filter((item) => item.href === '/settings/languages')).toHaveLength(1);
  expect(searchItems(undefined, navGroups(holder('editor'), undefined), 'editorial')).toEqual([]);
  const hits = searchItems({ ...data, entries: [], media: [], settings: [{ key: 'robots_txt', label: 'robots.txt' }] }, [], 'robots');
  expect(hits.map((item) => item.href)).toEqual(['/settings/seo']);
});

test('a blank query offers permitted navigation without fabricated API results', () => {
  const groups = navGroups(holder('author'), undefined);
  expect(searchItems(undefined, groups, '').every((item) => item.group === 'Navigation')).toBe(true);
  expect(searchItems(undefined, groups, 'no such section')).toEqual([]);
  expect(searchKeys.results('winter', 'he')).not.toEqual(searchKeys.results('winter', 'en'));
});

test('search uses the shared API client and encodes query and language separately', async () => {
  const calls: { url: string; init?: RequestInit | undefined }[] = [];
  globalThis.fetch = Object.assign(async (input: RequestInfo | URL, init?: RequestInit) => {
    calls.push({ url: String(input), init });
    return Response.json({ data });
  }, { preconnect: originalFetch.preconnect });
  const client = new QueryClient();
  await client.fetchQuery(shellSearchQuery('winter & tea', 'he'));
  const url = new URL(calls[0]?.url ?? '', 'http://admin.test');
  expect(url.pathname).toBe('/api/v1/admin/search');
  expect(url.searchParams.get('q')).toBe('winter & tea');
  expect(url.searchParams.get('lang')).toBe('he');
  expect(url.searchParams.get('limit')).toBe('6');
  expect(calls[0]?.init?.signal).toBeInstanceOf(AbortSignal);
  expect(calls[0]?.init?.headers).toMatchObject({ 'X-CMS-CSRF': '1' });
  client.clear();
});

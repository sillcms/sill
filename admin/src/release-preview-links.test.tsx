/// <reference types="bun" />
import { capabilitiesFor, editsOwnPublished } from './test-capabilities';
import './test-dom';
import { afterEach, expect, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { type Profile, sessionQuery } from './api';
import type { PreviewLink } from './preview';
import { ReleasePreviewLinksDialog } from './release-ui';
import type { Release } from './releases';

const realFetch = globalThis.fetch;
let unmount = () => {};
afterEach(() => {
  unmount();
  globalThis.fetch = realFetch;
});

const profile = (role: Profile['role'], capabilities = capabilitiesFor(role)): Profile => ({
  id: 'me', email: 'a@example.com', name: 'Me', role, created_at: '2026-01-01T00:00:00Z', updated_at: '2026-01-01T00:00:00Z',
  display_name: '', time_zone: '', theme: 'system', avatar_media_id: null, avatar_url: null, email_managed_by: null,
  password_change_due: false, password_age_days: null, can_publish: true, capabilities, edits_own_published: editsOwnPublished(role),
});
const release: Release = {
  id: 'r1', name: 'Spring', owner_id: 'someone', status: 'open', entry_count: 1, ready_count: 1,
  created_at: '2026-12-01T00:00:00Z', updated_at: '2026-12-01T00:00:00Z',
};
const link = (id: string, status: PreviewLink['status']): PreviewLink => ({
  id, entry_id: null, release_id: 'r1', created_by: 'me', created_at: '2026-12-01T00:00:00Z', expires_at: '2026-12-08T00:00:00Z',
  open_count: 2, last_opened_at: null, revoked_at: null, status,
});

const button = (name: string) => [...document.querySelectorAll('button')].find((b) => b.textContent === name);
const press = (name: string) => act(async () => button(name)?.click());

async function show(me: Profile, links: PreviewLink[]) {
  const calls: string[] = [];
  let current = links;
  globalThis.fetch = Object.assign(
    async (input: string | URL | Request, init?: RequestInit) => {
      const url = String(input instanceof Request ? input.url : input);
      calls.push(`${init?.method ?? 'GET'} ${url}`);
      if (init?.method === 'DELETE') current = current.map((l) => (url.endsWith(l.id) ? { ...l, status: 'revoked' } : l));
      const paging = new URL(url, 'https://admin.test').searchParams;
      const offset = Number(paging.get('offset') ?? 0);
      const limit = Number(paging.get('limit') ?? current.length);
      // A link created while the first page was open shifts the next page back
      // one row, so the first row repeats.
      const from = offset > 0 ? offset - 1 : offset;
      return Response.json({ data: init?.method === 'DELETE' ? current[0] : current.slice(from, from + limit) });
    },
    { preconnect: realFetch.preconnect },
  );
  const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Number.POSITIVE_INFINITY } } });
  client.setQueryData(sessionQuery.queryKey, me);
  const host = document.body.appendChild(document.createElement('div'));
  const root = createRoot(host);
  unmount = () => {
    act(() => root.unmount());
    host.remove();
  };
  await act(async () => root.render(<QueryClientProvider client={client}><ReleasePreviewLinksDialog release={release} onClose={() => {}} /></QueryClientProvider>));
  await until(() => !document.querySelector('.pg-skel'));
  return calls;
}

async function until(done: () => boolean) {
  for (let i = 0; i < 100 && !done(); i++) await act(async () => new Promise((resolve) => setTimeout(resolve, 10)));
  expect(done()).toBe(true);
}

test('a link row and its confirmation name the link by its stable id', async () => {
  await show(profile('editor'), [link('l1', 'active')]);
  expect(document.querySelector('.plink-row')?.textContent).toContain('l1');
  await press('Turn off…');
  expect(document.querySelector('[role="alertdialog"]')?.textContent).toContain('l1');
});

test('a full first page offers the next page, whose links can be turned off', async () => {
  const many = Array.from({ length: 101 }, (_, i) => link(`l${i + 1}`, 'active'));
  const calls = await show(profile('editor'), many);
  expect(document.querySelectorAll('.plink-row')).toHaveLength(100);
  expect(document.body.textContent).not.toContain('l101');
  expect(button('Show more')).toBeDefined();
  await press('Show more');
  await until(() => document.body.textContent?.includes('l101') ?? false);
  expect(calls).toContain('GET /api/v1/admin/releases/r1/preview-links?limit=100&offset=100');
  expect(document.querySelectorAll('.plink-row')).toHaveLength(101);
  const ids = [...document.querySelectorAll('.plink-row .pg-mono')].map((el) => el.textContent);
  expect(new Set(ids).size).toBe(ids.length);
  const row = [...document.querySelectorAll('.plink-row')].find((r) => r.textContent?.includes('l101'));
  expect(row?.textContent).toContain('l101');
  await act(async () => row?.querySelector('button')?.click());
  await press('Turn off');
  await until(() => calls.includes('DELETE /api/v1/admin/releases/r1/preview-links/l101'));
});

test('a link turned off between two page loads shows as off', async () => {
  const many = Array.from({ length: 101 }, (_, i) => link(`l${i + 1}`, 'active'));
  await show(profile('editor'), many);
  // Another editor turns off the link that the next page repeats.
  many[99] = link('l100', 'revoked');
  await press('Show more');
  await until(() => document.body.textContent?.includes('l101') ?? false);
  const rows = [...document.querySelectorAll('.plink-row')];
  expect(rows[99]?.textContent).toContain('l100');
  expect(rows[99]?.textContent).toContain('Off');
});

test('turning a release link off asks first, then shows it off', async () => {
  const calls = await show(profile('editor'), [link('l1', 'active')]);
  expect(document.body.textContent).not.toContain('Only links you made');
  await press('Turn off…');
  expect(calls.some((c) => c.startsWith('DELETE'))).toBe(false);
  await press('Turn off');
  await until(() => !button('Turn off…'));
  expect(calls).toContain('DELETE /api/v1/admin/releases/r1/preview-links/l1');
  expect(document.querySelector('.plink-row')?.textContent).toContain('Off');
});

test('an author is told the list holds only their links, and a link that stopped working names every reason and which of them can be undone', async () => {
  await show(profile('author'), [link('l1', 'suspended'), link('l2', 'expired')]);
  expect(document.body.textContent).toContain('Only links you made are listed.');
  const text = document.querySelector('.plink-row')?.textContent;
  expect(text).toContain('Not working');
  expect(text).toContain('can no longer share any entry in this release, or the API token or app that made it lost its access.');
  expect(text).toContain('It opens again if the person gets that right back.');
  // Nothing done for the person brings a token or an app back.
  expect(text).toContain('A token or app that stopped working does not come back: make a new link.');
  expect(text).not.toContain('Ended');
  expect([...document.querySelectorAll('button')].filter((b) => b.textContent === 'Turn off…')).toHaveLength(1);
});

test('without entries:edit_own there is nothing to turn off with', async () => {
  await show(profile('author', ['entries:read']), [link('l1', 'active')]);
  expect(document.querySelectorAll('.plink-row')).toHaveLength(1);
  expect(button('Turn off…')).toBeUndefined();
});

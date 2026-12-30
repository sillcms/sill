/// <reference types="bun" />
import './test-dom';
import { afterEach, beforeEach, expect, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRouter, RouterProvider } from '@tanstack/react-router';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { ACTION_WORDS, actionWords, KIND_WORDS } from './audit-actions';
import { auditLogParams, type AuditLogRow } from './audit-log';
import { loginHistoryParams } from './account-security';
import { type Profile, sessionQuery } from './api';
import { routeTree } from './routeTree.gen';
import { profileFor } from './test-capabilities';

class SilentEventSource {
  addEventListener() {}
  close() {}
}
const realEventSource = globalThis.EventSource;
const realFetch = globalThis.fetch;
const realClick = HTMLAnchorElement.prototype.click;
const cleanups: (() => Promise<void>)[] = [];
let asked: Request[] = [];
let saved: string[] = [];

beforeEach(() => {
  asked = [];
  saved = [];
  HTMLAnchorElement.prototype.click = function (this: HTMLAnchorElement) {
    saved.push(this.download);
  };
  Object.assign(globalThis, { EventSource: SilentEventSource });
});
afterEach(async () => {
  for (const c of cleanups.splice(0)) await c();
  globalThis.fetch = realFetch;
  HTMLAnchorElement.prototype.click = realClick;
  Object.assign(globalThis, { EventSource: realEventSource });
  document.body.innerHTML = '';
});

const admin = profileFor('administrator');
const entryId = '6f5f8073-90f4-4c38-a5d6-c5f24dbd3d49';
const personId = '5ab9848d-ff10-4f5f-a40f-cd0c9a1c3684';
// Ids made in the same minute start alike.
const twinId = '5ab9848d-4c8b-7f7e-9c11-7ef35c83f001';
const uniquePersonId = '9f8e7d6c-5b4a-4c3d-8e2f-1a2b3c4d5e6f';
const row: AuditLogRow = {
  id: '04e54a2f-5e42-4039-b244-4dc574b895c6',
  actor: { id: personId, name: 'Ada' },
  impersonator: null,
  impersonated: false,
  token_id: null,
  token_name: '',
  via: 'admin',
  action: 'entries.publish',
  object_kind: 'entry',
  object_id: entryId,
  object_name: 'About',
  changes: 1,
  created_at: '2026-12-01T10:00:00Z',
  updated_at: '2026-12-01T10:00:00Z',
};

const auditPage = (data: AuditLogRow[], nextCursor = '') => Response.json({ data, next_cursor: nextCursor, export_limit: 10_000 });
const peopleAnswer = (people: Array<{ id: string; name: string; email?: string }>) => Response.json({ data: people, total: people.length });
const peoplePage = peopleAnswer([{ id: personId, name: 'Ada' }]);
const settle = () => act(async () => { await new Promise((resolve) => setTimeout(resolve, 60)); });

async function open(path: string, answer: (path: string, method: string, url: URL) => Response | Promise<Response> | undefined, user: Profile = admin) {
  globalThis.fetch = Object.assign(
    async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = new URL(String(input), 'http://admin.test');
      const request = new Request(url, init);
      asked.push(request);
      return await answer(url.pathname.replace('/api/v1/admin', ''), request.method, url) ?? Response.json({ detail: 'not found' }, { status: 404 });
    },
    { preconnect: realFetch.preconnect },
  );
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  queryClient.setQueryData(sessionQuery.queryKey, user);
  const router = createRouter({
    routeTree,
    history: createMemoryHistory({ initialEntries: [path] }),
    context: { queryClient },
    origin: 'http://admin.test',
  });
  const host = document.body.appendChild(document.createElement('div'));
  const root = createRoot(host);
  await act(async () => {
    await router.load();
    root.render(
      <QueryClientProvider client={queryClient}>
        <RouterProvider router={router} />
      </QueryClientProvider>,
    );
  });
  cleanups.push(async () => {
    await act(async () => root.unmount());
    queryClient.clear();
  });
  await settle();
  return { host, router };
}

const button = (name: string) => [...document.querySelectorAll('button')].find((b) => b.textContent === name);
const lastAsked = (path: string) => asked.map((r) => new URL(r.url)).filter((url) => url.pathname === `/api/v1/admin${path}`).at(-1);
const answerRows = (rows: AuditLogRow[], nextCursor = '') => (path: string) => {
  if (path === '/audit-log') return auditPage(rows, nextCursor);
  if (path === '/users') return peoplePage;
  return undefined;
};

const sameNameRows: AuditLogRow[] = [
  row,
  { ...row, id: '4bd58d13-c18e-4c06-90e8-67421dbb3f9d', actor: { id: twinId, name: 'Ada' } },
  { ...row, id: 'a594b157-df38-4fc6-949f-a9a1cbf45ef5', actor: { id: uniquePersonId, name: 'Unique' } },
  { ...row, id: 'c8d1c94e-5c06-4df0-96bb-97309f5f76c7', actor: { id: uniquePersonId, name: 'Unique' } },
];

async function openPicker() {
  const input = document.querySelector<HTMLInputElement>('input[placeholder="Person"]');
  await act(async () => {
    input?.focus();
    input?.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowDown', bubbles: true }));
  });
  await settle();
}

type PickerOption = { label: string; meta: string | null; text: string };

async function pickerOptions(): Promise<PickerOption[]> {
  await openPicker();
  return [...document.querySelectorAll('[role="option"]')].map((option) => ({
    label: option.querySelector('.ui-mi-label')?.textContent ?? '',
    meta: option.querySelector('.ui-mi-meta')?.textContent ?? null,
    text: option.textContent ?? '',
  }));
}

test('days in the filter run from local midnight to the midnight after the last day', () => {
  const query = auditLogParams({ from: '2026-12-01', to: '2026-12-03' });
  expect(query.get('from')).toBe(new Date(2026, 11, 1).toISOString());
  expect(query.get('to')).toBe(new Date(2026, 11, 4).toISOString());
});

test('a day without a midnight does not reach into the next one', () => {
  const zone = process.env.TZ;
  // Clocks go from 00:00 to 01:00 on this day.
  process.env.TZ = 'America/Santiago';
  try {
    const day = { from: '2026-09-06', to: '2026-09-06' };
    for (const query of [auditLogParams(day), loginHistoryParams(day)]) {
      expect(query.get('from')).toBe('2026-09-06T04:00:00.000Z');
      expect(query.get('to')).toBe('2026-09-07T03:00:00.000Z');
    }
  } finally {
    if (zone === undefined) delete process.env.TZ;
    else process.env.TZ = zone;
  }
});

test('the filters in the address make the list request and survive the round trip', async () => {
  const path = `/settings/audit-log?user=${personId}&action=entries.publish&kind=entry&item=about&from=2026-12-01&to=2026-12-03`;
  const { host, router } = await open(path, answerRows([row]));
  expect(Object.fromEntries(lastAsked('/audit-log')?.searchParams ?? [])).toEqual({
    user: personId,
    action: 'entries.publish',
    kind: 'entry',
    item: 'about',
    from: new Date(2026, 11, 1).toISOString(),
    to: new Date(2026, 11, 4).toISOString(),
    limit: '100',
  });
  expect(router.state.location.search).toEqual({
    user: personId,
    action: 'entries.publish',
    kind: 'entry',
    item: 'about',
    from: '2026-12-01',
    to: '2026-12-03',
  });
  expect(host.querySelector<HTMLInputElement>('input[type="search"]')?.defaultValue).toBe('about');
  expect(host.querySelector<HTMLInputElement>('input[type="date"]')?.value).toBe('2026-12-01');
});

test('rows use plain words, link their object, name the writer and the token, and count repeated changes', async () => {
  const rows = [
    row,
    { ...row, id: '4bd58d13-c18e-4c06-90e8-67421dbb3f9d', action: 'entries.save', via: 'mcp' as const, token_id: personId, token_name: 'Writer bot', changes: 3 },
    { ...row, id: 'a594b157-df38-4fc6-949f-a9a1cbf45ef5', action: 'server.new_action', object_name: '' },
  ];
  const { host } = await open('/settings/audit-log', answerRows(rows));
  const text = host.textContent ?? '';
  expect(text).toContain('Published an entry');
  expect(text).toContain('Saved an entry');
  expect(text).toContain('server.new_action');
  expect(text).toContain('Writer bot');
  expect(text).toContain('MCP');
  expect(host.querySelector(`a[href="/entries/${entryId}"]`)?.textContent).toBe('About');
  const cells = [...host.querySelectorAll('tbody tr')].map((tr) => tr.textContent);
  expect(cells[1]).toContain('3');
});

test('a user manager tells same-named people apart by email in rows and the picker', async () => {
  const people = [
    { id: personId, name: 'Ada', email: 'ada-one@example.test' },
    { id: twinId, name: 'Ada', email: 'ada-two@example.test' },
    { id: uniquePersonId, name: 'Unique', email: 'unique@example.test' },
  ];
  const { host } = await open('/settings/audit-log', (path) => {
    if (path === '/audit-log') return auditPage(sameNameRows);
    if (path === '/users') return peopleAnswer(people);
    return undefined;
  });
  const who = [...host.querySelectorAll('tbody tr td:nth-child(2)')].map((cell) => cell.textContent?.trim());
  expect(who[0]).toBe('Ada ada-one@example.test');
  expect(who[1]).toBe('Ada ada-two@example.test');
  expect(who[2]).toBe('Unique');
  expect(who[3]).toBe('Unique');

  const options = await pickerOptions();
  expect(options.map((option) => [option.label, option.meta])).toEqual([
    ['Ada', 'ada-one@example.test'],
    ['Ada', 'ada-two@example.test'],
    ['Unique', null],
  ]);
});

test('the picked person shows the addition only when the name is repeated', async () => {
  const people = [
    { id: personId, name: 'Ada', email: 'ada-one@example.test' },
    { id: twinId, name: 'Ada', email: 'ada-two@example.test' },
    { id: uniquePersonId, name: 'Unique', email: 'unique@example.test' },
  ];
  const answer = (path: string) => {
    if (path === '/audit-log') return auditPage(sameNameRows);
    if (path === '/users') return peopleAnswer(people);
    return undefined;
  };
  const repeatedPick = await open(`/settings/audit-log?user=${personId}`, answer);
  const chip = repeatedPick.host.querySelector('.ui-chip');
  expect(chip?.textContent).toBe('Ada ada-one@example.test');
  expect(chip?.querySelector('.ui-mi-sub')?.textContent).toBe('ada-one@example.test');
  expect(chip?.getAttribute('aria-label')).toBe('Ada ada-one@example.test');
  expect(chip?.querySelector('button')?.getAttribute('aria-label')).toBe('Remove Ada ada-one@example.test');

  const uniquePick = await open(`/settings/audit-log?user=${uniquePersonId}`, answer);
  const plain = uniquePick.host.querySelector('.ui-chip');
  expect(plain?.textContent).toBe('Unique');
  expect(plain?.querySelector('.ui-mi-sub')).toBeNull();
  expect(plain?.getAttribute('aria-label')).toBe('Unique');
  expect(plain?.querySelector('button')?.getAttribute('aria-label')).toBe('Remove Unique');
});

for (const copycatName of ['Ada (ada-one@example.test)', 'Ada ada-one@example.test', 'Ada ADA-ONE@example.test']) test(`the typed name "${copycatName}" reads differently from the real person`, async () => {
  const copycatId = '3f35b7a6-5f0a-4f31-bd01-2e4a6b8c9d0e';
  const copycatRows: AuditLogRow[] = [
    row,
    { ...row, id: '4bd58d13-c18e-4c06-90e8-67421dbb3f9d', actor: { id: twinId, name: 'Ada' } },
    { ...row, id: 'a594b157-df38-4fc6-949f-a9a1cbf45ef5', actor: { id: copycatId, name: copycatName } },
  ];
  const { host } = await open('/settings/audit-log', (path) => {
    if (path === '/audit-log') return auditPage(copycatRows);
    if (path === '/users') return peopleAnswer([
      { id: personId, name: 'Ada', email: 'ada-one@example.test' },
      { id: twinId, name: 'Ada', email: 'ada-two@example.test' },
      { id: copycatId, name: copycatName, email: 'copycat@example.test' },
    ]);
    return undefined;
  });
  const cells = [...host.querySelectorAll('tbody tr td:nth-child(2)')];
  expect(cells[0]?.firstChild?.textContent).toBe('Ada');
  expect(cells[0]?.querySelector('.pg-mut')?.textContent).toBe('ada-one@example.test');
  expect(cells[0]?.textContent).toBe('Ada ada-one@example.test');
  expect(cells[2]?.querySelector('.pg-mut')?.textContent).toBe('copycat@example.test');
  expect(cells[2]?.textContent).toBe(`${copycatName} copycat@example.test`);

  const options = await pickerOptions();
  const real = options.find((option) => option.meta === 'ada-one@example.test');
  expect(real?.label).toBe('Ada');
  const copycat = options.find((option) => option.label === copycatName);
  expect(copycat?.meta).toBe('copycat@example.test');
});

test('a repeated name in the rows gets its email from the people directory', async () => {
  const { host } = await open('/settings/audit-log', (path, _method, url) => {
    if (path === '/audit-log') return auditPage(sameNameRows);
    if (path === '/users' && url.searchParams.get('q') === 'Ada') {
      return peopleAnswer([
        { id: personId, name: 'Ada', email: 'ada-one@example.test' },
        { id: twinId, name: 'Ada', email: 'ada-two@example.test' },
      ]);
    }
    if (path === '/users') return peopleAnswer([]);
    return undefined;
  });
  await settle();
  const who = [...host.querySelectorAll('tbody tr td:nth-child(2)')].map((cell) => cell.textContent?.trim());
  expect(who[0]).toBe('Ada ada-one@example.test');
  expect(who[1]).toBe('Ada ada-two@example.test');
  expect(who[2]).toBe('Unique');
});

test('rows with one name stay apart after one of the two people was renamed', async () => {
  const { host } = await open('/settings/audit-log', (path) => {
    if (path === '/audit-log') return auditPage(sameNameRows);
    if (path === '/users') return peopleAnswer([{ id: personId, name: 'Ada' }, { id: twinId, name: 'Grace' }]);
    return undefined;
  }, { ...admin, capabilities: ['audit:read', 'entries:read'] });
  const who = [...host.querySelectorAll('tbody tr td:nth-child(2)')].map((cell) => cell.textContent?.trim());
  expect(who.slice(0, 2)).toEqual(['Ada 9a1c3684', 'Ada 5c83f001']);
});

test('the email lookup goes on past the first hundred matches until it has everybody', async () => {
  const others = Array.from({ length: 100 }, (_, i) => ({ id: `00000000-0000-4000-8000-${String(i).padStart(12, '0')}`, name: 'Ada', email: `other-${i}@example.test` }));
  const asked: string[] = [];
  const { host } = await open('/settings/audit-log', (path, _method, url) => {
    if (path === '/audit-log') return auditPage(sameNameRows);
    if (path === '/users' && url.searchParams.get('q') === 'Ada') {
      const offset = url.searchParams.get('offset') ?? '0';
      asked.push(offset);
      return peopleAnswer(offset === '0' ? others : [
        { id: personId, name: 'Ada', email: 'ada-one@example.test' },
        { id: twinId, name: 'Ada', email: 'ada-two@example.test' },
      ]);
    }
    if (path === '/users') return peopleAnswer([]);
    return undefined;
  });
  await settle();
  const who = [...host.querySelectorAll('tbody tr td:nth-child(2)')].map((cell) => cell.textContent?.trim());
  expect(who.slice(0, 2)).toEqual(['Ada ada-one@example.test', 'Ada ada-two@example.test']);
  expect(asked).toEqual(['0', '100']);
});

test('a reader without users:manage tells same-named people apart by a short id and sees no email', async () => {
  const scoped = { ...admin, capabilities: ['audit:read', 'entries:read'] };
  const people = [
    // The API leaves the emails out for this reader. The page must not show one either.
    { id: personId, name: 'Ada', email: 'ada-one@example.test' },
    { id: twinId, name: 'Ada', email: 'ada-two@example.test' },
    { id: uniquePersonId, name: 'Unique', email: 'unique@example.test' },
  ];
  const { host } = await open('/settings/audit-log', (path) => {
    if (path === '/audit-log') return auditPage(sameNameRows);
    if (path === '/users') return peopleAnswer(people);
    return undefined;
  }, scoped);
  const who = [...host.querySelectorAll('tbody tr td:nth-child(2)')].map((cell) => cell.textContent?.trim());
  expect(who[0]).toBe('Ada 9a1c3684');
  expect(who[1]).toBe('Ada 5c83f001');
  expect(who[2]).toBe('Unique');
  expect(who[3]).toBe('Unique');

  const options = await pickerOptions();
  expect(options.map((option) => [option.label, option.meta])).toEqual([
    ['Ada', '9a1c3684'],
    ['Ada', '5c83f001'],
    ['Unique', null],
  ]);
  expect(document.body.textContent).not.toContain('ada-one@example.test');
  expect(document.body.textContent).not.toContain('ada-two@example.test');
});

test('delete and bulk rows do not link the object they name', async () => {
  const rows = [
    { ...row, action: 'entries.delete' },
    { ...row, id: '4bd58d13-c18e-4c06-90e8-67421dbb3f9d', action: 'entries.bulk_publish', object_id: '', object_name: '', changes: 8 },
  ];
  const { host } = await open('/settings/audit-log', answerRows(rows));
  expect(host.querySelector(`a[href="/entries/${entryId}"]`)).toBeNull();
  expect(host.textContent).toContain('Deleted an entry');
  expect(host.textContent).toContain('Published entries in bulk');
});

test('discarding a draft keeps the link to its entry', async () => {
  const { host } = await open('/settings/audit-log', answerRows([{ ...row, action: 'entries.draft_delete' }]));
  expect(host.querySelector(`a[href="/entries/${entryId}"]`)?.textContent).toBe('About');
});

test('Load more asks for the cursor and keeps the rows already read', async () => {
  const older = { ...row, id: '4bd58d13-c18e-4c06-90e8-67421dbb3f9d', object_name: 'Older' };
  let calls = 0;
  const { host } = await open('/settings/audit-log', (path) => {
    if (path === '/users') return peoplePage;
    if (path !== '/audit-log') return undefined;
    calls += 1;
    return calls === 1 ? auditPage([row], 'cursor-1') : auditPage([older]);
  });
  expect(host.textContent).toContain('About');
  await act(async () => button('Load more')?.click());
  await settle();
  expect(lastAsked('/audit-log')?.searchParams.get('cursor')).toBe('cursor-1');
  expect(host.textContent).toContain('About');
  expect(host.textContent).toContain('Older');
});

test('the last page offers no more rows', async () => {
  await open('/settings/audit-log', answerRows([row]));
  expect(button('Load more')).toBeUndefined();
});

test('the download is the file the server makes for the same filters', async () => {
  const { host } = await open('/settings/audit-log?action=entries.publish', (path) => {
    if (path === '/audit-log') return auditPage([row]);
    if (path === '/users') return peoplePage;
    if (path === '/audit-log/export') return new Response('time,actor\n', { headers: { 'Content-Disposition': 'attachment; filename="audit-log.csv"' } });
    return undefined;
  });
  expect(host.textContent).toContain('The CSV has the newest 10,000 matching rows at most.');
  await act(async () => button('Download CSV')?.click());
  await settle();
  expect(lastAsked('/audit-log/export')?.search).toBe('?action=entries.publish');
  expect(saved).toEqual(['audit-log.csv']);
});

test('empty, filtered-empty, loading and error states each say what happened', async () => {
  const empty = await open('/settings/audit-log', answerRows([]));
  expect(empty.host.textContent).toContain('Nothing recorded yet.');

  const filtered = await open('/settings/audit-log?item=nothing', answerRows([]));
  expect(filtered.host.textContent).toContain('No rows match these filters.');

  const failing = await open('/settings/audit-log', (path) => {
    if (path === '/audit-log') return Response.json({ detail: 'broken' }, { status: 500 });
    if (path === '/users') return peoplePage;
    return undefined;
  });
  expect(failing.host.textContent).toContain('Could not load the audit log.');

  await open('/settings/audit-log', (path) => {
    if (path === '/users') return peoplePage;
    if (path === '/audit-log') return new Promise<Response>(() => {});
    return undefined;
  });
  expect(document.querySelector('.pg-skel')).not.toBeNull();
});

test('without audit:read the address shows the missing-permission page and asks for no rows', async () => {
  const { host } = await open('/settings/audit-log', answerRows([row]), profileFor('author'));
  expect(host.textContent).toContain('Only administrators can read the audit log.');
  expect(asked.some((request) => new URL(request.url).pathname === '/api/v1/admin/audit-log')).toBe(false);
});

test('an impersonated write names the administrator as the writer and who they were viewing as', async () => {
  const impersonated = {
    ...row,
    impersonated: true,
    impersonator: { id: 'ccf1a1c5-5a6a-42d6-8eb0-f0c72a1bc7ca', name: 'Admin' },
  };
  const { host } = await open('/settings/audit-log', answerRows([impersonated]));
  const who = host.querySelector('tbody tr td:nth-child(2)')?.textContent;
  expect(who).toContain('Admin');
  expect(who).toContain('As Ada');
});

test('an impersonated write still says As somebody after the administrator or the viewed person is gone', async () => {
  const goneAdmin = { ...row, impersonated: true, impersonator: null };
  const goneTarget = { ...row, id: '4bd58d13-c18e-4c06-90e8-67421dbb3f9d', actor: null, impersonated: true, impersonator: { id: personId, name: 'Admin' } };
  const { host } = await open('/settings/audit-log', answerRows([goneAdmin, goneTarget]));
  const cells = [...host.querySelectorAll('tbody tr td:nth-child(2)')].map((td) => td.textContent);
  expect(cells[0]).toContain('Deleted user');
  expect(cells[0]).toContain('As Ada');
  expect(cells[1]).toContain('Admin');
  expect(cells[1]).toContain('As somebody');
});

test('a reader who may list people through entries:read gets the person picker', async () => {
  const scoped = { ...admin, capabilities: ['audit:read', 'entries:read'] };
  const { host } = await open('/settings/audit-log', answerRows([row]), scoped);
  expect(host.querySelector('input[placeholder="Person"]')).not.toBeNull();
});

test('a reader who may see no names gets Hidden and no person picker', async () => {
  const scoped = { ...admin, capabilities: ['audit:read'] };
  const { host } = await open('/settings/audit-log', answerRows([{ ...row, actor: null, object_name: '' }]), scoped);
  expect(host.textContent).toContain('Hidden');
  expect(host.querySelector('input[placeholder="Person"]')).toBeNull();
});

test('every action in the admin route table and the MCP table has plain words', async () => {
  const routeText = await Bun.file(new URL('../../api/internal/httpapi/audit_routes.go', import.meta.url)).text();
  const mcpText = await Bun.file(new URL('../../api/internal/mcpserver/tools.go', import.meta.url)).text();
  const names = (text: string, pattern: RegExp) => [...text.matchAll(pattern)].flatMap((match) => match[1] ?? []);
  const routeActions = [...names(routeText, /\baudited(?:Param)?\("([^"]+)"/g), ...names(routeText, /action:\s*"([^"]+)"/g)];
  const mcpStart = mcpText.indexOf('var mcpAuditActions');
  const mcpEnd = mcpText.indexOf('\n}', mcpStart);
  const mcpActions = names(mcpText.slice(mcpStart, mcpEnd), /action:\s*"([^"]+)"/g);
  // Both tables were read, so a renamed one can't pass as an empty list.
  expect(routeActions).toContain('users.role');
  expect(mcpActions).toContain('entries.create');
  expect([...routeActions, ...mcpActions].filter((action) => !ACTION_WORDS[action])).toEqual([]);
});

test('actions recorded dynamically have words, and an unknown action stays raw', () => {
  for (const action of ['entries.private', 'entries.trash', 'entries.bulk_publish', 'entries.bulk_add_tag', 'views.rename', 'views.overwrite', 'tokens.oauth_grant_create']) {
    expect(ACTION_WORDS[action], action).toBeTruthy();
  }
  expect(KIND_WORDS.site_zip).toBe('Site files');
  expect(actionWords('server.new_action')).toBe('server.new_action');
});

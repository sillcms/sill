/// <reference types="bun" />
import './test-dom';
import { afterEach, expect, test } from 'bun:test';
import { QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRouter, RouterProvider } from '@tanstack/react-router';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { sessionQuery } from './api';
import { isAddress, type NetworkAccess, type NetworkAccessAttempt, networkAccessKeys, type NetworkAccessNetwork } from './network-access';
import { networkBlock } from './network-block';
import { createQueryClient } from './query-client';
import { routeTree } from './routeTree.gen';
import { pageOwner } from './session-expiry';
import { profileFor } from './test-capabilities';

class SilentEventSource {
  addEventListener() {}
  close() {}
}
Object.assign(globalThis, { EventSource: SilentEventSource });

const realFetch = globalThis.fetch;
const cleanups: (() => Promise<void>)[] = [];
afterEach(async () => {
  for (const cleanup of cleanups.splice(0)) await cleanup();
  networkBlock.clear();
  globalThis.fetch = realFetch;
  document.body.innerHTML = '';
});

const NONE = '00000000-0000-0000-0000-000000000000';
const FIRST = '7f1f6f18-7d6a-4f7d-a8fb-c89f1d9a0001';
const office: NetworkAccessNetwork = { id: 'office', name: 'Office VPN', range: '203.0.113.0/28', use: 'all', last_used_at: '2027-01-01T09:31:00Z' };
const build: NetworkAccessNetwork = { id: 'build', name: 'Build server', range: '198.51.100.4/32', use: 'tokens', last_used_at: null };

function access(over: Partial<NetworkAccess> = {}): NetworkAccess {
  return { mode: 'off', networks: [], gateway: { mode: 'off' }, version: NONE, confirm_by: null, address: '203.0.113.7', network: '', source: 'admin', applied: true, ...over };
}
const withNetworks = (over: Partial<NetworkAccess> = {}) => access({ networks: [office, build], version: FIRST, network: 'office', ...over });

type Refusal = { status: number; body: Record<string, unknown> };
type Sent = { path: string; body: Record<string, unknown> };

function fakeApi(start: NetworkAccess, attempts: NetworkAccessAttempt[] = []) {
  const check = { allowed_for_people: false, allowed_for_tokens: false, network: '' };
  const state: { current: NetworkAccess; attempts: NetworkAccessAttempt[]; refusal?: Refusal | undefined; check: typeof check } = { current: start, attempts, check };
  const sent: Sent[] = [];
  // While set, a read takes the rule as it is now and answers only later.
  const reads: { hold?: Promise<void> | undefined; held: number; fail?: boolean } = { held: 0 };
  let version = 1;
  const fetch = async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = new URL(String(input), 'http://localhost');
    const path = url.pathname.replace('/api/v1/admin/security/network-access', '');
    if (path === url.pathname) return Response.json({ detail: 'not found' }, { status: 404 });
    if (reads.fail && init?.method !== 'PUT') return Response.json({ detail: 'too many requests' }, { status: 429 });
    if (path === '/blocked') return Response.json({ data: state.attempts });
    if (!init?.method || init.method === 'GET') {
      const answer = Response.json({ data: state.current });
      if (reads.hold) {
        reads.held++;
        await reads.hold;
      }
      return answer;
    }
    const body = JSON.parse(String(init.body));
    sent.push({ path, body });
    // A real answer arrives on a later task, when the page already shows that it waits.
    await new Promise((resolve) => setTimeout(resolve, 5));
    if (path === '/check') return Response.json({ data: state.check });
    if (state.refusal) return Response.json(state.refusal.body, { status: state.refusal.status });
    const next = `7f1f6f18-7d6a-4f7d-a8fb-c89f1d9a100${version++}`;
    if (path === '/confirm') state.current = { ...state.current, version: next, confirm_by: null };
    else {
      const networks = body.networks.map((n: NetworkAccessNetwork) => ({ ...n, last_used_at: null }));
      const confirm_by = body.mode === 'on' ? new Date(Date.now() + 10 * 60_000).toISOString() : null;
      state.current = { ...state.current, mode: body.mode, networks, version: next, confirm_by };
    }
    return Response.json({ data: state.current });
  };
  globalThis.fetch = Object.assign(fetch, { preconnect: realFetch.preconnect });
  return { state, sent, reads };
}

async function mount() {
  const client = createQueryClient();
  client.setQueryData(sessionQuery.queryKey, profileFor('administrator'));
  const router = createRouter({ routeTree, history: createMemoryHistory({ initialEntries: ['/security'] }), context: { queryClient: client }, origin: 'http://localhost' });
  await router.load();
  const host = document.createElement('div');
  document.body.append(host);
  const mounted = createRoot(host);
  cleanups.push(() => act(async () => mounted.unmount()));
  await act(async () => {
    mounted.render(<QueryClientProvider client={client}><RouterProvider router={router} /></QueryClientProvider>);
  });
  await shows('Who can open the admin');
  return { refresh: () => act(async () => client.invalidateQueries({ queryKey: networkAccessKeys.all })) };
}

const card = () => {
  const found = [...document.querySelectorAll<HTMLElement>('.pg-card')].find((c) => c.querySelector('h2')?.textContent === 'Network access');
  if (!found) throw new Error(`no card: ${text()}`);
  return found;
};
const text = () => document.body.textContent ?? '';
const dialog = () => document.querySelector<HTMLElement>('.ui-dlg');
async function until(check: () => boolean, what: string) {
  for (let i = 0; i < 100 && !check(); i++) await act(async () => new Promise((resolve) => setTimeout(resolve, 10)));
  if (!check()) throw new Error(`timed out waiting for ${what}: ${text()}`);
}
const shows = (words: string) => until(() => text().includes(words), words);
const button = (label: string, within: ParentNode) => {
  const found = [...within.querySelectorAll<HTMLButtonElement>('button')].find((b) => (b.getAttribute('aria-label') ?? b.textContent) === label);
  if (!found) throw new Error(`no button ${label}: ${[...within.querySelectorAll('button')].map((b) => b.textContent).join(' | ')}`);
  return found;
};
async function press(label: string, within: ParentNode = card()) {
  const found = button(label, within);
  await act(async () => {
    found.focus();
    found.click();
  });
}
async function choose(title: string) {
  const option = [...card().querySelectorAll<HTMLElement>('.ui-opt')].find((o) => o.textContent?.startsWith(title));
  const radio = option?.querySelector<HTMLInputElement>('input[type="radio"]');
  if (!radio) throw new Error(`no choice ${title}`);
  await act(async () => radio.click());
}
async function type(label: string, value: string, within: ParentNode = document) {
  const name = [...within.querySelectorAll('label')].find((l) => l.textContent === label);
  const field = name && document.getElementById(name.htmlFor);
  if (!(field instanceof HTMLInputElement)) throw new Error(`no field ${label}`);
  await act(async () => {
    field.focus();
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(field, value);
    field.dispatchEvent(new Event('input', { bubbles: true }));
    // happy-dom has no document.oninput, so React notices typing by the keys.
    field.dispatchEvent(new KeyboardEvent('keyup', { bubbles: true }));
  });
}
const open = () => {
  const found = dialog();
  if (!found) throw new Error('no dialog');
  return found;
};

test('the card shows the address Sill sees, the network it is in and every allowed network', async () => {
  fakeApi(withNetworks({ mode: 'on' }));
  await mount();
  const words = card().textContent ?? '';
  expect(words).toContain('203.0.113.7');
  expect(words).toContain('In Office VPN');
  expect(words).toContain('203.0.113.0/28');
  expect(words).toContain('People and API tokens');
  expect(words).toContain('198.51.100.4');
  expect(words).not.toContain('198.51.100.4/32');
  expect(words).toContain('API tokens only');
  expect(words).toContain('Not used yet');
  expect(words).toContain('ADMIN_NETWORK_ACCESS=off');
});

test('choosing watch only changes nothing until it is saved', async () => {
  const { sent } = fakeApi(withNetworks());
  await mount();
  await choose('Watch only');
  expect(sent).toEqual([]);
  await press('Save');
  await until(() => sent.length === 1, 'the save');
  expect(sent[0]).toEqual({
    path: '',
    body: {
      mode: 'watch',
      version: FIRST,
      networks: [
        { id: 'office', name: 'Office VPN', range: '203.0.113.0/28', use: 'all' },
        { id: 'build', name: 'Build server', range: '198.51.100.4/32', use: 'tokens' },
      ],
    },
  });
  await until(() => card().querySelector('.ui-badge')?.textContent === 'Watch only', 'the badge');
});

test('turning it on asks to keep it, and keeping it ends the wait', async () => {
  const { sent } = fakeApi(withNetworks());
  await mount();
  await choose('Only from allowed networks');
  await press('Save');
  await shows('It works for you. Keep it on?');
  expect(card().textContent).toMatch(/goes back to the rule from before in (10:00|9:5\d)/);
  // The seconds tick in sight only; the spoken text changes once a minute.
  expect(document.activeElement?.getAttribute('aria-label')).toBe('Network access now');
  expect(document.activeElement?.textContent).toContain('It works for you.');
  const spoken = [...card().querySelectorAll('[role="status"], [aria-live]')].map((e) => e.textContent ?? '').join(' ');
  expect(spoken).toContain('10 minutes');
  expect(spoken).not.toMatch(/\d:\d\d/);

  await press('Keep it on');
  await until(() => !text().includes('It works for you.'), 'the end of the wait');
  expect(sent[1]?.path).toBe('/confirm');
  expect(sent[1]?.body).toEqual({ version: '7f1f6f18-7d6a-4f7d-a8fb-c89f1d9a1001' });
  // The button that had the focus is gone.
  await until(() => card().contains(document.activeElement), 'the focus');
});

for (const label of ['Discard', 'Save']) test(`the focus stays at the top of the card after ${label}`, async () => {
  fakeApi(withNetworks({ mode: 'on' }));
  await mount();
  await choose('Anyone who can sign in');
  button(label, card()).focus();
  await press(label);
  await until(() => button(label, card()).hasAttribute('disabled'), 'the end of the change');
  await until(() => document.activeElement?.getAttribute('aria-label') === 'Network access now', 'the focus');
});

test('a rule that would lock you out is not saved and offers to add your address', async () => {
  const { state, sent } = fakeApi(withNetworks({ networks: [build], network: '', address: '198.18.5.20' }));
  await mount();
  expect(card().textContent).toContain('Not in the list');
  state.refusal = { status: 422, body: { detail: 'your address must belong to an all network', code: 'would_lock_out' } };
  await choose('Only from allowed networks');
  await press('Save');
  await shows('This would lock you out');
  expect(open().textContent).toContain('198.18.5.20');

  state.refusal = undefined;
  await press('Add my address', open());
  await until(() => dialog()?.textContent?.includes('Address or range') ?? false, 'the form');
  await type('Name', 'My desk', open());
  await press('Add network', open());
  await until(() => dialog() === null, 'the form to close');
  // The address is added first, without turning the rule on behind your back.
  expect(sent[1]?.body).toMatchObject({ mode: 'off', networks: [{ id: 'build' }, { name: 'My desk', range: '198.18.5.20', use: 'all' }] });
  await press('Save');
  await shows('It works for you. Keep it on?');
});

test('the lock-out dialog offers the address the server refused, not the one from before', async () => {
  const { state } = fakeApi(withNetworks({ address: '203.0.113.7' }));
  await mount();
  // Another VPN since the page was opened.
  state.current = { ...state.current, address: '198.18.5.20', network: '' };
  state.refusal = { status: 422, body: { detail: 'your address must belong to an all network', code: 'would_lock_out' } };
  await choose('Only from allowed networks');
  await press('Save');
  await shows('This would lock you out');
  expect(open().textContent).toContain('198.18.5.20');
  expect(open().textContent).not.toContain('203.0.113.7');
});

test('without the present address the lock-out dialog offers none, and saving again tries once more', async () => {
  const { state, sent, reads } = fakeApi(withNetworks({ address: '203.0.113.7' }));
  await mount();
  state.current = { ...state.current, address: '198.18.5.20', network: '' };
  state.refusal = { status: 422, body: { detail: 'your address must belong to an all network', code: 'would_lock_out' } };
  reads.fail = true;
  await choose('Only from allowed networks');
  await press('Save');
  await until(() => card().querySelector('[role="alert"]')?.textContent?.includes('This would lock you out') ?? false, 'the message');
  expect(dialog()).toBeNull();
  reads.fail = false;
  await press('Save');
  await until(() => dialog()?.textContent?.includes('198.18.5.20') ?? false, 'the dialog');
  expect(sent.length).toBe(2);
});

test('a save waits for the present address, so no second one can bring the former back', async () => {
  const { state, sent, reads } = fakeApi(withNetworks({ address: '203.0.113.7' }));
  const page = await mount();
  state.current = { ...state.current, address: '198.18.5.20', network: '' };
  state.refusal = { status: 422, body: { detail: 'your address must belong to an all network', code: 'would_lock_out' } };
  let release = () => {};
  reads.hold = new Promise((resolve) => {
    release = resolve;
  });
  await choose('Only from allowed networks');
  await press('Save');
  await until(() => reads.held === 1, 'the slow read');
  reads.hold = undefined;
  reads.fail = true;
  await press('Save');
  await page.refresh();
  await act(async () => new Promise((resolve) => setTimeout(resolve, 60)));
  expect(sent.length).toBe(1);
  expect(dialog()).toBeNull();
  release();
  await until(() => dialog()?.textContent?.includes('198.18.5.20') ?? false, 'the dialog');
  expect(open().textContent).not.toContain('203.0.113.7');
});

for (const [what, change] of [
  ['another user signed in', () => pageOwner.open('another user')],
  ['a sign-out', () => pageOwner.leave()],
] as const) {
  test(`the address read after a lock-out refusal reaches nobody after ${what}`, async () => {
    const { state, reads } = fakeApi(withNetworks({ address: '203.0.113.7' }));
    await mount();
    state.current = { ...state.current, address: '198.18.5.20', network: '' };
    state.refusal = { status: 422, body: { detail: 'your address must belong to an all network', code: 'would_lock_out' } };
    let release = () => {};
    reads.hold = new Promise((resolve) => {
      release = resolve;
    });
    await choose('Only from allowed networks');
    await press('Save');
    await until(() => reads.held === 1, 'the read');
    change();
    release();
    await act(async () => new Promise((resolve) => setTimeout(resolve, 60)));
    expect(dialog()).toBeNull();
    expect(text()).not.toContain('198.18.5.20');
  });
}

test('a failed refresh of the blocked list says so', async () => {
  const { reads } = fakeApi(withNetworks({ mode: 'on' }));
  await mount();
  await shows('Nobody so far.');
  reads.fail = true;
  await press('Refresh');
  await shows('Could not refresh the list.');
  reads.fail = false;
  await press('Refresh');
  await until(() => !text().includes('Could not refresh the list.'), 'the message to go');
});

test('an answer from before a change does not bring the old rule back', async () => {
  const { state, sent, reads } = fakeApi(withNetworks({ mode: 'on', confirm_by: new Date(Date.now() + 300_000).toISOString() }));
  const page = await mount();
  await shows('It works for you.');
  let release = () => {};
  reads.hold = new Promise((resolve) => {
    release = resolve;
  });
  const slow = page.refresh();
  await until(() => reads.held === 1, 'the slow read');
  reads.hold = undefined;
  await press('Turn off');
  await until(() => sent.length === 1 && card().querySelector('.ui-badge')?.textContent === 'Off', 'the change');
  release();
  await slow;
  await act(async () => new Promise((resolve) => setTimeout(resolve, 20)));
  expect(state.current.mode).toBe('off');
  expect(card().querySelector('.ui-badge')?.textContent).toBe('Off');
});

test('the form explains a wrong range, and shows what the server refuses on the field', async () => {
  const { state, sent } = fakeApi(access());
  await mount();
  expect(card().textContent).toContain('No networks yet');
  await press('Add network');
  await press('Add network', open());
  await shows('Give the network a name.');
  await type('Name', 'Office', open());
  await type('Address or range', '203.0.113', open());
  await press('Add network', open());
  await shows('Enter an address such as 203.0.113.7 or a range such as 203.0.113.0/28.');
  expect(sent).toEqual([]);

  state.refusal = { status: 422, body: { detail: 'duplicate network range', errors: [{ field: 'networks.0.range', message: 'duplicate network range' }] } };
  await press('Use my address, 203.0.113.7', open());
  await press('Add network', open());
  await shows('This address or range is already in the list.');
  expect(sent).toHaveLength(1);
});

test('removing a network saves the rest', async () => {
  const { sent } = fakeApi(withNetworks());
  await mount();
  await press('Remove Build server');
  await until(() => !card().textContent?.includes('Build server'), 'the removal');
  expect(sent[0]?.body).toMatchObject({ mode: 'off', networks: [{ id: 'office' }] });
  // The pressed button is gone, and the focus stays close to where it was.
  await until(() => card().contains(document.activeElement), 'the focus');
});

test('a change made meanwhile by someone else is shown, not overwritten', async () => {
  const { state } = fakeApi(withNetworks());
  await mount();
  await choose('Watch only');
  state.refusal = { status: 409, body: { detail: 'network access changed since it was read', code: 'conflict' } };
  state.current = withNetworks({ mode: 'on', version: '7f1f6f18-7d6a-4f7d-a8fb-c89f1d9a0009' });
  await press('Save');
  await shows('Someone else changed this rule.');
  await until(() => card().querySelector('.ui-badge')?.textContent === 'On', 'the newest rule');
});

test('behind a proxy Sill does not trust, only off can be chosen and the page says what to set', async () => {
  fakeApi(access({ address: '172.18.0.1', proxy: '172.18.0.1' }));
  await mount();
  const words = card().textContent ?? '';
  expect(words).toContain('Your proxy, not you');
  expect(words).toContain('172.18.0.1/32');
  expect(words).toContain('TRUSTED_PROXIES');
  const choices = [...card().querySelectorAll<HTMLInputElement>('.ui-opt input[type="radio"]')].map((r) => r.disabled);
  expect(choices).toEqual([false, true, true]);
});

test('a rule switched off on the server says that it is not applied', async () => {
  fakeApi(withNetworks({ mode: 'on', source: 'environment', applied: false }));
  await mount();
  expect(card().querySelector('.ui-badge')?.textContent).toBe('Off on the server');
  expect(card().textContent).toContain('The rule below is not applied');
});

test('checking an address says who may use it and through which network', async () => {
  const { state, sent } = fakeApi(withNetworks({ mode: 'on' }));
  await mount();
  await type('Check an address', 'example.com', card());
  await press('Check');
  await shows('Enter one IP address, such as 203.0.113.7.');
  expect(sent).toEqual([]);

  await type('Check an address', '192.0.2.44', card());
  await press('Check');
  await shows('192.0.2.44 would be blocked. It is in none of the allowed networks.');

  state.check = { allowed_for_people: false, allowed_for_tokens: true, network: 'build' };
  await type('Check an address', '198.51.100.4', card());
  await press('Check');
  await shows('Only API tokens may connect from 198.51.100.4, through Build server.');

  state.check = { allowed_for_people: true, allowed_for_tokens: true, network: 'office' };
  await type('Check an address', '203.0.113.9', card());
  await press('Check');
  await shows('203.0.113.9 may open the admin. It belongs to Office VPN.');
});

test('the blocked list names people, tokens and the sign-in page', async () => {
  const at = { day: '2027-01-01', last_at: '2027-01-01T09:12:00Z', reason: 'network' as const };
  fakeApi(withNetworks({ mode: 'on' }), [
    { ...at, address: '192.0.2.44', kind: 'admin', subject: 'Noa', count: 1, blocked_count: 1 },
    { ...at, address: '198.51.100.77', kind: 'sign_in', subject: '', count: 1400, blocked_count: 1400 },
    { ...at, address: '192.0.2.131', kind: 'token', subject: 'Newsletter', count: 2, blocked_count: 0 },
    { ...at, address: '192.0.2.200', kind: 'sign_in', subject: '', count: 100, blocked_count: 2 },
    { ...at, address: 'other', kind: 'other', subject: '', day: '1970-01-01', count: 5, blocked_count: 5 },
  ]);
  await mount();
  await shows('Blocked, last 7 days');
  await shows('Noa, opened the admin');
  const words = card().textContent ?? '';
  expect(words).toContain('Sign-in page, 1,400 requests');
  expect(words).toContain('API token “Newsletter”, 2 requests');
  expect(words).toContain('Let in: it was watch only then');
  expect(words).toContain('2 blocked, 98 let in');
  expect(words).toContain('More attempts, not listed one by one');
  expect(words).not.toContain('other');
});

test('watching says who would have been blocked, and off shows no list', async () => {
  const { state } = fakeApi(withNetworks({ mode: 'watch' }));
  const page = await mount();
  await shows('Would have been blocked, last 7 days');
  await shows('Nobody so far.');
  state.attempts = [{ reason: 'network', day: '2027-01-01', last_at: '2027-01-01T09:12:00Z', address: '192.0.2.44', kind: 'sign_in', subject: '', count: 3, blocked_count: 3 }];
  await press('Refresh');
  await shows('Blocked: the rule was on then');
  state.current = withNetworks();
  await page.refresh();
  await until(() => !text().includes('last 7 days'), 'the list to go');
});

test('a rule from the server settings can be read and checked, not changed', async () => {
  const fixed = [office, build].map((n) => ({ ...n, last_used_at: null }));
  const { state } = fakeApi(withNetworks({ mode: 'on', networks: fixed, source: 'configuration', version: NONE }));
  await mount();
  await shows('Set in the server configuration');
  await shows('Nobody so far.');
  const buttons = [...card().querySelectorAll('button')].map((b) => b.getAttribute('aria-label') ?? b.textContent);
  expect(buttons).toEqual(['Check', 'Refresh']);
  const radios = [...card().querySelectorAll<HTMLInputElement>('input[type="radio"]')];
  expect(radios.map((r) => [r.disabled, r.checked])).toEqual([[true, false], [true, false], [true, true]]);
  // Uses are not counted for these networks.
  expect(card().textContent).not.toContain('Not used yet');
  state.check = { allowed_for_people: true, allowed_for_tokens: true, network: 'office' };
  await type('Check an address', '203.0.113.9', card());
  await press('Check');
  await shows('203.0.113.9 may open the admin.');
});

test('a save after the server got its rule from the settings shows that rule, and blames nobody', async () => {
  const { state } = fakeApi(withNetworks());
  await mount();
  state.current = withNetworks({ mode: 'watch', source: 'configuration', version: NONE });
  state.refusal = { status: 409, body: { detail: 'set in the configuration', code: 'network_access_configured' } };
  await choose('Only from allowed networks');
  await press('Save');
  await shows('Set in the server configuration');
  expect(text()).not.toContain('Someone else changed');
  expect(card().querySelectorAll<HTMLInputElement>('input[type="radio"]')[1]?.checked).toBe(true);
});

test('only an address counts as an address', () => {
  for (const good of ['203.0.113.7', '0.0.0.0', '2001:db8::1', '::1', '::ffff:192.0.2.1']) expect([good, isAddress(good)]).toEqual([good, true]);
  for (const bad of ['', '203.0.113', '203.0.113.256', '203.0.113.7.', '01.2.3.4', 'example.com', '203.0.113.0/28', 'fe80::1%en0', '2001:db8::1::2', '1:2']) expect([bad, isAddress(bad)]).toEqual([bad, false]);
});

/// <reference types="bun" />
import './test-dom';
import { afterEach, expect, test } from 'bun:test';
import { QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRouter, RouterProvider } from '@tanstack/react-router';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { sessionQuery } from './api';
import type { GatewayCheck, NetworkAccess, NetworkAccessAttempt } from './network-access';
import { networkBlock } from './network-block';
import { createQueryClient } from './query-client';
import { routeTree } from './routeTree.gen';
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

const FIRST = '7f1f6f18-7d6a-4f7d-a8fb-c89f1d9a0001';
const AUD = '0123456789abcdef'.repeat(4);
const cloudflare = { provider: 'cloudflare_access', team_domain: 'team.cloudflareaccess.com', audience: AUD } as const;
const passed: GatewayCheck = { passed: true, reason: '', subject: 'dana@example.com' };

function access(over: Partial<NetworkAccess> = {}): NetworkAccess {
  return { mode: 'off', networks: [], gateway: { mode: 'off' }, version: FIRST, confirm_by: null, address: '203.0.113.7', network: '', source: 'admin', applied: true, ...over };
}

type Refusal = { status: number; body: Record<string, unknown> };

function fakeApi(start: NetworkAccess, attempts: NetworkAccessAttempt[] = []) {
  const state: { current: NetworkAccess; check: GatewayCheck; refusal?: Refusal | undefined; waitsAlways?: boolean; holdCheck?: Promise<void> } = { current: start, check: passed };
  const sent: { path: string; body: Record<string, unknown> }[] = [];
  let version = 1;
  const fetch = async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = new URL(String(input), 'http://localhost');
    const path = url.pathname.replace('/api/v1/admin/security/network-access', '');
    if (path === url.pathname) return Response.json({ detail: 'not found' }, { status: 404 });
    if (path === '/blocked') return Response.json({ data: attempts });
    if (!init?.method || init.method === 'GET') return Response.json({ data: state.current });
    const body = JSON.parse(String(init.body));
    sent.push({ path, body });
    await new Promise((resolve) => setTimeout(resolve, 5));
    if (state.refusal) return Response.json(state.refusal.body, { status: state.refusal.status });
    if (path === '/gateway/check') {
      await state.holdCheck;
      return Response.json({ data: state.check });
    }
    const next = `7f1f6f18-7d6a-4f7d-a8fb-c89f1d9a100${version++}`;
    if (path === '/confirm') state.current = { ...state.current, version: next, confirm_by: null };
    else {
      const gateway = body.gateway ?? state.current.gateway;
      const confirm_by = gateway.mode === 'on' || state.waitsAlways ? new Date(Date.now() + 10 * 60_000).toISOString() : null;
      state.current = { ...state.current, mode: body.mode, gateway, version: next, confirm_by };
    }
    return Response.json({ data: state.current });
  };
  globalThis.fetch = Object.assign(fetch, { preconnect: realFetch.preconnect });
  return { state, sent };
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
  await until(() => cardNamed('Company gateway') !== undefined, 'the card');
  return client;
}

const text = () => document.body.textContent ?? '';
const cardNamed = (title: string) => [...document.querySelectorAll<HTMLElement>('.pg-card')].find((c) => c.querySelector('h2')?.textContent === title);
const card = (title = 'Company gateway') => {
  const found = cardNamed(title);
  if (!found) throw new Error(`no card ${title}: ${text()}`);
  return found;
};
async function until(check: () => boolean, what: string) {
  for (let i = 0; i < 100 && !check(); i++) await act(async () => new Promise((resolve) => setTimeout(resolve, 10)));
  if (!check()) throw new Error(`timed out waiting for ${what}: ${text()}`);
}
const shows = (words: string) => until(() => (card().textContent ?? '').includes(words), words);
const buttons = () => [...card().querySelectorAll('button')].filter((b) => !b.getAttribute('role')).map((b) => b.textContent);
async function press(label: string) {
  const found = [...card().querySelectorAll<HTMLButtonElement>('button')].find((b) => b.textContent === label);
  if (!found) throw new Error(`no button ${label}: ${buttons().join(' | ')}`);
  await act(async () => {
    found.focus();
    found.click();
  });
}
const field = (label: string) => {
  const name = [...card().querySelectorAll('label')].find((l) => l.textContent === label);
  const found = name && document.getElementById(name.htmlFor);
  if (!(found instanceof HTMLInputElement)) throw new Error(`no field ${label}`);
  return found;
};
async function type(label: string, value: string) {
  const input = field(label);
  await act(async () => {
    input.focus();
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(input, value);
    input.dispatchEvent(new Event('input', { bubbles: true }));
    input.dispatchEvent(new KeyboardEvent('keyup', { bubbles: true }));
  });
}

test('the gateway can be turned on only after your own request passed it, and asks to be kept', async () => {
  const { sent } = fakeApi(access());
  await mount();
  expect(buttons()).not.toContain('Turn on');
  await press('Check my request');
  await shows('Enter the team domain.');
  await shows('Enter the audience.');
  expect(sent).toEqual([]);

  await type('Team domain', ' team.cloudflareaccess.com ');
  await type('Application Audience (AUD) tag', AUD);
  await press('Check my request');
  await shows('Your own request just passed this gateway as dana@example.com. It is safe to turn on.');
  expect(sent[0]).toEqual({ path: '/gateway/check', body: cloudflare });

  await press('Turn on');
  await shows('It works for you. Keep it on?');
  expect(sent[1]?.body).toEqual({ mode: 'off', networks: [], version: FIRST, gateway: { mode: 'on', ...cloudflare } });
  expect(document.activeElement?.getAttribute('aria-label')).toBe('Company gateway now');
  // The wait belongs to the gateway: the other card stays as it was.
  expect(card('Network access').textContent).not.toMatch(/Keep it on|not confirmed/);

  await press('Keep it on');
  await until(() => !text().includes('It works for you.'), 'the end of the wait');
  expect(sent[2]).toEqual({ path: '/confirm', body: { version: '7f1f6f18-7d6a-4f7d-a8fb-c89f1d9a1001' } });
});

test('a changed field takes the good answer away', async () => {
  fakeApi(access({ gateway: { mode: 'off', ...cloudflare } }));
  await mount();
  await press('Check my request');
  await shows('It is safe to turn on.');
  await type('Team domain', 'other.cloudflareaccess.com');
  await until(() => !buttons().includes('Turn on'), 'the button to go');
  expect(card().textContent).not.toContain('It is safe to turn on.');
});

test('a request without the pass says what to do, and watching first is still possible', async () => {
  const { state, sent } = fakeApi(access({ gateway: { mode: 'off', ...cloudflare } }));
  state.check = { passed: false, reason: 'missing', subject: '' };
  await mount();
  await press('Check my request');
  await shows("Your request didn't come through this gateway.");
  expect(buttons()).not.toContain('Turn on');

  await press('Watch only');
  await until(() => !!card().querySelector('.pg-card-a')?.textContent?.includes('Watch only'), 'the badge');
  expect(sent[1]?.body.gateway).toEqual({ mode: 'watch', ...cloudflare });
  await shows('Nobody is refused.');
});

test('a pass that ended between the check and the save is explained, not saved', async () => {
  const { state } = fakeApi(access({ gateway: { mode: 'watch', ...cloudflare } }));
  await mount();
  await press('Check my request');
  await shows('It is safe to turn on.');
  state.refusal = { status: 422, body: { detail: 'a valid pass for the new sign-in gateway settings is required', code: 'gateway_pass_missing', reason: 'expired' } };
  await press('Turn on');
  await shows('has expired');
  expect(buttons()).not.toContain('Turn on');
});

test('what the server refuses stands on its field', async () => {
  const { state } = fakeApi(access());
  await mount();
  await type('Team domain', 'example.com');
  await type('Application Audience (AUD) tag', 'abc');
  state.refusal = { status: 422, body: { detail: 'invalid', errors: [{ field: 'gateway.team_domain', message: 'team domain must be one lower-case label before .cloudflareaccess.com' }] } };
  await press('Check my request');
  await shows('Enter your team domain, such as your-team.cloudflareaccess.com.');
  expect(field('Team domain').getAttribute('aria-invalid')).toBe('true');
});

test('while it is on, the values can be read, and turning it off keeps them', async () => {
  const { sent } = fakeApi(access({ gateway: { mode: 'on', ...cloudflare } }));
  await mount();
  await shows('team.cloudflareaccess.com');
  await shows('To change these values, choose Watch only first.');
  expect(card().querySelector('input')).toBeNull();
  await press('Turn off');
  await shows('Check my request');
  expect(field('Team domain').value).toBe('team.cloudflareaccess.com');
  expect(sent[0]?.body.gateway).toEqual({ mode: 'off', ...cloudflare });
  expect(document.activeElement?.getAttribute('aria-label')).toBe('Company gateway now');
});

test('each card lists its own refusals', async () => {
  const at = { day: '2027-01-01', last_at: '2027-01-01T09:12:00Z', count: 1, blocked_count: 1, subject: '' } as const;
  fakeApi(access({ mode: 'on', networks: [{ id: 'o', name: 'Office', range: '203.0.113.0/28', use: 'all', last_used_at: null }], network: 'o', gateway: { mode: 'on', ...cloudflare } }), [
    { ...at, address: '192.0.2.44', kind: 'admin', reason: 'network' },
    { ...at, address: '198.51.100.77', kind: 'mcp', reason: 'gateway' },
  ]);
  await mount();
  await shows('198.51.100.77');
  expect(card().textContent).not.toContain('192.0.2.44');
  expect(card('Network access').textContent).toContain('192.0.2.44');
  expect(card('Network access').textContent).not.toContain('198.51.100.77');
});

test('a gateway from the server configuration can be read, not changed', async () => {
  fakeApi(access({ source: 'configuration', gateway: { mode: 'on', provider: 'google_iap', audience: '/projects/1/apps/site' } }));
  await mount();
  await shows('Google Identity-Aware Proxy');
  await shows('/projects/1/apps/site');
  await shows('Set in the server configuration');
  await shows('Nobody so far.');
  expect(buttons()).toEqual(['Refresh']);
});

test('a rule turned off on the server is explained on both cards', async () => {
  fakeApi(access({ mode: 'on', networks: [office], gateway: { mode: 'watch', ...cloudflare }, source: 'environment', applied: false }));
  await mount();
  for (const title of ['Network access', 'Company gateway']) {
    expect(card(title).textContent).toContain('Turned off on the server with ADMIN_NETWORK_ACCESS=off.');
  }
  expect(card().textContent).not.toContain('Sill counts the requests');
});

test('a configuration without networks offers no address check', async () => {
  fakeApi(access({ source: 'configuration', gateway: { mode: 'watch', ...cloudflare } }));
  await mount();
  expect(card('Network access').textContent).toContain('Change it there, then restart Sill.');
  expect(card('Network access').textContent).not.toContain('check an address');
});

test('a network change refused for the gateway says so', async () => {
  const { state } = fakeApi(access({ networks: [{ id: 'o', name: 'Office', range: '203.0.113.0/28', use: 'all', last_used_at: null }], applied: false, source: 'environment', gateway: { mode: 'on', ...cloudflare } }));
  await mount();
  state.refusal = { status: 422, body: { detail: 'x', code: 'gateway_pass_missing', reason: 'missing' } };
  const remove = card('Network access').querySelector<HTMLButtonElement>('button[aria-label="Remove Office"]');
  await act(async () => remove?.click());
  await until(() => (card('Network access').textContent ?? '').includes('The company gateway is on'), 'the reason');
});

const office = { id: 'o', name: 'Office', range: '203.0.113.0/28', use: 'all', last_used_at: null } as const;

// The server keeps one wait for the whole rule, whichever part was changed.
test.each([
  ['on', 'on', 'allowed networks on, company gateway on'],
  ['on', 'watch', 'allowed networks on, company gateway watch only'],
  ['on', 'off', 'allowed networks on, company gateway off'],
  ['off', 'on', 'allowed networks off, company gateway on'],
] as const)('networks %s and gateway %s: both cards ask, and say what the answer keeps', async (mode, gateway, kept) => {
  fakeApi(access({ mode, networks: [office], network: 'o', gateway: { mode: gateway, ...cloudflare }, confirm_by: new Date(Date.now() + 10 * 60_000).toISOString() }));
  await mount();
  for (const title of ['Company gateway', 'Network access']) {
    expect(card(title).textContent).toContain('It works for you. Keep this change?');
    expect(card(title).textContent).toContain(`Your answer is for the whole rule: ${kept}.`);
    expect(card(title).textContent).toContain('not confirmed');
  }
});

test('turning the gateway off beside allowed networks waits for an answer too', async () => {
  const { state, sent } = fakeApi(access({ mode: 'on', networks: [office], network: 'o', gateway: { mode: 'on', ...cloudflare } }));
  state.waitsAlways = true;
  await mount();
  await press('Turn off');
  await shows('company gateway off.');
  await press('Keep this change');
  await until(() => !text().includes('It works for you.'), 'the end of the wait');
  expect(sent.map((s) => s.path)).toEqual(['', '/confirm']);
});

test('a check says nothing about a gateway somebody else saved meanwhile', async () => {
  const { state } = fakeApi(access({ gateway: { mode: 'off', ...cloudflare } }));
  const client = await mount();
  await press('Check my request');
  await shows('Ready');
  state.current = { ...state.current, version: '7f1f6f18-7d6a-4f7d-a8fb-c89f1d9a2000', gateway: { mode: 'off', ...cloudflare, team_domain: 'other.cloudflareaccess.com' } };
  await act(async () => client.invalidateQueries());
  await until(() => field('Team domain').value === 'other.cloudflareaccess.com', 'the other gateway');
  expect(card().textContent).not.toContain('Ready');
});

test('the answer of a check that outlived its form says nothing', async () => {
  const { state } = fakeApi(access({ gateway: { mode: 'off', ...cloudflare } }));
  const held = Promise.withResolvers<void>();
  state.holdCheck = held.promise;
  const client = await mount();
  await press('Check my request');
  state.current = { ...state.current, version: '7f1f6f18-7d6a-4f7d-a8fb-c89f1d9a2000', gateway: { mode: 'off', ...cloudflare, team_domain: 'other.cloudflareaccess.com' } };
  await act(async () => client.invalidateQueries());
  await until(() => field('Team domain').value === 'other.cloudflareaccess.com', 'the other gateway');
  await act(async () => {
    held.resolve();
    await new Promise((resolve) => setTimeout(resolve, 30));
  });
  expect(card().textContent).not.toContain('Ready');
});

// The allowed networks were turned off and emptied while the gateway waited, and
// the one answer makes that final too.
test('the question names the whole rule also when only one card asks', async () => {
  fakeApi(access({ gateway: { mode: 'on', ...cloudflare }, confirm_by: new Date(Date.now() + 10 * 60_000).toISOString() }));
  await mount();
  await shows('It works for you. Keep it on?');
  expect(card().textContent).toContain('Your answer is for the whole rule: allowed networks off, company gateway on.');
});

test('a short list says so when older attempts may be missing', async () => {
  const row = { day: '2027-01-01', last_at: '2027-01-01T09:12:00Z', count: 1, blocked_count: 1, subject: '', kind: 'admin' } as const;
  const attempts = Array.from({ length: 100 }, (_, i) => ({ ...row, address: `192.0.2.${i}`, reason: i < 5 ? 'gateway' : 'network' }) as const);
  fakeApi(access({ gateway: { mode: 'on', ...cloudflare } }), attempts);
  await mount();
  await shows('192.0.2.4');
  expect(card().textContent).toContain('Taken from the newest 100 attempts.');
});

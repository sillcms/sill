/// <reference types="bun" />
import './test-dom';
import { afterEach, expect, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRouter, RouterProvider } from '@tanstack/react-router';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { sessionQuery } from './api';
import { monitoringKeys, type MonitoringConnection, type MonitoringOverview } from './monitoring';
import { routeTree } from './routeTree.gen';
import { profileFor } from './test-capabilities';

class SilentEventSource {
  addEventListener() {}
  close() {}
}
Object.assign(globalThis, { EventSource: SilentEventSource });

const realFetch = globalThis.fetch;
afterEach(() => {
  globalThis.fetch = realFetch;
  document.body.innerHTML = '';
});

const OFF = { on: false, host: '', last_accepted_at: null, last_failed_at: null, failure: '' } as const;
const ON = { ...OFF, on: true, host: 'otlp.example.com' } as const;
const VERSION = '7f1f6f18-7d6a-4f7d-a8fb-c89f1d9a0001';
const NEXT = '7f1f6f18-7d6a-4f7d-a8fb-c89f1d9a0002';

function connection(over: Partial<MonitoringConnection> = {}): MonitoringConnection {
  return {
    id: '11111111-1111-4111-8111-111111111111', label: 'Production', address: 'https://otlp.example.com/otlp', header_name: 'Authorization',
    key: 'saved', logs: true, metrics: true, enabled: true, restored: false, version: VERSION,
    created_at: '2026-12-31T10:00:00Z', updated_at: '2026-12-31T10:00:00Z', ...over,
  };
}

function overview(over: Partial<MonitoringOverview> = {}): MonitoringOverview {
  return { logs: OFF, metrics: OFF, source: '', connection: null, up_to_date: true, ...over };
}
const connected = (over: Partial<MonitoringConnection> = {}) => overview({ logs: ON, metrics: ON, source: 'admin', connection: connection(over) });

type Refusal = { status: number; body: Record<string, unknown> };
type Write = { method: string; body: Record<string, unknown> | undefined; ifMatch: string | null };

function fakeApi(start: MonitoringOverview) {
  let current = start;
  let refusal: Refusal | undefined;
  let held: Promise<void> | undefined;
  let heldStatus: Promise<void> | undefined;
  const tests: (string | null)[] = [];
  let testRefused = false;
  const writes: Write[] = [];
  const fetch = async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = new URL(String(input), 'http://localhost');
    const method = init?.method ?? 'GET';
    if (url.pathname === '/api/v1/admin/monitoring') {
      await heldStatus;
      return Response.json({ data: current });
    }
    if (url.pathname === '/api/v1/admin/monitoring/connection') {
      const body = typeof init?.body === 'string' ? JSON.parse(init.body) : undefined;
      writes.push({ method, body, ifMatch: new Headers(init?.headers).get('If-Match') });
      await held;
      if (refusal) return Response.json(refusal.body, { status: refusal.status });
      if (method === 'DELETE') {
        current = current.source === 'environment' ? { ...current, connection: null } : overview();
        return new Response(null, { status: 204 });
      }
      const { key: _key, version: _version, ...details } = body;
      const before = current.connection ?? connection();
      const stored = { ...before, ...(method === 'PUT' ? { enabled: true } : {}), ...details, version: NEXT };
      const on = (sends: boolean) => (stored.enabled && sends ? ON : OFF);
      current = overview({ source: 'admin', connection: stored, logs: on(stored.logs), metrics: on(stored.metrics) });
      return Response.json({ data: stored });
    }
    if (url.pathname === '/api/v1/admin/monitoring/test') {
      tests.push(new Headers(init?.headers).get('If-Match'));
      if (testRefused) return Response.json({ detail: 'this server runs another version of the connection', code: 'conflict' }, { status: 409 });
    }
    if (url.pathname === '/api/v1/admin/monitoring/test') return Response.json({ data: { accepted: true, answered_at: '2026-12-31T10:00:00Z' } });
    return Response.json({ detail: 'not found' }, { status: 404 });
  };
  globalThis.fetch = Object.assign(fetch, { preconnect: realFetch.preconnect });
  return {
    writes,
    refuse: (status: number, body: Record<string, unknown>) => { refusal = { status, body }; },
    tests,
    refuseTest: () => { testRefused = true; },
    accept: () => { refusal = undefined; },
    hold: () => {
      const { promise, resolve } = Promise.withResolvers<void>();
      held = promise;
      return resolve;
    },
    holdStatus: () => {
      const { promise, resolve } = Promise.withResolvers<void>();
      heldStatus = promise;
      return resolve;
    },
    become: (next: MonitoringOverview) => { current = next; },
  };
}

async function mount() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  client.setQueryData(sessionQuery.queryKey, profileFor('administrator'));
  const router = createRouter({
    routeTree,
    history: createMemoryHistory({ initialEntries: ['/integrations/monitoring'] }),
    context: { queryClient: client },
    origin: 'http://localhost',
  });
  await router.load();
  const host = document.createElement('div');
  document.body.append(host);
  const mounted = createRoot(host);
  await act(async () => {
    mounted.render(<QueryClientProvider client={client}><RouterProvider router={router} /></QueryClientProvider>);
  });
  return {
    refresh: () => act(async () => client.invalidateQueries({ queryKey: monitoringKeys.all })),
    [Symbol.asyncDispose]: () => act(async () => mounted.unmount()),
  };
}

const text = () => document.body.textContent ?? '';
async function until(check: () => boolean, what: string) {
  for (let i = 0; i < 100 && !check(); i++) await act(async () => new Promise((resolve) => setTimeout(resolve, 10)));
  if (!check()) throw new Error(`timed out waiting for ${what}: ${text()}`);
}
const shows = (words: string) => until(() => text().includes(words), words);

const dialog = () => document.querySelector<HTMLElement>('.ui-dlg');
const buttons = (within: ParentNode = document) => [...within.querySelectorAll<HTMLButtonElement>('button')].map((b) => b.textContent);
async function press(label: string, within: ParentNode = document) {
  const found = [...within.querySelectorAll<HTMLButtonElement>('button')].find((b) => b.textContent === label);
  if (!found) throw new Error(`no button ${label}: ${buttons(within).join(' | ')}`);
  await act(async () => found.click());
}
async function pressInDialog(label: string) {
  const open = dialog();
  if (!open) throw new Error('no dialog is open');
  await press(label, open);
}
function input(name: string): HTMLInputElement {
  const found = document.querySelector<HTMLInputElement>(`input[name="${name}"]`);
  if (!found) throw new Error(`no field ${name}`);
  return found;
}
async function type(name: string, value: string) {
  const field = input(name);
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(field, value);
    field.dispatchEvent(new Event('input', { bubbles: true }));
  });
}
async function fillIn() {
  await type('label', ' Production ');
  await type('address', ' https://otlp.example.com/otlp ');
  await type('header_name', 'Authorization');
  await type('key', 'Basic made-up-key');
}

test('connecting sends the details once, shows the connection and never the key', async () => {
  const api = fakeApi(overview());
  await using _page = await mount();
  await shows('Nothing is sent.');
  await press('Connect a monitoring service');
  await fillIn();
  await pressInDialog('Connect');
  await shows('KeySaved and hidden');
  expect(api.writes).toEqual([{
    method: 'PUT', ifMatch: null,
    body: { label: 'Production', address: 'https://otlp.example.com/otlp', header_name: 'Authorization', key: 'Basic made-up-key', logs: true, metrics: true },
  }]);
  await until(() => dialog() === null, 'the closed form');
  expect(text()).toContain('Production');
  expect(text()).toContain('https://otlp.example.com/otlp');
  expect(document.documentElement.outerHTML).not.toContain('made-up-key');
});

test('an empty form names what is missing and sends nothing', async () => {
  const api = fakeApi(overview());
  await using _page = await mount();
  await shows('Nothing is sent.');
  await press('Connect a monitoring service');
  await pressInDialog('Connect');
  await shows('Enter a name.');
  expect(text()).toContain('Enter the address.');
  expect(text()).toContain('Enter the header name.');
  expect(text()).toContain('Paste the key.');
  expect(api.writes).toEqual([]);
});

test('a header name that is not one is refused in plain words', async () => {
  const api = fakeApi(overview());
  await using _page = await mount();
  await shows('Nothing is sent.');
  await press('Connect a monitoring service');
  await fillIn();
  await type('header_name', 'Authorization: Basic');
  await pressInDialog('Connect');
  await shows('Enter only the name of the header, without a colon or spaces.');
  expect(api.writes).toEqual([]);
});

test('sending neither logs nor metrics is refused before it is sent', async () => {
  const api = fakeApi(overview());
  await using _page = await mount();
  await shows('Nothing is sent.');
  await press('Connect a monitoring service');
  await fillIn();
  for (const box of dialog()?.querySelectorAll<HTMLInputElement>('input[type="checkbox"]') ?? []) await act(async () => box.click());
  await pressInDialog('Connect');
  await shows('Send logs, metrics or both.');
  expect(api.writes).toEqual([]);
});

test.each([
  ['key_refused', 'key', 'The service refused the key. Check the key and the header name.'],
  ['not_found', 'address', 'The service has nothing at this address. Check the address.'],
  ['unreachable', 'address', "Sill can't reach the service. Check the address."],
])('a %s answer stands at the %s field, keeps what was typed and saves nothing', async (failure, field, sentence) => {
  const api = fakeApi(overview());
  api.refuse(422, { detail: 'the monitoring service did not accept the connection', code: 'validation', failure });
  await using _page = await mount();
  await shows('Nothing is sent.');
  await press('Connect a monitoring service');
  await fillIn();
  await pressInDialog('Connect');
  await shows(sentence);
  expect(text()).not.toContain('OTEL_EXPORTER');
  expect(text()).not.toContain('did not accept the connection');
  expect(input(field).getAttribute('aria-invalid')).toBe('true');
  expect(input('key').value).toBe('Basic made-up-key');
});

test('a failure that belongs to no field stands above the form', async () => {
  const api = fakeApi(overview());
  api.refuse(422, { detail: 'the monitoring service did not accept the connection', code: 'validation', failure: 'service_error' });
  await using _page = await mount();
  await shows('Nothing is sent.');
  await press('Connect a monitoring service');
  await fillIn();
  await pressInDialog('Connect');
  await shows('The service had an error of its own.');
  expect(dialog()?.querySelector('[role="alert"]')?.textContent).toBe('The service had an error of its own. Nothing was saved.');
});

test('a typed key is gone when the form is closed and opened again', async () => {
  fakeApi(overview());
  await using _page = await mount();
  await shows('Nothing is sent.');
  await press('Connect a monitoring service');
  await fillIn();
  await pressInDialog('Cancel');
  await until(() => dialog() === null, 'the closed form');
  await press('Connect a monitoring service');
  expect(input('key').value).toBe('');
  expect(input('address').value).toBe('');
});

test('a change keeps the saved key while address and header stay, and names the shown version', async () => {
  const api = fakeApi(connected());
  await using _page = await mount();
  await shows('KeySaved and hidden');
  await press('Change');
  expect(input('address').value).toBe('https://otlp.example.com/otlp');
  expect(input('key').value).toBe('');
  await type('label', 'Staging');
  await type('address', 'https://otlp.example.com/otlp/');
  await pressInDialog('Save');
  await shows('Staging');
  expect(api.writes).toEqual([{
    method: 'PUT', ifMatch: null,
    body: { label: 'Staging', address: 'https://otlp.example.com/otlp/', header_name: 'Authorization', logs: true, metrics: true, version: VERSION },
  }]);
});

test.each([['address', 'https://other.example.com'], ['header_name', 'X-Api-Key']])('a new %s asks for the key again', async (field, value) => {
  const api = fakeApi(connected());
  await using _page = await mount();
  await shows('KeySaved and hidden');
  await press('Change');
  expect(text()).toContain('Leave empty to keep the saved key.');
  await type(field, value);
  expect(text()).not.toContain('Leave empty to keep the saved key.');
  await pressInDialog('Save');
  await shows('Paste the key again. A saved key is never sent to another address or in another header.');
  expect(api.writes).toEqual([]);
});

test('sending turns off and on again with the shown version', async () => {
  const api = fakeApi(connected());
  await using _page = await mount();
  await shows('KeySaved and hidden');
  await press('Turn sending off');
  await shows('Sending is off. No logs or metrics leave this server.');
  expect(api.writes[0]).toEqual({ method: 'PATCH', ifMatch: `"${VERSION}"`, body: { enabled: false } });
  expect(buttons()).not.toContain('Send a test log');
  await press('Turn sending on');
  await until(() => buttons().includes('Turn sending off'), 'sending on');
  expect(api.writes[1]).toEqual({ method: 'PATCH', ifMatch: `"${NEXT}"`, body: { enabled: true } });
});

test('a service that refuses when sending is turned on is explained on the card', async () => {
  const api = fakeApi(overview({ source: 'admin', connection: connection({ enabled: false }) }));
  api.refuse(422, { detail: 'the monitoring service did not accept the connection', code: 'validation', failure: 'key_refused' });
  await using _page = await mount();
  await shows('Sending is off.');
  await press('Turn sending on');
  await shows('Sending stays off. The service refused the key. Check the key and the header name.');
});

test('a restored connection says why it is off', async () => {
  fakeApi(overview({ source: 'admin', connection: connection({ enabled: false, restored: true }) }));
  await using _page = await mount();
  await shows('Sending is off because this connection was restored from a backup.');
  expect(buttons()).toContain('Turn sending on');
});

test('a key that cannot be read is asked for, and sending cannot be turned on without it', async () => {
  const api = fakeApi(overview({ source: 'admin', connection: connection({ enabled: false, key: 'unreadable' }) }));
  await using _page = await mount();
  await shows("The saved key can't be read any more, so nothing is sent.");
  expect(buttons()).not.toContain('Turn sending on');
  await press('Enter the key again');
  expect(text()).not.toContain('Leave empty to keep the saved key.');
  await pressInDialog('Save');
  await shows('Paste the key.');
  expect(api.writes).toEqual([]);
});

test('removing asks first and then offers to connect again', async () => {
  const api = fakeApi(connected());
  await using _page = await mount();
  await shows('KeySaved and hidden');
  await press('Remove');
  await shows('Remove Production?');
  expect(api.writes).toEqual([]);
  await pressInDialog('Remove');
  await until(() => buttons().includes('Connect a monitoring service'), 'the empty page');
  expect(api.writes).toEqual([{ method: 'DELETE', ifMatch: `"${VERSION}"`, body: undefined }]);
});

test.each(['Change', 'Turn sending off', 'Remove'])('%s on a connection someone else changed shows the latest state', async (action) => {
  const api = fakeApi(connected());
  await using _page = await mount();
  await shows('KeySaved and hidden');
  api.refuse(409, { detail: 'the monitoring connection changed', code: 'conflict' });
  api.become(connected({ label: 'Changed by a colleague', version: NEXT }));
  await press(action);
  if (action !== 'Turn sending off') await pressInDialog(action === 'Change' ? 'Save' : 'Remove');
  await shows('Someone else changed this connection. The latest state is shown.');
  await shows('Changed by a colleague');
  await until(() => dialog() === null, 'the closed dialog');
});

test('the environment decides: no form, and a waiting connection can only be removed', async () => {
  fakeApi(overview({ logs: ON, metrics: ON, source: 'environment', connection: connection() }));
  await using _page = await mount();
  await shows("The server's environment decides where logs and metrics go.");
  expect(text()).toContain('This connection is not used while the environment decides.');
  expect(buttons()).toContain('Remove');
  for (const absent of ['Connect a monitoring service', 'Change', 'Turn sending off', 'Turn sending on']) expect(buttons()).not.toContain(absent);
});

test('removing a connection the environment overrules leaves the keyboard focus on the page', async () => {
  fakeApi(overview({ logs: ON, metrics: ON, source: 'environment', connection: connection() }));
  await using _page = await mount();
  await shows('This connection is not used while the environment decides.');
  await press('Remove');
  await pressInDialog('Remove');
  await until(() => document.activeElement?.textContent === "The server's environment decides where logs and metrics go.", 'the focus on the note');
});

test('a failure of a stored connection names no environment variable', async () => {
  fakeApi({ ...connected(), logs: { ...ON, failure: 'key_refused', last_failed_at: '2026-12-31T10:00:00Z' } });
  await using _page = await mount();
  await shows('The service refused the key. Check the key and the header name.');
  expect(text()).not.toContain('OTEL_EXPORTER');
});

const CHANGING = 'This server is still taking over the last change. Until then it may send to the earlier service, for a minute at most.';

test('right after a change the page says this server may still use the earlier service, and offers no test', async () => {
  const api = fakeApi({ ...connected(), up_to_date: false });
  await using page = await mount();
  await shows(CHANGING);
  expect(buttons()).not.toContain('Send a test log');
  api.become(connected());
  await page.refresh();
  await until(() => buttons().includes('Send a test log'), 'the test button');
  expect(text()).not.toContain(CHANGING);
});

test('a test log names the shown connection and a server that runs another one says so', async () => {
  const api = fakeApi(connected());
  await using _page = await mount();
  await shows('KeySaved and hidden');
  await press('Send a test log');
  await shows('The service accepted the test log.');
  expect(api.tests).toEqual([`"${VERSION}"`]);
  api.refuseTest();
  api.become({ ...connected(), up_to_date: false });
  await press('Send a test log');
  await shows(CHANGING);
  expect(text()).not.toContain('The service accepted the test log.');
});

test('sending is only said to have stopped once this server stopped', async () => {
  const api = fakeApi(overview({ logs: ON, metrics: ON, source: 'admin', connection: connection({ enabled: false }), up_to_date: false }));
  await using page = await mount();
  await shows(CHANGING);
  expect(text()).not.toContain('No logs or metrics leave this server.');
  api.become(overview({ source: 'admin', connection: connection({ enabled: false }) }));
  await page.refresh();
  await shows('Sending is off. No logs or metrics leave this server.');
});

test('after removing, nothing is only said to be sent once this server stopped', async () => {
  const api = fakeApi(overview({ logs: ON, metrics: ON, up_to_date: false }));
  await using page = await mount();
  await shows(CHANGING);
  expect(text()).not.toContain('Nothing is sent.');
  expect(buttons()).toContain('Connect a monitoring service');
  api.become(overview());
  await page.refresh();
  await shows('Nothing is sent.');
});

test('a server that took the connection over and still sends nothing points at its log', async () => {
  fakeApi({ ...connected({ metrics: false }), logs: OFF, metrics: OFF });
  await using _page = await mount();
  await shows("This server can't use the connection. Its log says why.");
});

test('a refused turn-on is forgotten once a corrected connection is saved', async () => {
  const api = fakeApi(overview({ source: 'admin', connection: connection({ enabled: false }) }));
  api.refuse(422, { detail: 'the monitoring service did not accept the connection', code: 'validation', failure: 'key_refused' });
  await using _page = await mount();
  await shows('Sending is off.');
  await press('Turn sending on');
  await shows('Sending stays off.');
  api.accept();
  await press('Change');
  await type('key', 'Basic corrected');
  await pressInDialog('Save');
  await until(() => buttons().includes('Turn sending off'), 'sending on');
  expect(text()).not.toContain('Sending stays off.');
});

test('the key field asks the browser for no saved password', async () => {
  fakeApi(overview());
  await using _page = await mount();
  await shows('Nothing is sent.');
  await press('Connect a monitoring service');
  expect(input('key').autocomplete).toBe('new-password');
});

test.each([['Connect', 'Escape'], ['Connect', 'outside'], ['Save', 'Escape'], ['Save', 'outside']])('%s keeps the form open during a save on %s and allows Escape after refusal', async (action, dismiss) => {
  const api = fakeApi(action === 'Connect' ? overview() : connected());
  await using _page = await mount();
  await shows(action === 'Connect' ? 'Nothing is sent.' : 'KeySaved and hidden');
  await press(action === 'Connect' ? 'Connect a monitoring service' : 'Change');
  if (action === 'Connect') await fillIn();
  api.refuse(422, { detail: 'the monitoring service did not accept the connection', code: 'validation', failure: 'key_refused' });
  const answer = api.hold();
  await pressInDialog(action);
  await until(() => api.writes.length === 1, 'the pending save');
  await pressInDialog('Cancel');
  expect(dialog()).not.toBeNull();
  if (dismiss === 'Escape') await act(async () => dialog()?.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true })));
  expect(dialog()).not.toBeNull();
  const backdrop = document.querySelector<HTMLElement>('.ui-scrim');
  if (!backdrop) throw new Error('no dialog backdrop');
  if (dismiss === 'outside') await act(async () => {
    backdrop.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true, pointerType: 'mouse', button: 0 }));
    backdrop.dispatchEvent(new PointerEvent('pointerup', { bubbles: true, pointerType: 'mouse', button: 0 }));
    backdrop.dispatchEvent(new MouseEvent('mousedown', { bubbles: true, button: 0 }));
    backdrop.dispatchEvent(new MouseEvent('mouseup', { bubbles: true, button: 0 }));
    backdrop.click();
  });
  expect(dialog()).not.toBeNull();
  await act(async () => answer());
  await shows('The service refused the key. Check the key and the header name.');
  expect(dialog()?.textContent).toContain('The service refused the key.');
  await act(async () => dialog()?.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true })));
  await until(() => dialog() === null, 'the closed form after refusal');
});

test('a saved form can be closed while the page still waits for the new status', async () => {
  const api = fakeApi(connected());
  await using _page = await mount();
  await shows('KeySaved and hidden');
  await press('Change');
  const status = api.holdStatus();
  const answer = api.hold();
  await pressInDialog('Save');
  await until(() => api.writes.length === 1, 'the pending save');
  await act(async () => answer());
  await act(async () => dialog()?.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true })));
  await until(() => dialog() === null, 'the closed form');
  await act(async () => status());
});

test('the keyboard focus goes on to the new card after connecting and after removing', async () => {
  fakeApi(overview());
  await using _page = await mount();
  await shows('Nothing is sent.');
  await press('Connect a monitoring service');
  await fillIn();
  await pressInDialog('Connect');
  await until(() => document.activeElement?.textContent === 'Turn sending off', 'the focus on the connection');
  await press('Remove');
  await pressInDialog('Remove');
  await until(() => document.activeElement?.textContent === 'Connect a monitoring service', 'the focus on the button to connect');
});

test('the answer to a test log goes away with the connection it was sent over', async () => {
  const api = fakeApi(connected());
  await using page = await mount();
  await shows('KeySaved and hidden');
  await press('Send a test log');
  await shows('The service accepted the test log.');
  api.become(connected({ address: 'https://other.example.com', version: NEXT }));
  await page.refresh();
  await shows('https://other.example.com');
  expect(text()).not.toContain('The service accepted the test log.');
});

test('an unreadable key only says nothing is sent after this server takes over', async () => {
  const state = overview({ source: 'admin', connection: connection({ key: 'unreadable' }), up_to_date: false });
  const api = fakeApi(state);
  await using page = await mount();
  await shows(CHANGING);
  expect(text()).toContain("The saved key can't be read any more. Enter the key again to continue.");
  expect(text()).not.toContain('so nothing is sent');
  api.become({ ...state, up_to_date: true });
  await page.refresh();
  await shows("The saved key can't be read any more, so nothing is sent. Enter the key again to continue.");
});

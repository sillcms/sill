/// <reference types="bun" />
import './test-dom';
import { afterEach, expect, jest, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRouter, RouterProvider } from '@tanstack/react-router';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { type Profile, sessionQuery } from './api';
import { monitoringFailureText, monitoringKeys, type MonitoringFailure, type MonitoringOverview } from './monitoring';
import { routeTree } from './routeTree.gen';
import { profileFor } from './test-capabilities';

// The real route tree mounts the shell, which opens the admin event stream; this one never connects.
class SilentEventSource {
  addEventListener() {}
  close() {}
}
Object.assign(globalThis, { EventSource: SilentEventSource });

const realFetch = globalThis.fetch;
afterEach(() => {
  jest.useRealTimers();
  globalThis.fetch = realFetch;
  document.body.innerHTML = '';
  Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
});

type Call = { method: string; path: string };
type Answer = { accepted: true } | { accepted: false; failure: MonitoringFailure };

function signal(over: Partial<MonitoringOverview['logs']> = {}): MonitoringOverview['logs'] {
  return { on: true, host: 'otlp.example.com:4318', last_accepted_at: null, last_failed_at: null, failure: '', ...over };
}

function status(logs: MonitoringOverview['logs'], metrics: MonitoringOverview['metrics']): MonitoringOverview {
  return { logs, metrics, source: logs.on || metrics.on ? 'environment' : '', connection: null, up_to_date: true };
}

function fakeApi(start: MonitoringOverview, testAnswer: Answer | undefined = undefined) {
  let current = start;
  let down = false;
  let stalled: Promise<void> | undefined;
  const calls: Call[] = [];
  const fetch = async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = new URL(String(input), 'http://localhost');
    const method = init?.method ?? 'GET';
    calls.push({ method, path: url.pathname });
    if (url.pathname === '/api/v1/admin/monitoring') await stalled;
    if (url.pathname === '/api/v1/admin/monitoring') return down ? Response.json({ detail: 'internal error' }, { status: 500 }) : Response.json({ data: current });
    if (url.pathname === '/api/v1/admin/monitoring/test' && method === 'POST') {
      // Late like the service: the button is already busy when the answer arrives.
      await new Promise((resolve) => setTimeout(resolve, 30));
      const answer = testAnswer ?? { accepted: true as const };
      if (answer.accepted) {
        current = { ...current, logs: { ...current.logs, last_accepted_at: '2026-12-19T10:00:00Z', failure: '' } };
      } else {
        current = { ...current, logs: { ...current.logs, last_failed_at: '2026-12-19T10:00:01Z', failure: answer.failure } };
      }
      return Response.json({ data: { ...answer, answered_at: '2026-12-19T10:00:01.1231Z' } });
    }
    if (url.pathname === '/api/v1/admin/integrations') {
      return Response.json({ data: { items: [], counts: { total: 0, connected: 0, attention: 0, not_connected: 0 }, webhooks: { endpoints: 0, off: 0 } } });
    }
    return Response.json({ detail: 'not found' }, { status: 404 });
  };
  globalThis.fetch = Object.assign(fetch, { preconnect: realFetch.preconnect });
  return {
    calls,
    goDown: () => { down = true; },
    stallStatus: () => {
      const { promise, resolve } = Promise.withResolvers<void>();
      stalled = promise;
      return resolve;
    },
    refuseLogs: () => { current = { ...current, logs: { ...current.logs, last_failed_at: '2026-12-19T10:06:00Z', failure: 'timeout' } }; },
    acceptLogs: (at: string) => { current = { ...current, logs: { ...current.logs, last_accepted_at: at, failure: '' } }; },
    sent: (method: string, path: string) => calls.filter((call) => call.method === method && call.path === `/api/v1/admin${path}`),
  };
}

async function mount(role: Profile['role'], path = '/integrations/monitoring') {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  client.setQueryData(sessionQuery.queryKey, profileFor(role));
  const router = createRouter({
    routeTree,
    history: createMemoryHistory({ initialEntries: [path] }),
    context: { queryClient: client },
    origin: 'http://localhost',
  });
  await router.load();
  const host = document.createElement('div');
  document.body.append(host);
  const mounted = createRoot(host);
  await act(async () => {
    mounted.render(
      <QueryClientProvider client={client}>
        <RouterProvider router={router} />
      </QueryClientProvider>,
    );
  });
  return { client, host, unmount: () => act(async () => mounted.unmount()) };
}

async function until(check: () => boolean, what: string) {
  for (let i = 0; i < 100 && !check(); i++) await act(async () => new Promise((resolve) => setTimeout(resolve, 10)));
  if (!check()) throw new Error(`timed out waiting for ${what}: ${document.body.textContent}`);
}

function find<E extends Element>(selector: string, label: string): E {
  const found = [...document.querySelectorAll<E>(selector)].find((el) => el.textContent === label);
  if (!found) throw new Error(`no ${label}: ${document.body.textContent}`);
  return found;
}
async function click(el: Element) {
  await act(async () => {
    if (el instanceof HTMLElement) el.click();
  });
}
const text = () => document.body.textContent ?? '';

test.each([
  ['key_refused', 'The service refused the key. Check the key in OTEL_EXPORTER_OTLP_HEADERS.', 'The service refused the key. Check the key and the header name.'],
  ['not_found', 'The service has nothing at this address. Check OTEL_EXPORTER_OTLP_ENDPOINT.', 'The service has nothing at this address. Check the address.'],
  ['rejected', 'The service refused the data.', 'The service refused the data.'],
  ['rate_limited', 'The service gets more than it allows.', 'The service gets more than it allows.'],
  ['service_error', 'The service had an error of its own.', 'The service had an error of its own.'],
  ['unreachable', "Sill can't reach the service.", "Sill can't reach the service. Check the address."],
  ['certificate', "Sill doesn't trust the service's certificate.", "Sill doesn't trust the service's certificate."],
  ['timeout', "The service didn't answer in time.", "The service didn't answer in time."],
] as const)('the sentences for %s are those of the monitoring guide', (code, environment, connection) => {
  expect(monitoringFailureText(code, 'environment')).toBe(environment);
  expect(monitoringFailureText(code, 'admin')).toBe(connection);
});

test('an accepted signal shows accepted, its host and the last accepted time', async () => {
  fakeApi(status(signal({ last_accepted_at: '2026-12-19T09:30:00Z' }), signal({ host: 'metrics.example.com:4318' })));
  const page = await mount('administrator');
  try {
    await until(() => text().includes('Waiting for the first answer'), 'the status rows');
    expect(text()).toContain('Send Sill\'s logs and metrics to the monitoring service you use.');
    expect(text().match(/Each server keeps its own status\./g)).toHaveLength(1);
    expect(text()).toContain('Accepted');
    expect(text()).toContain('otlp.example.com:4318');
    expect(text()).toContain('metrics.example.com:4318');
    expect(text()).toContain('Last accepted');
    expect(document.querySelector('time[datetime="2026-12-19T09:30:00Z"]')).not.toBeNull();
    expect(find('button', 'Send a test log')).toBeDefined();
    expect(document.querySelector('nav[aria-label="Breadcrumb"]')?.textContent).toContain('IntegrationsMonitoring');
  } finally {
    await page.unmount();
  }
});

test('a failed signal shows not accepted and the fixed sentence for its code', async () => {
  fakeApi(status(signal({ failure: 'certificate', last_failed_at: '2026-12-19T09:31:00Z' }), signal({ on: false, host: '' })));
  const page = await mount('administrator');
  try {
    await until(() => text().includes("Sill doesn't trust the service's certificate."), 'the failure');
    expect(text()).toContain('Not accepted');
    expect(text()).toContain('Off');
    expect(text()).not.toContain('No address.');
    expect(text()).not.toContain('No answer accepted yet.');
    expect(text()).not.toContain('The service had an error of its own.');
  } finally {
    await page.unmount();
  }
});

test('with nothing connected the page offers to connect and links the logging guide', async () => {
  fakeApi(status(signal({ on: false, host: '' }), signal({ on: false, host: '' })));
  const page = await mount('administrator');
  try {
    await until(() => text().includes('Nothing is sent. Connect the monitoring service you use.'), 'the empty state');
    const link = [...document.querySelectorAll('a')].find((a) => a.textContent === 'Logging guide');
    expect(link?.getAttribute('href')).toBe('https://github.com/sillcms/sill/blob/main/docs/guides/logging.md');
    expect(link?.getAttribute('target')).toBe('_blank');
    expect(link?.getAttribute('rel')).toBe('noreferrer');
    expect(text()).not.toContain('Send a test log');
    expect(text().match(/Each server keeps its own status\./g)).toHaveLength(1);
  } finally {
    await page.unmount();
  }
});


test('the status refetches after ten seconds on the visible page', async () => {
  jest.useFakeTimers();
  const api = fakeApi(status(signal(), signal()));
  const page = await mount('administrator');
  try {
    await act(async () => Promise.resolve());
    expect(api.sent('GET', '/monitoring')).toHaveLength(1);
    await act(async () => {
      jest.advanceTimersByTime(9_999);
      await Promise.resolve();
    });
    expect(api.sent('GET', '/monitoring')).toHaveLength(1);
    await act(async () => {
      jest.advanceTimersByTime(1);
      await Promise.resolve();
    });
    expect(api.sent('GET', '/monitoring')).toHaveLength(2);
  } finally {
    await page.unmount();
  }
});

test('a failed refresh says so and keeps the rows, the button and its focus', async () => {
  const api = fakeApi(status(signal({ last_accepted_at: '2026-12-19T09:30:00Z' }), signal()));
  const page = await mount('administrator');
  try {
    await until(() => text().includes('Last accepted'), 'the rows');
    const button = find<HTMLButtonElement>('button', 'Send a test log');
    button.focus();
    api.goDown();
    // The test log refreshes the status when it is answered.
    await click(button);
    await until(() => text().includes('Could not load the monitoring status.'), 'the failed refresh');
    expect(text()).toContain('Last accepted');
    expect(document.activeElement).toBe(button);
  } finally {
    await page.unmount();
  }
});

test('a failed refresh says so while both signals are off', async () => {
  const api = fakeApi(status(signal({ on: false, host: '' }), signal({ on: false, host: '' })));
  const page = await mount('administrator');
  try {
    await until(() => text().includes('Nothing is sent.'), 'the empty state');
    api.goDown();
    await act(async () => page.client.invalidateQueries({ queryKey: monitoringKeys.all }));
    await until(() => text().includes('Could not load the monitoring status.'), 'the failed refresh');
    expect(text()).toContain('Nothing is sent.');
  } finally {
    await page.unmount();
  }
});

test('an editor without integrations:manage sees the same kind of empty state and sends no monitoring request', async () => {
  const api = fakeApi(status(signal(), signal()));
  const page = await mount('editor');
  try {
    await until(() => text().includes('Your role cannot view monitoring'), 'the empty state');
    expect(api.sent('GET', '/monitoring')).toEqual([]);
    expect(text()).not.toContain('Send a test log');
  } finally {
    await page.unmount();
  }
});

test('an accepted test announces where to search, keeps the focus and refreshes the status', async () => {
  const api = fakeApi(status(signal(), signal({ host: 'metrics.example.com:4318' })));
  const page = await mount('administrator');
  try {
    await until(() => [...document.querySelectorAll('button')].some((b) => b.textContent === 'Send a test log'), 'the test button');
    const button = find<HTMLButtonElement>('button', 'Send a test log');
    button.focus();
    Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: false });
    try {
      button.click();
      for (let i = 0; i < 100 && !text().includes('The service accepted the test log.'); i++) await new Promise((resolve) => setTimeout(resolve, 10));
    } finally {
      Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
    }
    expect(text()).toContain('The service accepted the test log. Search for "Test log from Sill".');
    expect(document.activeElement).toBe(button);
    expect(api.sent('POST', '/monitoring/test')).toHaveLength(1);
    await until(() => document.querySelector('time[datetime="2026-12-19T10:00:00Z"]') !== null, 'the refreshed status');
    const region = [...document.querySelectorAll('[role="status"]')].find((el) => el.textContent?.includes('The service accepted the test log.'));
    expect(region).toBeDefined();
  } finally {
    await page.unmount();
  }
});

test('a refused test announces the fixed failure sentence', async () => {
  fakeApi(status(signal(), signal()), { accepted: false, failure: 'key_refused' });
  const page = await mount('administrator');
  try {
    await until(() => [...document.querySelectorAll('button')].some((b) => b.textContent === 'Send a test log'), 'the test button');
    await click(find('button', 'Send a test log'));
    await until(() => text().includes('The test log was not accepted.'), 'the refusal');
    await until(() => text().includes('Not accepted'), 'the refreshed status');
    expect(text().match(/The service refused the key\./g)).toHaveLength(1);
    const region = [...document.querySelectorAll('[role="status"]')].find((el) => el.textContent?.includes('The test log was not accepted.'));
    expect(region).toBeDefined();
  } finally {
    await page.unmount();
  }
});

test('a refused test goes away once the service accepts logs again', async () => {
  const api = fakeApi(status(signal({ last_accepted_at: '2026-12-19T09:30:00Z' }), signal()), { accepted: false, failure: 'key_refused' });
  const page = await mount('administrator');
  try {
    await until(() => text().includes('Last accepted'), 'the rows');
    await click(find('button', 'Send a test log'));
    await until(() => text().includes('Not accepted'), 'the refusal');
    expect(text()).toContain('The test log was not accepted.');
    api.acceptLogs('2026-12-19T10:05:00Z');
    await act(async () => page.client.invalidateQueries({ queryKey: monitoringKeys.all }));
    await until(() => document.querySelector('time[datetime="2026-12-19T10:05:00Z"]') !== null, 'the recovery');
    expect(text()).not.toContain('The test log was not accepted.');
    api.refuseLogs();
    await act(async () => page.client.invalidateQueries({ queryKey: monitoringKeys.all }));
    await until(() => text().includes("The service didn't answer in time."), 'a later failure');
    expect(text()).not.toContain('The test log was not accepted.');
  } finally {
    await page.unmount();
  }
});

test('the answer does not wait for the status, and a recovery meanwhile counts', async () => {
  const api = fakeApi(status(signal({ last_accepted_at: '2026-12-19T09:30:00Z' }), signal()), { accepted: false, failure: 'key_refused' });
  const page = await mount('administrator');
  try {
    await until(() => text().includes('Last accepted'), 'the rows');
    const release = api.stallStatus();
    await click(find('button', 'Send a test log'));
    await until(() => text().includes('The test log was not accepted.'), 'the answer');
    expect(find('button', 'Send a test log').getAttribute('aria-disabled')).not.toBe('true');
    api.acceptLogs('2026-12-19T10:00:01.1239Z');
    release();
    await until(() => document.querySelector('time[datetime="2026-12-19T10:00:01.1239Z"]') !== null, 'the recovery');
    expect(text()).not.toContain('The test log was not accepted.');
  } finally {
    await page.unmount();
  }
});

test('a fresh refusal stays when a log was accepted just before it', async () => {
  fakeApi(status(signal({ last_accepted_at: '2026-12-19T10:00:01.12305Z' }), signal()), { accepted: false, failure: 'key_refused' });
  const page = await mount('administrator');
  try {
    await until(() => text().includes('Last accepted'), 'the rows');
    await click(find('button', 'Send a test log'));
    await until(() => text().includes('Not accepted'), 'the refreshed status');
    expect(text()).toContain('The test log was not accepted.');
  } finally {
    await page.unmount();
  }
});

test('the test button is only on a logs row that is on', async () => {
  fakeApi(status(signal({ on: false, host: '' }), signal({ host: 'metrics.example.com:4318' })));
  const page = await mount('administrator');
  try {
    await until(() => document.querySelector('bdi') !== null, 'the rows');
    expect([...document.querySelectorAll('button')].some((b) => b.textContent === 'Send a test log')).toBe(false);
  } finally {
    await page.unmount();
  }
});

test('the integrations directory links monitoring only for integrations:manage', async () => {
  const api = fakeApi(status(signal(), signal()));
  let page = await mount('administrator', '/integrations');
  try {
    await until(() => text().includes('Monitoring'), 'the monitoring card');
    const link = [...document.querySelectorAll('a')].find((a) => a.textContent === 'Open monitoring');
    expect(link?.getAttribute('href')).toBe('/integrations/monitoring');
  } finally {
    await page.unmount();
  }
  document.body.innerHTML = '';
  page = await mount('editor', '/integrations');
  try {
    await until(() => text().includes('Refresh directory'), 'the integrations page');
    expect(text()).not.toContain('Open monitoring');
    expect(api.sent('GET', '/monitoring')).toEqual([]);
  } finally {
    await page.unmount();
  }
});

/// <reference types="bun" />
import { capabilitiesFor, editsOwnPublished } from './test-capabilities';
import './test-dom';
import { afterEach, expect, test } from 'bun:test';
import { QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRouter, RouterProvider } from '@tanstack/react-router';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { type Profile, sessionQuery } from './api';
import { createQueryClient } from './query-client';
import { routeTree } from './routeTree.gen';
import { Toasts } from './Toasts';
import type { DeliveryDetail, Webhook } from './webhooks';

// The real route tree mounts the shell, which opens the admin event stream; this one never connects.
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

const profile = (role: Profile['role']): Profile => ({
  id: 'u1', email: 'a@example.com', name: 'Admin', role, created_at: '2026-01-01T00:00:00Z', updated_at: '2026-01-01T00:00:00Z',
  display_name: '', time_zone: '', theme: 'system', avatar_media_id: null, avatar_url: null, email_managed_by: null,
  password_change_due: false, password_age_days: null, can_publish: true, capabilities: capabilitiesFor(role), edits_own_published: editsOwnPublished(role),
});

const hook: Webhook = {
  id: '00000000-0000-4000-8000-000000000001', name: 'Search index', url: 'https://hooks.example.test/in', events: ['entry.published'], languages: [],
  enabled: true, disabled_at: null, disabled_reason: '', waiting: 0, created_at: '2026-12-01T00:00:00Z', last_status: 200, last_error: '',
  last_delivery_at: '2026-12-02T00:00:00Z', last_duration_ms: 184, previous_secret_expires_at: null,
};
const delivery: DeliveryDetail = {
  id: 7, endpoint_id: hook.id, event: 'entry.published', status: 'failed', attempts: 10, status_code: 500, error: 'webhook returned 500',
  duration_ms: 1250, last_attempt_at: '2026-12-02T00:00:00Z', created_at: '2026-12-02T00:00:00Z',
  payload: { slug: 'hello' }, response_body: '<img src=x id="from-receiver">',
};

type Call = { method: string; path: string; body: unknown };

function fakeApi(answers: Record<string, unknown>) {
  const calls: Call[] = [];
  const fetch = async (input: RequestInfo | URL, init?: RequestInit) => {
    const { pathname } = new URL(String(input), 'http://localhost');
    const path = pathname.replace('/api/v1/admin', '');
    const method = init?.method ?? 'GET';
    calls.push({ method, path, body: typeof init?.body === 'string' ? JSON.parse(init.body) : undefined });
    const key = `${method} ${path}`;
    const answer = answers[key];
    if (answer instanceof Response) return answer.clone();
    return key in answers ? Response.json({ data: answers[key] }) : Response.json({ detail: 'not found' }, { status: 404 });
  };
  globalThis.fetch = Object.assign(fetch, { preconnect: realFetch.preconnect });
  return { writes: () => calls.filter((c) => c.method !== 'GET') };
}

async function mount(role: Profile['role'], search = '', without?: string) {
  const client = createQueryClient();
  const session = profile(role);
  client.setQueryData(sessionQuery.queryKey, { ...session, capabilities: session.capabilities.filter((capability) => capability !== without) });
  const router = createRouter({ routeTree, history: createMemoryHistory({ initialEntries: [`/integrations/webhooks${search}`] }), context: { queryClient: client }, origin: 'http://localhost' });
  await router.load();
  const host = document.createElement('div');
  document.body.append(host);
  const mounted = createRoot(host);
  await act(async () => mounted.render(<QueryClientProvider client={client}><RouterProvider router={router} /><Toasts /></QueryClientProvider>));
  return { unmount: () => act(async () => mounted.unmount()) };
}

const text = () => document.body.textContent ?? '';
async function until(check: () => boolean, what: string) {
  for (let i = 0; i < 100 && !check(); i++) await act(async () => new Promise((resolve) => setTimeout(resolve, 10)));
  if (!check()) throw new Error(`timed out waiting for ${what}: ${text()}`);
}
const find = (label: string) => [...document.querySelectorAll<HTMLElement>('button, [role="menuitem"]')].find((b) => (b.getAttribute('aria-label') ?? b.textContent) === label);
async function press(label: string) {
  await until(() => find(label) !== undefined, `the ${label} button`);
  await act(async () => find(label)?.click());
}
async function type(name: string, value: string) {
  const input = document.querySelector<HTMLInputElement>(`input[name="${name}"]`);
  if (!input) throw new Error(`no ${name} input`);
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(input, value);
    input.dispatchEvent(new Event('input', { bubbles: true }));
  });
}

test('an editor sees the endpoints and no way to change them', async () => {
  fakeApi({ 'GET /webhooks': [{ ...hook, enabled: false, disabled_reason: 'failures', waiting: 3 }] });
  const page = await mount('editor');
  try {
    await until(() => text().includes('Search index'), 'the endpoint');
    expect(text()).toContain('Off after failures');
    expect(text()).toContain('3 events waiting');
    expect(find('Add endpoint')).toBeUndefined();
    expect(find('Turn on…')).toBeUndefined();
    await press('Actions for Search index');
    await until(() => find('View deliveries') !== undefined, 'the menu');
    expect(document.querySelectorAll('[role="menuitem"]')).toHaveLength(1);
  } finally {
    await page.unmount();
  }
});

test('a new endpoint shows the secret the server made, until Done', async () => {
  const secret = 'made-by-the-server';
  const api = fakeApi({ 'GET /webhooks': [], 'POST /webhooks': { ...hook, secret } });
  const page = await mount('administrator');
  try {
    await press('Add endpoint');
    await until(() => document.querySelector('input[name="url"]') !== null, 'the form');
    await type('url', 'http://hooks.example.test/in');
    await act(async () => document.querySelector<HTMLFormElement>('#webhook-form')?.requestSubmit());
    await until(() => text().includes('Enter an absolute HTTPS URL'), 'the address error');
    expect(api.writes()).toEqual([]);
    await type('url', hook.url);
    await act(async () => document.querySelector<HTMLFormElement>('#webhook-form')?.requestSubmit());
    const shown = () => [...document.querySelectorAll('input')].some((i) => i.value === secret);
    await until(shown, 'the secret');
    expect(api.writes()).toEqual([{ method: 'POST', path: '/webhooks', body: { name: '', url: hook.url, events: ['entry.published'], languages: [] } }]);
    await act(async () => document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true })));
    expect(shown()).toBe(true);
    await press('Done');
    await until(() => !shown(), 'the secret to go');
  } finally {
    await page.unmount();
  }
});

test('turning on an endpoint always asks about the waiting events, and names no number', async () => {
  for (const [waiting, choice, send] of [[0, 'Turn on without them', false], [2, 'Turn on and send them', true]] as const) {
    const api = fakeApi({ 'GET /webhooks': [{ ...hook, enabled: false, disabled_reason: 'manual', waiting }], [`POST /webhooks/${hook.id}/enable`]: hook });
    const page = await mount('administrator');
    try {
      await press('Turn on…');
      expect(api.writes()).toEqual([]);
      const dialog = () => document.querySelector('[role="alertdialog"]');
      await until(() => dialog() !== null, 'the question');
      expect(dialog()?.textContent).not.toMatch(/\d/);
      await press(choice);
      await until(() => dialog() === null, 'the dialog to close');
      expect(api.writes()).toEqual([{ method: 'POST', path: `/webhooks/${hook.id}/enable`, body: { send_waiting: send } }]);
      await until(() => text().includes('Endpoint turned on.'), 'the message');
      expect([...document.querySelectorAll('.ui-toast-text')].map((message) => message.textContent)).toEqual(['Endpoint turned on.']);
    } finally {
      await page.unmount();
      document.body.innerHTML = '';
    }
  }
});

test('a test event that was dropped ends the wait for its result', async () => {
  fakeApi({
    'GET /webhooks': [hook], [`POST /webhooks/${hook.id}/test`]: { ...delivery, event: 'webhook.test', status: 'pending' },
    'GET /webhooks/deliveries/7': { ...delivery, event: 'webhook.test', status: 'dropped' },
  });
  const page = await mount('administrator');
  try {
    await press('Actions for Search index');
    await press('Send a test event…');
    await press('Send test event');
    await until(() => find('Send another') !== undefined, 'the result');
    expect(text()).toContain('Not sent');
  } finally {
    await page.unmount();
  }
});

test('a refused test or resend says why, and any other failure does not quote the server', async () => {
  const waiting = 'as many as may wait are already waiting';
  for (const [status, reason] of [[409, `: ${waiting}.`], [500, '.']] as const) {
    const refused = Response.json({ detail: waiting }, { status });
    fakeApi({
      'GET /webhooks': [hook], 'GET /webhooks/deliveries': [delivery], 'GET /webhooks/deliveries/7': delivery,
      [`POST /webhooks/${hook.id}/test`]: refused, 'POST /webhooks/deliveries/7/retry': refused,
    });
    const toasts = () => [...document.querySelectorAll('.ui-toast-text')].map((message) => message.textContent);
    for (const [search, steps, message] of [
      ['', ['Actions for Search index', 'Send a test event…', 'Send test event'], 'Could not send a test event'],
      ['?view=deliveries&delivery=7', ['Send again'], 'Could not send this delivery again'],
    ] as const) {
      const page = await mount('administrator', search);
      try {
        for (const step of steps) await press(step);
        await until(() => toasts().includes(message + reason), `“${message}${reason}”`);
      } finally {
        await page.unmount();
        document.body.innerHTML = '';
      }
    }
  }
});

test('the old secret can be stopped only while it signs', async () => {
  const path = `/webhooks/${hook.id}/previous-secret`;
  for (const until24h of [null, '2026-12-03T00:00:00Z']) {
    const api = fakeApi({ 'GET /webhooks': [{ ...hook, previous_secret_expires_at: until24h }], [`DELETE ${path}`]: null });
    const page = await mount('administrator');
    try {
      await press('Actions for Search index');
      await until(() => find('Change the signing secret…') !== undefined, 'the menu');
      expect(find('Stop using the old secret…') !== undefined).toBe(until24h !== null);
      if (!until24h) continue;
      await press('Stop using the old secret…');
      await until(() => text().includes('Stop using the old secret?'), 'the question');
      expect(api.writes()).toEqual([]);
      await press('Stop using it');
      await until(() => api.writes().length === 1, 'the request');
      expect(api.writes()[0]).toEqual({ method: 'DELETE', path, body: undefined });
      await until(() => !text().includes('Stop using the old secret?'), 'the dialog to close');
    } finally {
      await page.unmount();
      document.body.innerHTML = '';
    }
  }
});

test('sending again needs the entry capabilities the API asks for', async () => {
  for (const without of ['entries:read', 'entries:edit_any', undefined]) {
    fakeApi({ 'GET /webhooks': [hook], 'GET /webhooks/deliveries': [delivery], 'GET /webhooks/deliveries/7': delivery });
    const page = await mount('administrator', '?view=deliveries&delivery=7', without);
    try {
      await until(() => text().includes('Payload sent'), 'the delivery');
      expect(find('Send again') !== undefined).toBe(without === undefined);
    } finally {
      await page.unmount();
    }
    document.body.innerHTML = '';
  }
});

test('a delivery shows the response as text, and only a manager can send it again', async () => {
  for (const role of ['administrator', 'editor'] as const) {
    fakeApi({
      'GET /webhooks': [hook], 'GET /webhooks/deliveries': [delivery],
      'GET /webhooks/deliveries/7': role === 'editor' ? { ...delivery, response_body: null } : delivery,
    });
    const page = await mount(role, '?view=deliveries');
    try {
      await press('entry.published');
      await until(() => text().includes('Payload sent'), 'the delivery');
      expect(text()).toContain('"slug": "hello"');
      expect(document.querySelector('#from-receiver')).toBeNull();
      expect(text().includes(delivery.response_body ?? '')).toBe(role === 'administrator');
      expect(find('Send again') !== undefined).toBe(role === 'administrator');
    } finally {
      await page.unmount();
    }
    document.body.innerHTML = '';
  }
});

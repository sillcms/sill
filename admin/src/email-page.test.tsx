/// <reference types="bun" />
import { capabilitiesFor, editsOwnPublished } from './test-capabilities';
import './test-dom';
import { afterEach, expect, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRouter, RouterProvider } from '@tanstack/react-router';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { z } from 'zod';
import { type Profile, sessionQuery } from './api';
import type { EmailFailure, EmailMail, EmailSettings } from './email';
import { routeTree } from './routeTree.gen';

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

function profile(role: Profile['role']): Profile {
  return {
    id: 'u1', email: 'me@example.com', name: 'Admin', role, created_at: '2026-01-01T00:00:00Z', updated_at: '2026-01-01T00:00:00Z',
    display_name: '', time_zone: '', theme: 'system', avatar_media_id: null, avatar_url: null, email_managed_by: null,
    password_change_due: false, password_age_days: null, can_publish: true, capabilities: capabilitiesFor(role), edits_own_published: editsOwnPublished(role),
  };
}

const settings: EmailSettings = {
  driver: 'smtp', default_name: 'Sill', default_address: 'noreply@env.example', sender_name: '', sender_address: '', reply_to: '', dkim_selector: '', domain_check: null, sender_refusal: null, updated_at: '1970-01-01T00:00:00Z',
};
const mails: EmailMail[] = [
  { key: 'password_reset', name: 'Password reset', description: 'The link.', always: true, enabled: true },
  { key: 'token.expiring', name: 'API token expires soon', description: 'A reminder.', always: false, enabled: true },
  { key: 'invite.renewal_requested', name: 'New invite requested', description: 'An answer.', always: false, enabled: false },
];

const EventsBody = z.object({ events: z.record(z.string(), z.boolean()) });

type Call = { method: string; path: string; body: unknown };
type Answers = { settings?: EmailSettings; now?: () => EmailSettings; failures?: EmailFailure[]; put?: (values: unknown) => Response | Promise<Response>; test?: () => Response; events?: (on: Record<string, boolean>) => Response | Promise<Response>; list?: () => Response; mailList?: () => Response };

function fakeApi(answers: Answers = {}) {
  let saved = answers.settings ?? settings;
  const calls: Call[] = [];
  const fetch = async (input: RequestInfo | URL, init?: RequestInit) => {
    const path = new URL(String(input), 'http://localhost').pathname.replace('/api/v1/admin', '');
    const method = init?.method ?? 'GET';
    const body: unknown = typeof init?.body === 'string' ? JSON.parse(init.body) : undefined;
    calls.push({ method, path, body });
    switch (`${method} ${path}`) {
      case 'GET /integrations/email': return Response.json({ data: answers.now?.() ?? saved });
      case 'PUT /integrations/email':
        if (answers.put) return answers.put(body);
        saved = { ...saved, ...(typeof body === 'object' ? body : {}) };
        return Response.json({ data: saved });
      case 'GET /integrations/email/events': return answers.mailList?.() ?? Response.json({ data: mails });
      case 'PUT /integrations/email/events': return answers.events?.(EventsBody.parse(body).events) ?? Response.json({ data: mails });
      case 'GET /integrations/email/previews':
        return Response.json({ data: [{ key: 'password_reset', name: 'Password reset', lang: 'en', subject: 'Reset your password', text: '<b>Open</b> this link' }] });
      case 'GET /integrations/email/failures': return answers.list?.() ?? Response.json({ data: answers.failures ?? [] });
      case 'POST /integrations/email/test': return answers.test?.() ?? Response.json({ data: { sent: true, to: 'me@example.com', reason: '' } });
      case 'POST /integrations/email/domain/check': {
        const domain_check = { domain: 'env.example', selector: '', checked_at: '2026-12-24T10:00:00Z', records: [
          { type: 'SPF' as const, name: 'env.example', status: 'missing' as const, message: 'Add a TXT record.', found: [], value: 'v=spf1 ~all' },
          { type: 'DMARC' as const, name: '_dmarc.env.example', status: 'found' as const, message: 'The domain has a policy.', found: ['<img src=x>v=DMARC1; p=none'], value: '' },
        ] };
        saved = { ...saved, domain_check };
        return Response.json({ data: domain_check });
      }
      case 'GET /integrations': return Response.json({ data: { items: [], counts: { total: 0, connected: 0, attention: 0, not_connected: 0 }, webhooks: { endpoints: 0, off: 0 } } });
      default: return Response.json({ detail: 'not found' }, { status: 404 });
    }
  };
  globalThis.fetch = Object.assign(fetch, { preconnect: realFetch.preconnect });
  return { calls, sent: (method: string, path: string) => calls.filter((c) => c.method === method && c.path === path) };
}

async function mount(path: string, role: Profile['role'] = 'administrator') {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  client.setQueryData(sessionQuery.queryKey, profile(role));
  const router = createRouter({ routeTree, history: createMemoryHistory({ initialEntries: [path] }), context: { queryClient: client }, origin: 'http://localhost' });
  await router.load();
  const host = document.createElement('div');
  document.body.append(host);
  const mounted = createRoot(host);
  await act(async () => {
    mounted.render(<QueryClientProvider client={client}><RouterProvider router={router} /></QueryClientProvider>);
  });
  return { router, unmount: () => act(async () => mounted.unmount()) };
}

async function until(check: () => boolean, what: string) {
  for (let i = 0; i < 100 && !check(); i++) await act(async () => new Promise((resolve) => setTimeout(resolve, 10)));
  if (!check()) throw new Error(`timed out waiting for ${what}: ${document.body.textContent}`);
}
const text = () => document.body.textContent ?? '';
function find(selector: string, name: string): HTMLElement {
  const found = [...document.querySelectorAll<HTMLElement>(selector)].find((el) => (el.getAttribute('aria-label') ?? el.textContent) === name);
  if (!found) throw new Error(`no ${selector} called ${name}: ${text()}`);
  return found;
}
const click = (el: HTMLElement) => act(async () => el.click());
async function type(name: string, value: string) {
  const input = document.querySelector(`input[name="${name}"]`);
  if (!(input instanceof HTMLInputElement)) throw new Error(`no ${name} input`);
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(input, value);
    input.dispatchEvent(new Event('input', { bubbles: true }));
  });
}
async function submit() {
  const form = document.querySelector('form[aria-label="Sender"]');
  if (!(form instanceof HTMLFormElement)) throw new Error('no sender form');
  await act(async () => form.requestSubmit());
}

test('an editor sees neither the email card nor the screen, and asks for neither', async () => {
  const api = fakeApi();
  for (const path of ['/integrations', '/integrations/email']) {
    const page = await mount(path, 'editor');
    await until(() => text().includes(path === '/integrations' ? 'Outgoing webhooks' : 'Your role cannot view the email settings'), path);
    expect(text()).not.toContain('Mail from this site');
    await page.unmount();
  }
  expect(api.calls.filter((c) => c.path.startsWith('/integrations/email'))).toEqual([]);
});

test('the integrations page says how mail is sent and from whom', async () => {
  fakeApi();
  const page = await mount('/integrations');
  await until(() => text().includes('Sill <noreply@env.example>'), 'the email card');
  await page.unmount();
});

test('with email off the screen says what stops working, and offers no test', async () => {
  fakeApi({ settings: { ...settings, driver: null, default_name: '', default_address: '' } });
  const page = await mount('/integrations/email');
  await until(() => text().includes('MAIL_DRIVER=smtp'), 'the email off state');
  expect(text()).toContain('No sender address yet');
  await click(find('[role="tab"]', 'Mails'));
  await until(() => text().includes('Always sent'), 'the mails');
  await click(find('button', 'Preview Password reset'));
  await until(() => text().includes('Email is off, so no test can be sent.'), 'the preview');
  expect([...document.querySelectorAll('button')].map((b) => b.textContent)).not.toContain('Send me a test');
  await page.unmount();
});

test('saving the sender sends every field, and a refusal lands on its field', async () => {
  const problem = () => Response.json({ detail: 'validation failed', errors: [{ field: 'reply_to', message: 'reply_to must be one email address' }] }, { status: 422 });
  const api = fakeApi({ put: problem });
  const page = await mount('/integrations/email');
  await until(() => document.querySelector('input[name="sender_name"]') !== null, 'the form');
  await type('sender_address', 'not an address');
  await submit();
  await until(() => text().includes('Enter one address, such as'), 'the format error');
  expect(api.sent('PUT', '/integrations/email')).toEqual([]);
  await type('sender_address', ' news@example.com ');
  await submit();
  await until(() => text().includes('reply_to must be one email address'), 'the server error');
  expect(document.querySelector('input[name="reply_to"]')?.getAttribute('aria-invalid')).toBe('true');
  expect(api.sent('PUT', '/integrations/email')[0]?.body).toEqual({ sender_name: '', sender_address: 'news@example.com', reply_to: '', dkim_selector: '', updated_at: '1970-01-01T00:00:00Z' });

  await act(async () => { void page.router.navigate({ to: '/integrations/email', search: { view: 'mails' } }); });
  await until(() => text().includes('Leave without saving?'), 'the question about unsaved changes');
  await page.unmount();
});

test('the address field says where undeliverable mail goes, also to a screen reader', async () => {
  fakeApi();
  const page = await mount('/integrations/email');
  await until(() => document.querySelector('input[name="sender_address"]') !== null, 'the form');
  const described = document.querySelector('input[name="sender_address"]')?.getAttribute('aria-describedby') ?? '';
  const spoken = described.split(' ').map((id) => document.getElementById(id)?.textContent).join(' ');
  expect(spoken).toBe('Leave empty to use noreply@env.example from the server’s configuration. Mail that can’t be delivered comes back to the address, so use a mailbox that only administrators read.');
  await page.unmount();
});

test('a save from an older tab is refused, keeps what was typed, and can be made after a reload', async () => {
  const SavedSender = z.object({ sender_name: z.string(), reply_to: z.string(), updated_at: z.string() });
  let stored = settings;
  let saves = 0;
  const api = fakeApi({
    now: () => stored,
    put: (values) => {
      const sent = SavedSender.parse(values);
      if (sent.updated_at !== stored.updated_at) return Response.json({ detail: 'email settings changed since they were read', code: 'conflict' }, { status: 409 });
      stored = { ...stored, ...sent, updated_at: `2026-12-25T10:00:0${++saves}Z` };
      return Response.json({ data: stored });
    },
  });
  const page = await mount('/integrations/email');
  const value = (name: string) => document.querySelector<HTMLInputElement>(`input[name="${name}"]`)?.value;
  await until(() => value('reply_to') !== undefined, 'the form');
  stored = { ...stored, sender_name: 'News', updated_at: '2026-12-25T09:00:00Z' };
  await type('reply_to', 'desk@example.com');
  await submit();
  await until(() => text().includes('These settings changed since you opened them.'), 'the conflict');
  expect(document.querySelector('form [role="alert"]')?.textContent).toContain('Your edits are still here');
  expect([value('sender_name'), value('reply_to'), stored.sender_name]).toEqual(['', 'desk@example.com', 'News']);

  await click(find('button', 'Reload settings'));
  await until(() => value('sender_name') === 'News', 'the latest values');
  expect(text()).not.toContain('These settings changed since you opened them.');
  // Each save answers a new version, so the next one is not refused.
  for (const reply of ['desk@example.com', 'help@example.com']) {
    await type('reply_to', reply);
    await submit();
    await until(() => stored.reply_to === reply && find('button', 'Save sender').hasAttribute('disabled'), `the save of ${reply}`);
  }
  expect(stored.sender_name).toBe('News');
  expect(api.sent('PUT', '/integrations/email')).toHaveLength(3);
  await page.unmount();
});

test('what is typed while the sender is being saved stays, and is not saved yet', async () => {
  const save: { finish?: () => void } = {};
  fakeApi({ put: (values) => new Promise((resolve) => { save.finish = () => resolve(Response.json({ data: { ...settings, ...(typeof values === 'object' ? values : {}) } })); }) });
  const page = await mount('/integrations/email');
  await until(() => document.querySelector('input[name="sender_name"]') !== null, 'the form');
  await type('sender_name', 'News');
  await submit();
  await until(() => save.finish !== undefined, 'the save');
  await type('reply_to', 'desk@example.com');
  await act(async () => save.finish?.());
  await until(() => text().includes('Save sender'), 'the end of the save');
  const value = (name: string) => document.querySelector<HTMLInputElement>(`input[name="${name}"]`)?.value;
  expect([value('sender_name'), value('reply_to')]).toEqual(['News', 'desk@example.com']);
  expect(find('button', 'Save sender').hasAttribute('disabled')).toBe(false);
  await page.unmount();
});

test('the domain check shows what is missing with the value to set, and DNS answers as text', async () => {
  fakeApi();
  const page = await mount('/integrations/email');
  await until(() => text().includes('Not checked yet'), 'the unchecked state');
  await click(find('button', 'Check now'));
  await until(() => text().includes('1 of 2 records found.'), 'the result');
  expect(text()).toContain('v=spf1 ~all');
  expect(text()).toContain('<img src=x>v=DMARC1; p=none');
  expect(document.querySelector('.email-records img')).toBeNull();
  expect(find('button', 'Copy the SPF value')).toBeDefined();
  await page.unmount();
});

test('a switch sends only itself, and a failed save puts it back', async () => {
  const api = fakeApi({ events: () => Response.json({ detail: 'no' }, { status: 500 }) });
  const page = await mount('/integrations/email?view=mails');
  await until(() => document.querySelectorAll('[role="switch"]').length === 2, 'the switches');
  const first = () => document.querySelector('[role="switch"]')?.getAttribute('aria-checked');
  expect(first()).toBe('true');
  await click(find('label', 'Send mail: API token expires soon'));
  await until(() => api.sent('PUT', '/integrations/email/events').length === 1, 'the save');
  expect(api.sent('PUT', '/integrations/email/events')[0]?.body).toEqual({ events: { 'token.expiring': false } });
  await until(() => first() === 'true', 'the switch to go back');
  await page.unmount();
});

test('a change made while another is being saved survives a failed first save', async () => {
  let saved = mails.map((m) => ({ ...m, enabled: true }));
  const first: { fail?: () => void } = {};
  const api = fakeApi({
    mailList: () => Response.json({ data: saved }),
    events: (on) => {
      if (!first.fail) return new Promise((resolve) => { first.fail = () => resolve(Response.json({ detail: 'no' }, { status: 500 })); });
      saved = saved.map((m) => ({ ...m, enabled: on[m.key] ?? m.enabled }));
      return Response.json({ data: saved });
    },
  });
  const page = await mount('/integrations/email?view=mails');
  await until(() => document.querySelectorAll('[role="switch"]').length === 2, 'the switches');
  const states = () => [...document.querySelectorAll('[role="switch"]')].map((s) => s.getAttribute('aria-checked')).join();
  await click(find('label', 'Send mail: API token expires soon'));
  await until(() => first.fail !== undefined, 'the first save');
  await click(find('label', 'Send mail: New invite requested'));
  await act(async () => first.fail?.());
  await until(() => api.sent('PUT', '/integrations/email/events').length === 2, 'the second save');
  expect(api.sent('PUT', '/integrations/email/events')[1]?.body).toEqual({ events: { 'invite.renewal_requested': false } });
  await until(() => states() === 'true,false', 'the switches to show what is saved');
  await page.unmount();
});

test('a preview shows the mail as text and a refused test says why', async () => {
  const api = fakeApi({ test: () => Response.json({ data: { sent: false, to: 'me@example.com', reason: 'The mail server refused the sender address (553)' } }) });
  const page = await mount('/integrations/email?view=mails');
  await until(() => text().includes('Password reset'), 'the mails');
  await click(find('button', 'Preview Password reset'));
  await until(() => text().includes('<b>Open</b> this link'), 'the preview');
  expect(text()).toContain('me@example.com');
  await click(find('button', 'Send me a test'));
  await until(() => text().includes('The mail server refused the sender address (553).'), 'the reason');
  expect(api.sent('POST', '/integrations/email/test')[0]?.body).toEqual({ key: 'password_reset' });
  await page.unmount();
});

test('a refused sender is named with the time and the answer until a test goes out', async () => {
  let refusal: EmailSettings['sender_refusal'] = { refused_at: '2026-12-24T10:00:00Z', code: 553 };
  let sent = false;
  fakeApi({
    now: () => ({ ...settings, sender_address: 'news@example.com', sender_refusal: refusal }),
    test: () => Response.json({ data: { sent, to: 'me@example.com', reason: sent ? '' : 'The mail server refused the sender address (553)' } }),
  });
  const page = await mount('/integrations/email?view=mails');
  await until(() => text().includes('Sender refused'), 'the refusal');
  const state = () => document.querySelector('[aria-label="Sending"]')?.textContent;
  expect(state()).toContain('did not accept news@example.com as the sender');
  expect(state()).toContain('Its answer was 553, a permanent refusal. Sill tries such mail once more from noreply@env.example');
  expect(document.querySelector('[aria-label="Sending"] time')?.getAttribute('datetime')).toBe('2026-12-24T10:00:00Z');
  await until(() => text().includes('Password reset'), 'the mails');
  await click(find('button', 'Preview Password reset'));
  await until(() => text().includes('<b>Open</b> this link'), 'the preview');
  await click(find('button', 'Send me a test'));
  await until(() => text().includes('The test was not sent.'), 'the refused test');
  expect(state()).toContain('Sender refused');
  sent = true;
  refusal = null;
  await click(find('button', 'Send me a test'));
  await until(() => !text().includes('Sender refused'), 'the end of the refusal');
  await page.unmount();
});

test('an answer that asks to try later is not called permanent', async () => {
  fakeApi({ settings: { ...settings, sender_address: 'news@example.com', sender_refusal: { refused_at: '2026-12-24T10:00:00Z', code: 450 } } });
  const page = await mount('/integrations/email');
  await until(() => text().includes('Its answer was 450, which asks to try again later.'), 'the refusal');
  await page.unmount();
});

test('failed mail is listed with its reason, and an empty list says so', async () => {
  fakeApi({ failures: [
    { kind: 'invite', name: 'Invitation', reason: 'The mail server refused the recipient (550)', failed_at: '2026-12-24T10:00:00Z', retrying: false },
    { kind: 'token.expiring', name: 'API token expires soon', reason: 'Could not connect to the mail server', failed_at: '2026-12-24T09:00:00Z', retrying: true },
  ] });
  let page = await mount('/integrations/email?view=failures');
  await until(() => text().includes('The mail server refused the recipient (550)'), 'the failures');
  expect(text()).toContain('Given up');
  expect(text()).toContain('Trying again');
  await page.unmount();
  document.body.innerHTML = '';
  fakeApi();
  page = await mount('/integrations/email?view=failures');
  await until(() => text().includes('No failed mail'), 'the empty state');
  await page.unmount();
});

test('failed mail that does not load says so and can be loaded again', async () => {
  let broken = true;
  const api = fakeApi({ list: () => broken ? Response.json({ detail: 'no' }, { status: 500 }) : Response.json({ data: [] }) });
  const page = await mount('/integrations/email?view=failures');
  await until(() => document.querySelector('[role="alert"]') !== null, 'the error');
  expect(text()).not.toContain('No failed mail');
  broken = false;
  await click(find('[role="alert"] button', 'Try again'));
  await until(() => text().includes('No failed mail'), 'the list after a retry');
  expect(api.sent('GET', '/integrations/email/failures')).toHaveLength(2);
  await page.unmount();
});

test('Check now and Send me a test keep the focus while the request runs, and send it once (#1030)', async () => {
  const api = fakeApi();
  const answer = globalThis.fetch;
  const held: (() => void)[] = [];
  globalThis.fetch = Object.assign(async (input: RequestInfo | URL, init?: RequestInit) => {
    if (init?.method === 'POST') await new Promise<void>((resolve) => held.push(resolve));
    return answer(input, init);
  }, { preconnect: realFetch.preconnect });
  const page = await mount('/integrations/email');
  await until(() => text().includes('Not checked yet'), 'the unchecked state');

  async function press(name: string, busy: string) {
    const button = find('button', name);
    button.focus();
    await click(button);
    await until(() => button.textContent === busy, busy);
    expect(button.hasAttribute('disabled')).toBe(false);
    expect(button.getAttribute('aria-disabled')).toBe('true');
    await click(button);
    expect(held).toHaveLength(1);
    await act(async () => held.pop()?.());
    await until(() => !button.hasAttribute('aria-busy'), 'the end of the request');
    expect(document.activeElement).toBe(button);
  }
  await press('Check now', 'Checking…');
  await click(find('[role="tab"]', 'Mails'));
  await until(() => text().includes('Always sent'), 'the mails');
  await click(find('button', 'Preview Password reset'));
  await until(() => text().includes('Send me a test'), 'the preview');
  await press('Send me a test', 'Sending…');
  expect(api.sent('POST', '/integrations/email/test')).toHaveLength(1);
  await page.unmount();
});

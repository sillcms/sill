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
import { TextSchema, type EmailFailure, type EmailMail, type EmailMark, type EmailSettings, type EmailText } from './email';
import { formatDateTime } from './format';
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
  driver: 'smtp', default_name: 'Sill', default_address: 'noreply@env.example', sender_name: '', sender_address: '', reply_to: '', dkim_selector: '', domain_check: null, sender_refusal: null, updated_at: '1970-01-01T00:00:00Z', updated_by_name: null, updated_by_email: null,
  webhooks: [
    { provider: 'resend', name: 'Resend', url: 'https://admin.example.test/api/v1/admin/integrations/email/webhooks/resend', secret_set: true },
    { provider: 'mailgun', name: 'Mailgun', url: 'https://admin.example.test/api/v1/admin/integrations/email/webhooks/mailgun', secret_set: false },
  ],
};
const mails: EmailMail[] = [
  { key: 'password_reset', name: 'Password reset', description: 'The link.', always: true, enabled: true },
  { key: 'token.expiring', name: 'API token expires soon', description: 'A reminder.', always: false, enabled: true },
  { key: 'invite.renewal_requested', name: 'New invite requested', description: 'An answer.', always: false, enabled: false },
];

const builtIn: EmailText[] = [
  {
    key: 'password_reset', name: 'Password reset', description: 'The link.', subject: 'Reset your password', text: 'Open {link}', edited: false, problem: null, updated_at: '1970-01-01T00:00:00Z', updated_by_name: null, updated_by_email: null,
    placeholders: [
      { name: 'link', description: 'The address to set a new password', sample: 'https://admin.example.test/r', required: true, text_only: true },
      { name: 'expires', description: 'How long the link works', sample: '60 minutes', required: false, text_only: false },
    ],
  },
  { key: 'token.expiring', name: 'API token expires soon', description: 'A reminder.', subject: 'Soon', text: 'Your token', edited: true, problem: 'text must contain {token}', updated_at: '2026-12-25T08:00:00Z', updated_by_name: null, updated_by_email: null, placeholders: [] },
];
const TextBody = z.object({ subject: z.string(), text: z.string(), updated_at: z.string().optional() });

// The server's side of the texts: versions, the required link and the preview.
function textsApi(initial = builtIn) {
  let texts = initial;
  let saves = 0;
  const change = (next: Partial<EmailText>) => { texts = texts.map((t) => (t.key === 'password_reset' ? { ...t, ...next } : t)); };
  const edit = (subject: string, text: string) => change({ subject, text, edited: true, updated_at: `2026-12-25T09:00:0${++saves}Z` });
  const stale = () => Response.json({ detail: 'the text of this mail changed since it was read', code: 'conflict' }, { status: 409 });
  const answer = (method: string, path: string, query: URLSearchParams, body: unknown) => {
    const current = texts.find((t) => t.key === 'password_reset');
    if (method === 'GET') return Response.json({ data: texts });
    if (method === 'DELETE') {
      if (query.get('updated_at') !== current?.updated_at) return stale();
      const original = initial[0];
      if (original) change(original);
      return Response.json({ data: original });
    }
    const input = TextBody.parse(body);
    if (!input.text.includes('{link}')) return Response.json({ detail: 'validation failed', errors: [{ field: 'text', message: 'text must contain {link}' }] }, { status: 422 });
    if (path.endsWith('/preview')) return Response.json({ data: { key: 'password_reset', name: 'Password reset', lang: '', subject: input.subject, text: input.text.replace('{link}', 'https://admin.example.test/r') } });
    if (input.updated_at !== current?.updated_at) return stale();
    edit(input.subject, input.text);
    return Response.json({ data: texts.find((t) => t.key === 'password_reset') });
  };
  const restore = () => {
    const original = initial[0];
    if (original) change(original);
  };
  return { answer, edit, restore, now: () => texts.find((t) => t.key === 'password_reset') };
}

const EventsBody = z.object({ events: z.record(z.string(), z.boolean()) });

type Call = { method: string; path: string; body: unknown };
type Answers = { settings?: EmailSettings; now?: () => EmailSettings; failures?: EmailFailure[]; marks?: EmailMark[]; unmark?: () => Response; put?: (values: unknown) => Response | Promise<Response>; test?: () => Response; events?: (on: Record<string, boolean>) => Response | Promise<Response>; list?: () => Response; mailList?: () => Response; texts?: ReturnType<typeof textsApi> };

function fakeApi(answers: Answers = {}) {
  let saved = answers.settings ?? settings;
  const texts = answers.texts ?? textsApi();
  let marks = answers.marks ?? [];
  const calls: Call[] = [];
  const fetch = async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = new URL(String(input), 'http://localhost');
    const path = url.pathname.replace('/api/v1/admin', '');
    const method = init?.method ?? 'GET';
    const body: unknown = typeof init?.body === 'string' ? JSON.parse(init.body) : undefined;
    calls.push({ method, path, body });
    if (path.startsWith('/integrations/email/texts')) return texts.answer(method, path, url.searchParams, body);
    if (method === 'DELETE' && path.startsWith('/integrations/email/marks/')) {
      marks = marks.filter((m) => !path.endsWith(`/${m.id}`));
      return answers.unmark?.() ?? new Response(null, { status: 204 });
    }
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
      case 'GET /integrations/email/marks': {
        const [address, offset, limit] = ['address', 'offset', 'limit'].map((name) => url.searchParams.get(name));
        const found = address ? marks.filter((m) => m.address === address.toLowerCase()) : marks;
        return Response.json({ data: found.slice(Number(offset), Number(offset) + Number(limit)) });
      }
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
async function submit(name = 'Sender') {
  const form = document.querySelector(`form[aria-label="${name}"]`);
  if (!(form instanceof HTMLFormElement)) throw new Error(`no ${name} form`);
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

test('the sender and a mail text say who last changed them', async () => {
  const when = '2026-12-25T09:00:00Z';
  fakeApi({ settings: { ...settings, updated_at: when, updated_by_name: 'Ada Admin' } });
  const sender = await mount('/integrations/email');
  await until(() => text().includes('Last changed by'), 'the sender change');
  expect(text()).toContain(`Last changed by Ada Admin, ${formatDateTime(when)}`);
  await sender.unmount();

  const original = builtIn.find((t) => t.key === 'password_reset');
  if (!original) throw new Error('the test needs the password reset text');
  fakeApi({ texts: textsApi([{ ...original, edited: true, updated_at: when, updated_by_name: null }]) });
  const editor = await mount('/integrations/email?view=mails&mail=password_reset');
  await until(() => text().includes('Last changed by'), 'the text change');
  expect(text()).toContain(`Last changed by a deleted user, ${formatDateTime(when)}`);
  await editor.unmount();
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
    { kind: 'invite', name: 'Invitation', reason: 'The mail server refused the recipient (550)', failed_at: '2026-12-24T10:00:00Z', retrying: false, returned: false, address: null },
    { kind: 'token.expiring', name: 'API token expires soon', reason: 'Could not connect to the mail server', failed_at: '2026-12-24T09:00:00Z', retrying: true, returned: false, address: null },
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

test('a returned mail is listed with its address, and the reason stays plain text', async () => {
  fakeApi({ failures: [{ kind: 'invite', name: 'Invitation', reason: '550 <b>No such user</b>', failed_at: '2026-12-24T10:00:00Z', retrying: false, returned: true, address: 'bea@example.com' }] });
  const page = await mount('/integrations/email?view=failures');
  await until(() => text().includes('550 <b>No such user</b>'), 'the returned mail');
  const row = document.querySelector('table[aria-label="Failed mail"] tbody tr')?.textContent;
  expect(row).toContain('bea@example.com');
  expect(row).toContain('Returned');
  expect(row).not.toContain('Given up');
  await page.unmount();
});

const marked: EmailMark[] = [
  { id: 'm1', address: 'bea@example.com', kind: 'returned', reason: '550 <i>unknown</i>', marked_at: '2026-12-24T10:00:00Z' },
  { id: 'm2', address: 'cem@example.com', kind: 'spam', reason: '', marked_at: '2026-12-23T10:00:00Z' },
];
const markOf = (address: string) => [...document.querySelectorAll('.email-mails li')].find((li) => li.querySelector('h3')?.textContent === address)?.textContent;

test('marked addresses say why, and a mark can be taken off', async () => {
  const api = fakeApi({ marks: marked });
  const page = await mount('/integrations/email?view=failures');
  await until(() => markOf('bea@example.com') !== undefined, 'the marks');
  expect(markOf('bea@example.com')).toContain('Mail came back');
  expect(markOf('bea@example.com')).toContain('550 <i>unknown</i>');
  expect(markOf('cem@example.com')).toContain('Marked mail as spam');
  await click(find('button', 'Take the mark off bea@example.com'));
  await until(() => markOf('bea@example.com') === undefined, 'the end of the mark');
  expect(markOf('cem@example.com')).toBeDefined();
  expect(api.sent('DELETE', '/integrations/email/marks/m1')).toHaveLength(1);
  await click(find('button', 'Take the mark off cem@example.com'));
  await until(() => text().includes('No marked address'), 'the empty state');
  await page.unmount();
});

test('every marked address can be reached: page by page, or from a link to one', async () => {
  const many: EmailMark[] = Array.from({ length: 21 }, (_, i) => ({ id: `m${i}`, address: `p${i}@example.com`, kind: 'returned', reason: '', marked_at: '2026-12-24T10:00:00Z' }));
  const api = fakeApi({ marks: many });
  let page = await mount('/integrations/email?view=failures');
  await until(() => markOf('p19@example.com') !== undefined, 'the first page');
  expect(markOf('p20@example.com')).toBeUndefined();
  await click(find('button', 'Next'));
  await until(() => markOf('p20@example.com') !== undefined, 'the second page');
  expect(markOf('p19@example.com')).toBeUndefined();
  await click(find('button', 'Take the mark off p20@example.com'));
  await until(() => text().includes('No marked address on this page'), 'the emptied page');
  await click(find('button', 'Previous'));
  await until(() => markOf('p0@example.com') !== undefined, 'the first page again');
  await until(() => document.querySelector('nav[aria-label="Pagination"]') === null, 'a list of one page');
  await page.unmount();
  document.body.innerHTML = '';

  page = await mount('/integrations/email?view=failures&address=P7%40example.com&page=2');
  await until(() => markOf('p7@example.com') !== undefined, 'the one address');
  expect(document.querySelectorAll('.email-mails li')).toHaveLength(1);
  await click(find('button', 'Take the mark off p7@example.com'));
  await until(() => text().includes('P7@example.com is not marked'), 'the end of the mark');
  await click(find('a', 'Show all marked addresses'));
  await until(() => markOf('p8@example.com') !== undefined, 'the whole list');
  expect(api.sent('DELETE', '/integrations/email/marks/m7')).toHaveLength(1);
  await page.unmount();
});

test('a mark that somebody else took off leaves the list too', async () => {
  fakeApi({ marks: marked, unmark: () => Response.json({ detail: 'marked address not found' }, { status: 404 }) });
  const page = await mount('/integrations/email?view=failures');
  await until(() => markOf('bea@example.com') !== undefined, 'the marks');
  await click(find('button', 'Take the mark off bea@example.com'));
  await until(() => markOf('bea@example.com') === undefined, 'the fresh list');
  await page.unmount();
});

test('Refresh reads the marks again as well as the mail', async () => {
  const api = fakeApi();
  const page = await mount('/integrations/email?view=failures');
  await until(() => text().includes('No marked address'), 'the marks');
  await click(find('button', 'Refresh'));
  await until(() => api.sent('GET', '/integrations/email/marks').length === 2, 'the second read of the marks');
  expect(api.sent('GET', '/integrations/email/failures')).toHaveLength(2);
  await page.unmount();
});

test('each provider shows its webhook address, and which setting is missing', async () => {
  const unset = settings.webhooks.map((w) => ({ ...w, secret_set: false }));
  fakeApi();
  let page = await mount('/integrations/email?view=failures');
  const provider = (name: string) => [...document.querySelectorAll('.email-records li')].find((li) => li.querySelector('h3')?.textContent === name)?.textContent;
  await until(() => provider('Resend') !== undefined, 'the webhooks');
  expect(provider('Resend')).toContain('Secret set');
  expect(provider('Resend')).toContain('https://admin.example.test/api/v1/admin/integrations/email/webhooks/resend');
  expect(provider('Resend')).not.toContain('RESEND_WEBHOOK_SECRET');
  expect(provider('Mailgun')).toContain('No secret');
  expect(provider('Mailgun')).toContain('MAILGUN_WEBHOOK_SIGNING_KEY');
  expect(text()).not.toContain('is listed only when your mail provider reports it');
  await page.unmount();
  document.body.innerHTML = '';
  fakeApi({ settings: { ...settings, webhooks: unset } });
  page = await mount('/integrations/email?view=failures');
  await until(() => text().includes('is listed only when your mail provider reports it'), 'the hint about returned mail');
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

const area = () => {
  const el = document.querySelector('textarea[name="text"]');
  if (!(el instanceof HTMLTextAreaElement)) throw new Error(`no text: ${text()}`);
  return el;
};
async function write(value: string) {
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value')?.set?.call(area(), value);
    area().dispatchEvent(new Event('input', { bubbles: true }));
  });
}
const openText = async () => {
  const page = await mount('/integrations/email?view=mails&mail=password_reset');
  await until(() => document.querySelector('textarea[name="text"]') !== null, 'the text');
  return page;
};

test('the list marks edited mails, and one whose text cannot be sent', async () => {
  const texts = textsApi();
  texts.edit('Ours', 'Ours {link}');
  fakeApi({ texts });
  const page = await mount('/integrations/email?view=mails');
  await until(() => text().includes('Edited, not used'), 'the marks');
  const row = (name: string) => [...document.querySelectorAll('.email-mails li')].find((li) => li.querySelector('h3')?.textContent === name)?.textContent;
  expect(row('Password reset')).toContain('Edited');
  expect(row('Password reset')).not.toContain('not used');
  expect(row('API token expires soon')).toContain('Edited, not used');
  expect(row('New invite requested')).not.toContain('Edited');
  await page.unmount();
});

test('an edited text is previewed by the server, saved with the version that was read, and refused on its field', async () => {
  const texts = textsApi();
  const api = fakeApi({ texts });
  const page = await openText();
  await until(() => document.querySelector('.email-preview pre')?.textContent === 'Open https://admin.example.test/r', 'the preview');
  await write('Hello');
  await until(() => text().includes('No preview: text must contain {link}.'), 'the preview of a text without its link');
  await submit('Text');
  await until(() => area().getAttribute('aria-invalid') === 'true', 'the refusal');
  expect(texts.now()?.edited).toBe(false);

  area().setSelectionRange(5, 5);
  await click(find('button', 'Insert {link}'));
  expect(area().value).toBe('Hello{link}');
  await write('Hello {link}');
  await until(() => document.querySelector('.email-preview pre')?.textContent === 'Hello https://admin.example.test/r', 'the new preview');
  await submit('Text');
  await until(() => texts.now()?.text === 'Hello {link}', 'the save');
  expect(api.sent('PUT', '/integrations/email/texts/password_reset').at(-1)?.body).toEqual({ subject: 'Reset your password', text: 'Hello {link}', updated_at: '1970-01-01T00:00:00Z' });
  // The answer has a new version, so a second save is not refused.
  await write('Bye {link}');
  await submit('Text');
  await until(() => texts.now()?.text === 'Bye {link}', 'the second save');
  await page.unmount();
});

test('the text check counts Unicode code points as the server does', () => {
  expect(TextSchema.safeParse({ subject: '😀'.repeat(76), text: 'Open {link}' }).success).toBe(true);
  expect(TextSchema.safeParse({ subject: 'x'.repeat(151), text: 'Open {link}' }).success).toBe(false);
  expect(TextSchema.safeParse({ subject: 'Hi', text: `${'😀'.repeat(4993)} {link}` }).success).toBe(true);
  expect(TextSchema.safeParse({ subject: 'Hi', text: `Open {link} ${'😀'.repeat(5000)}` }).success).toBe(false);
});

test('the text fields count Unicode code points and do not cut them off in UTF-16 units', async () => {
  fakeApi();
  const page = await openText();
  const subject = document.querySelector('input[name="subject"]');
  if (!(subject instanceof HTMLInputElement)) throw new Error('no subject');
  await type('subject', '😀'.repeat(76));
  await until(() => text().includes('76 of 150 characters'), 'the subject count');
  expect(subject.value).toBe('😀'.repeat(76));
  expect(subject.hasAttribute('maxlength')).toBe(false);
  expect(area().hasAttribute('maxlength')).toBe(false);
  expect(text()).toContain('11 of 5000 characters');
  await page.unmount();
});

test('a placeholder goes where the cursor was, and one for the text never into the subject', async () => {
  fakeApi();
  const page = await openText();
  const subject = document.querySelector('input[name="subject"]');
  if (!(subject instanceof HTMLInputElement)) throw new Error('no subject');
  await act(async () => { subject.focus(); subject.setSelectionRange(0, 5); });
  await click(find('button', 'Insert {expires}'));
  expect(subject.value).toBe('{expires} your password');
  await act(async () => area().setSelectionRange(0, 0));
  await act(async () => subject.focus());
  await click(find('button', 'Insert {link}'));
  expect([subject.value, area().value]).toEqual(['{expires} your password', '{link}Open {link}']);
  await page.unmount();
});

test('restoring asks first, and brings the built-in text back into the form', async () => {
  const texts = textsApi();
  texts.edit('Ours', 'Ours {link}');
  const api = fakeApi({ texts });
  const page = await openText();
  await click(find('button', 'Restore the built-in text'));
  await until(() => text().includes('Restore the built-in text?'), 'the question');
  expect(api.sent('DELETE', '/integrations/email/texts/password_reset')).toHaveLength(0);
  await click(find('button', 'Restore'));
  await until(() => area().value === 'Open {link}', 'the built-in text');
  expect(texts.now()?.edited).toBe(false);
  expect([...document.querySelectorAll('button')].map((b) => b.textContent)).not.toContain('Restore the built-in text');
  await page.unmount();
});

test('a text saved by someone else is not overwritten, and leaving with edits asks', async () => {
  const texts = textsApi();
  fakeApi({ texts });
  const page = await openText();
  texts.edit('Theirs', 'Theirs {link}');
  await write('Mine {link}');
  await submit('Text');
  await until(() => text().includes('This text changed since you opened it.'), 'the conflict');
  expect([area().value, texts.now()?.text]).toEqual(['Mine {link}', 'Theirs {link}']);
  await act(async () => { void page.router.navigate({ to: '/integrations/email', search: { view: 'mails' } }); });
  await until(() => text().includes('Leave without saving?'), 'the question about unsaved changes');
  await click(find('button', 'Stay'));
  await click(find('button', 'Reload text'));
  await until(() => area().value === 'Theirs {link}', 'the latest text');
  await write('Both {link}');
  await submit('Text');
  await until(() => texts.now()?.text === 'Both {link}', 'the save after the reload');
  await page.unmount();
});

// holdNext makes the next request of this method for the texts wait. sent tells
// whether it arrived, and answer lets it go on.
function holdNext(method: string) {
  const fetch = globalThis.fetch;
  let go: (() => void) | undefined;
  let armed = true;
  globalThis.fetch = Object.assign(async (input: RequestInfo | URL, init?: RequestInit) => {
    const { pathname } = new URL(String(input), 'http://localhost');
    if (armed && (init?.method ?? 'GET') === method && /\/integrations\/email\/texts(\/[^/]+)?$/.test(pathname)) {
      armed = false;
      await new Promise<void>((resolve) => { go = resolve; });
    }
    return fetch(input, init);
  }, { preconnect: realFetch.preconnect });
  return { sent: () => go !== undefined, answer: () => act(async () => go?.()) };
}

function subjectInput() {
  const input = document.querySelector('input[name="subject"]');
  if (!(input instanceof HTMLInputElement)) throw new Error('no subject');
  return input;
}

test('what is typed while the latest text is being loaded stays, and is not saved yet', async () => {
  const texts = textsApi();
  fakeApi({ texts });
  const page = await openText();
  texts.edit('Theirs', 'Theirs {link}');
  await write('Mine {link}');
  await submit('Text');
  await until(() => text().includes('This text changed since you opened it.'), 'the conflict');
  const reload = holdNext('GET');
  await click(find('button', 'Reload text'));
  await until(reload.sent, 'the reload');
  await type('subject', 'Mine too');
  await write('Mine again {link}');
  await reload.answer();
  await until(() => !text().includes('This text changed since you opened it.'), 'the end of the reload');
  expect([subjectInput().value, area().value]).toEqual(['Mine too', 'Mine again {link}']);
  expect(find('button', 'Save text').hasAttribute('disabled')).toBe(false);
  await page.unmount();
});

test('a new line typed while the text is being saved stays, and is not saved yet', async () => {
  const texts = textsApi();
  fakeApi({ texts });
  const page = await openText();
  await write('Open {link}');
  const save = holdNext('PUT');
  await submit('Text');
  await until(save.sent, 'the save');
  await write('Open {link}\n');
  await save.answer();
  await until(() => texts.now()?.text === 'Open {link}' && !text().includes('Saving…'), 'the end of the save');
  expect(area().value).toBe('Open {link}\n');
  expect(find('button', 'Save text').hasAttribute('disabled')).toBe(false);
  await page.unmount();
});

test('what is typed while the built-in text comes back stays, and is not saved yet', async () => {
  const texts = textsApi();
  texts.edit('Ours', 'Ours {link}');
  fakeApi({ texts });
  const page = await openText();
  const restore = holdNext('DELETE');
  await click(find('button', 'Restore the built-in text'));
  await click(find('button', 'Restore'));
  await until(restore.sent, 'the restore');
  await click(find('button', 'Keep your text'));
  await write('Mine {link}');
  await restore.answer();
  await until(() => texts.now()?.edited === false && find('button', 'Save text') !== null && subjectInput().value !== 'Ours', 'the end of the restore');
  expect(area().value).toBe('Mine {link}');
  expect(find('button', 'Save text').hasAttribute('disabled')).toBe(false);
  await page.unmount();
});

test('a restore from an older read shows the conflict and keeps what was typed', async () => {
  const texts = textsApi();
  texts.edit('Ours', 'Ours {link}');
  fakeApi({ texts });
  const page = await openText();
  await write('Mine {link}');
  texts.restore();
  await click(find('button', 'Restore the built-in text'));
  await click(find('button', 'Restore'));
  await until(() => text().includes('This text changed since you opened it.'), 'the conflict');
  expect(area().value).toBe('Mine {link}');
  expect(texts.now()?.edited).toBe(false);
  await page.unmount();
});

test('a text that no longer fits says that the built-in one goes out', async () => {
  fakeApi();
  const page = await mount('/integrations/email?view=mails&mail=token.expiring');
  await until(() => text().includes('This text is not used: text must contain {token}.'), 'the problem');
  await page.unmount();
});

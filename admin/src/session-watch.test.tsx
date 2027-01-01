/// <reference types="bun" />
import './test-dom';
import { afterEach, beforeEach, expect, setSystemTime, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRootRoute, createRouter, RouterProvider } from '@tanstack/react-router';
import { networkBlock } from './network-block';
import { act, type ReactNode } from 'react';
import { createRoot } from 'react-dom/client';
import { noteActivity, pageOwner, recordExpiry, resetOwnSession, sessionState } from './session-expiry';
import { api, type Profile, sessionQuery } from './api';
import { requireSession } from './auth';
import { ImpersonationBanner } from './shell/ImpersonationBanner';
import { entryTermsWrite } from './terms';
import { SessionWatch, useSessionState } from './SessionDialogs';
import { capabilitiesFor, editsOwnPublished } from './test-capabilities';
import { showToast } from './toast';
import { Toasts } from './Toasts';
import { ViewAsDialog } from './view-as-ui';

const t0 = Date.parse('2026-12-20T10:00:00Z');
const minute = 60_000;
const iso = (at: number) => new Date(at).toISOString();
const realFetch = globalThis.fetch;
const realSetInterval = window.setInterval;
const realClearInterval = window.clearInterval;

let now = t0;
let ticks: (() => void)[] = [];
let asked: string[] = [];
let sent: Request[] = [];
let answer: () => Response | Promise<Response> = () => new Response(null, { status: 503 });
// What the sign-in dialog hears about Keep me signed in, beside the answers above.
let allowKeep = true;
const cleanups: (() => Promise<void>)[] = [];

beforeEach(() => {
  allowKeep = true;
  now = t0;
  setSystemTime(now);
  ticks = [];
  asked = [];
  sent = [];
  localStorage.clear();
  resetOwnSession();
  // The watcher's own one-second timer, run by hand; every other timer stays real.
  const fake = (fn: () => void, ms: number) => {
    if (ms !== 1000) return realSetInterval(fn, ms);
    ticks.push(fn);
    return fn;
  };
  // The watcher of an unmounted page stops, as in a browser.
  const clear = (id: unknown) => {
    if (typeof id !== 'function') return realClearInterval(Number(id));
    ticks = ticks.filter((tick) => tick !== id);
  };
  Object.assign(window, { setInterval: fake, clearInterval: clear });
  globalThis.fetch = Object.assign(
    async (input: Parameters<typeof fetch>[0], init?: RequestInit) => {
      const url = new URL(String(input), 'http://localhost');
      if (url.pathname.endsWith('/session/options')) return Response.json({ data: { allow_keep_signed_in: allowKeep } });
      asked.push(url.pathname.replace('/api/v1/admin', ''));
      sent.push(new Request(url, init));
      return answer();
    },
    { preconnect: realFetch.preconnect },
  );
});
afterEach(async () => {
  for (const c of cleanups.splice(0)) await c();
  sessionState.signedIn();
  networkBlock.clear();
  pageOwner.leave();
  globalThis.fetch = realFetch;
  Object.assign(window, { setInterval: realSetInterval, clearInterval: realClearInterval });
  setSystemTime();
  localStorage.clear();
  resetOwnSession();
});

async function second(count = 1) {
  for (let i = 0; i < count; i++) {
    now += 1000;
    setSystemTime(now);
    await act(async () => {
      for (const t of ticks) t();
    });
  }
}
// The dialog library moves the focus a moment after a dialog opens or closes.
async function settle(there: () => boolean) {
  for (let i = 0; i < 50 && !there(); i++) await act(async () => new Promise((resolve) => setTimeout(resolve, 10)));
}
async function jump(ms: number) {
  now += ms - 1000;
  await second();
}

// Like the shell in routes/_app.tsx: the watcher beside a page keyed by the user.
function Shell() {
  const { page } = useSessionState();
  return (
    <>
      <input key={page} aria-label="Any form" defaultValue="" />
      <SessionWatch />
    </>
  );
}

async function mount(userId = 'u1', impersonationId?: string, beside?: ReactNode) {
  const root = createRootRoute({ component: () => [<Shell key="shell" />, <div key="beside">{beside}</div>] });
  const router = createRouter({ routeTree: root, history: createMemoryHistory({ initialEntries: ['/'] }), origin: 'http://localhost' });
  await router.load();
  const host = document.body.appendChild(document.createElement('div'));
  const mounted = createRoot(host);
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  client.setQueryData<Profile>(sessionQuery.queryKey, profile(userId, undefined, impersonationId));
  client.setQueryData(['entries'], 'old answer');
  await act(async () =>
    mounted.render(
      <QueryClientProvider client={client}>
        <RouterProvider router={router} />
        <Toasts />
      </QueryClientProvider>,
    ),
  );
  cleanups.push(async () => {
    await act(async () => mounted.unmount());
    host.remove();
  });
  return client;
}
const impersonation = (id: string): NonNullable<Profile['impersonation']> => ({
  id,
  administrator_id: 'a1',
  administrator_name: 'Admin',
  target_id: 'u1',
  target_name: 'Editor',
  reason: 'check',
  started_at: iso(t0),
  expires_at: iso(t0 + 30 * minute),
  ended_at: null,
  end_cause: '',
  active: true,
});
const profile = (id: string, expiresAt?: number, impersonationId?: string): Profile => ({
  id,
  email: `${id}@example.com`,
  name: id,
  role: 'editor',
  created_at: '2026-01-01T00:00:00Z',
  updated_at: '2026-01-01T00:00:00Z',
  display_name: '',
  time_zone: '',
  theme: 'system',
  avatar_media_id: null,
  avatar_url: null,
  email_managed_by: null,
  password_change_due: false,
  password_age_days: null,
  can_publish: true,
  capabilities: capabilitiesFor('editor'),
  edits_own_published: editsOwnPublished('editor'),
  ...(expiresAt && { session_expires_at: iso(expiresAt) }),
  ...(impersonationId && { impersonation: impersonation(impersonationId) }),
});
const field = () => {
  const input = document.querySelector<HTMLInputElement>('[aria-label="Any form"]');
  if (!input) throw new Error('no form');
  return input;
};
// What another tab writes to the shared state.
const stored = (change: object) => localStorage.setItem('sill.session', JSON.stringify({ ...JSON.parse(localStorage.getItem('sill.session') ?? '{}'), ...change }));
const dialog = () => document.querySelector<HTMLElement>('[role="alertdialog"]');

test('one dialog node stays from the first warning through a check that confirms the same expiry', async () => {
  recordExpiry(iso(t0 + 6 * minute));
  await mount();
  expect(dialog()).toBeNull();
  await jump(minute);
  const first = dialog();
  expect(first?.textContent).toContain('You will be signed out in 5:00');
  // A request in another tab; the server says it did not move the expiry.
  noteActivity(now + 500);
  answer = () => Response.json({ data: { expires_at: iso(t0 + 6 * minute) } });
  await second(3);
  expect(asked).toEqual(['/session/expiry']);
  expect(dialog()).toBe(first);
  expect(dialog()?.textContent).toContain('You will be signed out in 4:57');
});

test('while checks fail, the warning stays and the checks spread out', async () => {
  recordExpiry(iso(t0 + 6 * minute));
  await mount();
  await jump(minute);
  const first = dialog();
  answer = () => new Response(null, { status: 503 });
  noteActivity(now + 500);
  await second(60);
  // At 1, 2, 4, 8, 16 and 32 seconds: each wait is twice the one before.
  expect(asked.length).toBe(6);
  expect(dialog()).toBe(first);
});

test('Stay in one tab closes the warning in another, and a sign-out opens the sign-in dialog', async () => {
  recordExpiry(iso(t0 + 6 * minute));
  await mount();
  await jump(minute);
  expect(dialog()?.textContent).toContain('Are you still there?');
  // Another tab writes only to storage.
  stored({ expiresAt: now + 6 * minute, checkedAt: now });
  await second();
  expect(dialog()).toBeNull();
  expect(asked).toEqual([]);
  stored({ endedAt: now, signedOutAt: now });
  await second();
  expect(dialog()?.textContent).toContain('Your session ended');
  expect(sessionState.get()).toMatchObject({ ended: true, signedOut: true });
});

test('no question opens under the page for people outside the allowed networks', async () => {
  recordExpiry(iso(t0 + 6 * minute));
  await mount();
  await jump(minute);
  expect(dialog()?.textContent).toContain('Are you still there?');
  await act(async () => networkBlock.note({ code: 'network_not_allowed', address: '192.0.2.44' }));
  await second();
  expect(dialog()).toBeNull();
  await act(async () => networkBlock.clear());
  await second();
  expect(dialog()?.textContent).toContain('Are you still there?');
});

test('a 401 on the check at the expiry time opens the sign-in dialog', async () => {
  recordExpiry(iso(t0 + 6 * minute));
  await mount();
  answer = () => Response.json({ detail: 'unauthorized' }, { status: 401 });
  await jump(6 * minute);
  await second();
  expect(dialog()?.textContent).toContain('Your session ended');
});

test('when the clock runs ahead, successful checks spread out instead of asking every second', async () => {
  recordExpiry(iso(t0 + 6 * minute));
  await mount();
  answer = () => Response.json({ data: { expires_at: iso(t0 + 6 * minute) } });
  await jump(6 * minute);
  expect(asked).toEqual(['/session/expiry']);
  await second(10);
  expect(asked.length).toBeLessThan(6);
});

for (const how of ['Stay signed in', 'Escape']) {
  test(`${how} gives the focus back to the text the question interrupted`, async () => {
    recordExpiry(iso(t0 + 6 * minute));
    await mount();
    const typing = field();
    typing?.focus();
    await jump(minute);
    await settle(() => document.activeElement?.textContent === 'Stay signed in');
    expect(document.activeElement?.textContent).toBe('Stay signed in');
    answer = () => Response.json({ data: profile('u1', now + 60 * minute) });
    await act(async () => {
      if (how === 'Escape') document.activeElement?.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
      else [...document.querySelectorAll('button')].find((b) => b.textContent === how)?.click();
    });
    await second();
    await settle(() => document.activeElement === typing);
    expect(dialog()).toBeNull();
    expect(document.activeElement).toBe(typing);
  });

  test(`${how} closes the warning when the session cannot get more time, which comes back once in the last minute`, async () => {
    const end = t0 + 4 * minute;
    recordExpiry(iso(end));
    await mount();
    answer = () => Response.json({ data: profile('u1', end) });
    const stay = (name: string) =>
      act(async () => {
        if (how === 'Escape') document.activeElement?.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
        else [...document.querySelectorAll('button')].find((b) => b.textContent === name)?.click();
      });
    expect(dialog()).not.toBeNull();
    await stay('Stay signed in');
    await second();
    expect(dialog()).toBeNull();
    await jump(3 * minute);
    expect(dialog()?.textContent).toContain("can't be extended");
    await stay('Keep working');
    await second(30);
    expect(dialog()).toBeNull();
  });
}

test('a tab that slept through a sign-out and the sign-in of someone else starts over for them', async () => {
  recordExpiry(iso(t0 + 60 * minute));
  const client = await mount('u1');
  const mine = field();
  answer = () => Response.json({ data: profile('u2', t0 + 90 * minute) });
  // Every mark of the sign-out is older than the newest check.
  now = t0 + 30 * minute;
  stored({ endedAt: now - 2000, signedOutAt: now - 2000, checkedAt: now - 1000, expiresAt: t0 + 90 * minute, userId: 'u2' });
  await second();
  await second();
  expect(field()).not.toBe(mine);
  expect(client.getQueryData(sessionQuery.queryKey)?.id).toBe('u2');
  expect(client.getQueryData<string>(['entries'])).toBeUndefined();
});

test('another impersonation of the same user starts the page over', async () => {
  recordExpiry(iso(t0 + 60 * minute));
  await mount('u1', 'imp1');
  const mine = field();
  answer = () => Response.json({ data: profile('u1', t0 + 90 * minute, 'imp2') });
  stored({ checkedAt: now, expiresAt: t0 + 90 * minute, userId: 'u1', impersonationId: 'imp2' });
  await second();
  await second();
  expect(field()).not.toBe(mine);
});

// Holds the answer of every request until it is let go.
function hold() {
  const waiting: ((res: Response) => void)[] = [];
  answer = () => new Promise<Response>((resolve) => waiting.push(resolve));
  return (body: object) => act(async () => waiting.splice(0).forEach((resolve) => resolve(Response.json(body))));
}
// Someone else signs in from another tab, and this one notices.
async function switchTo(userId: string) {
  answer = () => Response.json({ data: profile(userId, t0 + 90 * minute) });
  stored({ checkedAt: now, expiresAt: t0 + 90 * minute, userId });
  await second();
  await second();
}

test('a write names the user the page was opened for, also while the tab has not noticed the next one', async () => {
  recordExpiry(iso(t0 + 60 * minute));
  const client = await mount('u1');
  answer = () => Response.json({ data: {} });
  await api('/menus/m1', { method: 'PUT', body: '{}' });
  // The session query answers for the next user before the watcher acts on it.
  client.setQueryData<Profile>(sessionQuery.queryKey, profile('u2'));
  await api('/menus/m1', { method: 'PUT', body: '{}' });
  await api('/menus');
  await api('/session', { method: 'DELETE' });
  await switchTo('u2');
  await api('/menus/m1', { method: 'PUT', body: '{}' });
  const writes = sent.filter((r) => r.url.endsWith('/menus/m1')).map((r) => r.headers.get('X-CMS-User'));
  expect(writes).toEqual(['u1', 'u1', 'u2']);
  expect(sent.filter((r) => !r.url.endsWith('/menus/m1')).map((r) => r.headers.get('X-CMS-User'))).toEqual([null, null, null]);
});

test('the answer to a write that arrives after another user signed in reaches nobody', async () => {
  recordExpiry(iso(t0 + 60 * minute));
  const client = await mount('u1');
  const letGo = hold();
  let settled = false;
  void api<{ data: { id: string } }>('/entries/e1/status', { method: 'POST', body: '{}' })
    .then(({ data }) => {
      client.setQueryData(['entries', 'detail', data.id], data);
      showToast('Published “Secret plans”.');
    })
    .finally(() => {
      settled = true;
    });
  await switchTo('u2');
  await letGo({ data: { id: 'e1', title: 'Secret plans' } });
  await second();
  expect(settled).toBe(false);
  expect(client.getQueryData<object>(['entries', 'detail', 'e1'])).toBeUndefined();
  expect(document.body.textContent).not.toContain('Secret plans');
});

for (const [who, userId, settles] of [['another user', 'u2', false], ['the same user', 'u1', true]] as const) {
  test(`an answer that arrives while the tab still asks who is signed in waits, and ${who} ${settles ? 'gets it' : 'never sees it'}`, async () => {
    recordExpiry(iso(t0 + 60 * minute));
    await mount('u1');
    const answerWrite = hold();
    let settled = false;
    void api('/menus/m1', { method: 'PUT', body: '{}' }).then(() => {
      settled = true;
    });
    let letGoSession = (_: Response) => {};
    answer = () => new Promise<Response>((resolve) => (letGoSession = resolve));
    stored({ checkedAt: now, expiresAt: t0 + 90 * minute, userId: 'u2' });
    await second();
    await answerWrite({ data: {} });
    await second();
    expect(settled).toBe(false);
    await act(async () => letGoSession(Response.json({ data: profile(userId, t0 + 90 * minute) })));
    await second();
    expect(settled).toBe(settles);
  });
}

test('the page gets its answers when its user is back after a check for another user failed', async () => {
  recordExpiry(iso(t0 + 60 * minute));
  await mount('u1');
  const answerWrite = hold();
  let settled = false;
  void api('/menus/m1', { method: 'PUT', body: '{}' }).then(() => {
    settled = true;
  });
  answer = () => Promise.reject(new TypeError('offline'));
  stored({ checkedAt: now, expiresAt: t0 + 90 * minute, userId: 'u2' });
  await second();
  stored({ userId: 'u1' });
  answer = () => Response.json({ data: profile('u1', t0 + 90 * minute) });
  await answerWrite({ data: {} });
  for (let i = 0; i < 10; i++) await second();
  expect(settled).toBe(true);
});

test('the answer to a write from a replaced impersonation reaches nobody', async () => {
  recordExpiry(iso(t0 + 60 * minute));
  const client = await mount('u1', 'imp1');
  const letGo = hold();
  let settled = false;
  void api<{ data: { id: string } }>('/entries/e1/status', { method: 'POST', body: '{}' })
    .then(({ data }) => client.setQueryData(['entries', 'detail', data.id], data))
    .finally(() => {
      settled = true;
    });
  answer = () => Response.json({ data: profile('u1', t0 + 90 * minute, 'imp2') });
  stored({ checkedAt: now, expiresAt: t0 + 90 * minute, userId: 'u1', impersonationId: 'imp2' });
  await second();
  await second();
  await letGo({ data: { id: 'e1', title: 'Secret plans' } });
  await second();
  expect(settled).toBe(false);
  expect(client.getQueryData<object>(['entries', 'detail', 'e1'])).toBeUndefined();
});

const named = (method: string, path: string) =>
  sent.filter((r) => r.method === method && r.url.endsWith(path)).map((r) => r.headers.get('X-CMS-User'));
const press = (name: string) => act(async () => [...document.querySelectorAll('button')].find((b) => b.textContent === name)?.click());
// The browser session changes hands, but no answer says yet who has it.
async function changeHands(how: 'start' | 'end') {
  recordExpiry(iso(t0 + 60 * minute));
  const beside = how === 'start' ? <ViewAsDialog user={{ id: 'u2', name: 'Una' }} onDone={() => {}} /> : <ImpersonationBanner impersonation={impersonation('imp1')} />;
  const client = await mount('u1', how === 'end' ? 'imp1' : undefined, beside);
  let letGo = (_: Response) => {};
  answer = () => {
    if (sent.at(-1)?.method !== 'GET') return Response.json({ data: impersonation('imp1') });
    return new Promise<Response>((resolve) => (letGo = resolve));
  };
  if (how === 'start') {
    const reason = document.querySelector('textarea');
    if (!reason) throw new Error('no reason field');
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value')?.set?.call(reason, 'check');
      reason.dispatchEvent(new Event('input', { bubbles: true }));
    });
    await press('View as Una');
  } else await press('Exit');
  for (let i = 0; i < 20 && pageOwner.get().typist; i++) await act(async () => new Promise((resolve) => setTimeout(resolve, 0)));
  expect(pageOwner.get().typist).toBeUndefined();
  return { client, session: (user: Profile) => act(async () => letGo(Response.json({ data: user }))) };
}

for (const [how, next, name] of [
  ['start', profile('u2', t0 + 90 * minute, 'imp1'), 'u2/a1'],
  ['end', profile('a1', t0 + 90 * minute), 'a1'],
] as const) {
  test(`a write asked for at the ${how} of a view as another user never goes out, and the next one names the new user`, async () => {
    const { session } = await changeHands(how);
    let settled = false;
    for (const [method, path] of [['PUT', '/menus/m1'], ['PATCH', '/session']] as const) {
      void api(path, { method, body: '{}' }).finally(() => {
        settled = true;
      });
    }
    await second();
    await session(next);
    await second();
    expect(named('PUT', '/menus/m1')).toEqual([]);
    expect(named('PATCH', '/session')).toEqual([]);
    expect(settled).toBe(false);
    answer = () => Response.json({ data: {} });
    await api('/menus/m1', { method: 'PUT', body: '{}' });
    expect(named('PUT', '/menus/m1')).toEqual([name]);
  });
}

test('a view ended before this tab saw it start opens the page again for the same user', async () => {
  const { session } = await changeHands('start');
  const mine = field();
  await api('/impersonation', { method: 'DELETE' });
  await second();
  await session(profile('u1', t0 + 90 * minute));
  await second();
  expect(field()).not.toBe(mine);
  answer = () => Response.json({ data: {} });
  void api('/menus/m1', { method: 'PUT', body: '{}' });
  await second();
  expect(named('PUT', '/menus/m1')).toEqual(['u1']);
});

test('a watcher that comes back during the change still starts the page over', async () => {
  const { session } = await changeHands('end');
  for (const c of cleanups.splice(0)) await c();
  await mount('a1');
  const mine = field();
  await session(profile('a1', t0 + 90 * minute));
  await second();
  expect(field()).not.toBe(mine);
  answer = () => Response.json({ data: {} });
  await api('/menus/m1', { method: 'PUT', body: '{}' });
  expect(named('PUT', '/menus/m1')).toEqual(['a1']);
});

test('an error screen during the change keeps writes back, and the sign-in pages may write', async () => {
  const { client } = await changeHands('start');
  for (const c of cleanups.splice(0)) await c();
  answer = () => Response.json({ detail: 'unauthorized' }, { status: 401 });
  void api('/menus/m1', { method: 'PUT', body: '{}' }).catch(() => {});
  await api('/session', { method: 'DELETE' }).catch(() => {});
  expect(named('PUT', '/menus/m1')).toEqual([]);
  expect(named('DELETE', '/session')).toEqual([null]);
  await expect(requireSession(client, '/')).rejects.toBeDefined();
  void api('/password-reset', { method: 'POST', body: '{}' }).catch(() => {});
  expect(named('POST', '/password-reset')).toEqual([null]);
});

test('a profile change names the user of its page', async () => {
  await mount('u1');
  answer = () => Response.json({ data: {} });
  await api('/session', { method: 'PATCH', body: '{}' });
  await api('/session/avatar', { method: 'PUT', body: '{}' });
  expect([...named('PATCH', '/session'), ...named('PUT', '/session/avatar')]).toEqual(['u1', 'u1']);
});

test('a tag change the last user left unfinished does not hold back the next one', async () => {
  recordExpiry(iso(t0 + 60 * minute));
  const client = await mount('u1');
  answer = () => (sent.at(-1)?.method === 'PUT' ? new Promise(() => {}) : Response.json({ data: [], version: 'v1' }));
  await act(async () => void client.getMutationCache().build(client, entryTermsWrite('e1')).execute({ add: 't1' }));
  await switchTo('u2');
  answer = () => Response.json({ data: [], version: 'v1' });
  await act(async () => client.getMutationCache().build(client, entryTermsWrite('e1')).execute({ add: 't2' }));
  const put = sent.filter((r) => r.method === 'PUT');
  expect(put.map((r) => r.headers.get('X-CMS-User'))).toEqual(['u1', 'u2']);
});

for (const [when, leave] of [
  ['someone else signs in', () => switchTo('u2')],
  [
    'another tab signs out',
    async () => {
      stored({ endedAt: now, signedOutAt: now });
      await second();
    },
  ],
] as const) {
  test(`messages close when ${when}`, async () => {
    recordExpiry(iso(t0 + 60 * minute));
    await mount('u1');
    await act(async () => showToast('Created “Secret plans” as a draft.', { label: 'Open', onClick: () => {} }, { id: 'created:e1' }));
    expect(document.querySelector('.ui-toast')?.textContent).toContain('Secret plans');
    await leave();
    for (let i = 0; i < 20 && document.querySelector('.ui-toast'); i++) await act(async () => new Promise((resolve) => setTimeout(resolve, 10)));
    expect(document.querySelector('.ui-toast')).toBeNull();
  });
}

test('a write still running when another tab signs out shows nothing until the same user is back', async () => {
  recordExpiry(iso(t0 + 60 * minute));
  const client = await mount('u1');
  let finish: (() => void) | undefined;
  answer = () =>
    new Promise<Response>((resolve) => {
      finish = () => resolve(Response.json({ title: 'Secret plans' }));
    });
  void api<{ title: string }>('/entries', { method: 'POST' }).then(({ title }) => {
    client.setQueryData(['entries'], title);
    showToast(`Created “${title}” as a draft.`);
  });
  now += 5000;
  setSystemTime(now);
  stored({ endedAt: now, signedOutAt: now, userId: '' });
  await second();
  await act(async () => finish?.());
  await second();
  expect(client.getQueryData<string>(['entries'])).toBe('old answer');
  expect(document.querySelector('.ui-toast')).toBeNull();
  // The same user signs in again: the page they kept learns how its write went.
  now += 5000;
  setSystemTime(now);
  answer = () => Response.json({ data: profile('u1', now + 60 * minute) });
  stored({ checkedAt: now, expiresAt: now + 60 * minute, userId: 'u1' });
  await second();
  await second();
  expect(document.querySelector('.ui-toast')?.textContent).toContain('Secret plans');
});

test('a write left by a remote sign-out stays unanswered when someone else signs in', async () => {
  recordExpiry(iso(t0 + 60 * minute));
  const client = await mount('u1');
  let finish: (() => void) | undefined;
  answer = () =>
    new Promise<Response>((resolve) => {
      finish = () => resolve(Response.json({ title: 'Secret plans' }));
    });
  let settled = false;
  void api('/entries', { method: 'POST' }).finally(() => {
    settled = true;
  });
  now += 5000;
  setSystemTime(now);
  stored({ endedAt: now, signedOutAt: now, userId: '' });
  await second();
  await act(async () => finish?.());
  now += 5000;
  setSystemTime(now);
  answer = () => Response.json({ data: profile('u2', now + 60 * minute) });
  stored({ checkedAt: now, expiresAt: now + 60 * minute, userId: 'u2' });
  await second();
  await second();
  expect(client.getQueryData(sessionQuery.queryKey)?.id).toBe('u2');
  expect(settled).toBe(false);
});

test('seeing another user stops saves before the session answer arrives', async () => {
  recordExpiry(iso(t0 + 60 * minute));
  await mount('u1');
  let answerSession: (() => void) | undefined;
  answer = () =>
    new Promise<Response>((resolve) => {
      answerSession = () => resolve(Response.json({ data: profile('u2', t0 + 90 * minute) }));
    });
  stored({ checkedAt: now, expiresAt: t0 + 90 * minute, userId: 'u2' });
  await second();
  expect(sessionState.get().savesStopped).toBe(true);
  answerSession?.();
  await second();
});

test('the sign-in dialog can check the session again without a sign-in in shared storage', async () => {
  recordExpiry(iso(t0 + 60 * minute));
  await mount('u1');
  const mine = field();
  mine.value = 'typed';
  await act(async () => sessionState.end());
  answer = () => Response.json({ data: profile('u1', now + 60 * minute) });
  const check = [...document.querySelectorAll('button')].find((b) => b.textContent === 'Check sign-in again');
  expect(check).toBeDefined();
  await act(async () => check?.click());
  await second();
  expect(dialog()).toBeNull();
  expect(field()).toBe(mine);
  expect(field().value).toBe('typed');
});

test('a sign-out that was chosen hides the page behind an opaque backdrop', async () => {
  recordExpiry(iso(t0 + 60 * minute));
  await mount('u1');
  await act(async () => sessionState.end(true));
  expect(dialog()?.textContent).toContain('Your session ended');
  expect(document.querySelector('.ui-scrim')?.className).toContain('ui-scrim-opaque');
  expect(dialog()?.textContent).not.toContain('Your unsaved changes stay on this page.');
});

test('a failed sign-in check shows its own error, not an older password error', async () => {
  recordExpiry(iso(t0 + 60 * minute));
  await mount('u1');
  await act(async () => sessionState.end());
  answer = () => Response.json({ detail: 'The password is wrong.' }, { status: 401 });
  const input = (id: string, value: string) => {
    const el = document.querySelector<HTMLInputElement>(`#${id}`);
    if (!el) throw new Error(`no ${id}`);
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(el, value);
    el.dispatchEvent(new Event('input', { bubbles: true }));
  };
  await act(async () => {
    input('session-email', 'u1@example.com');
    input('session-password', 'wrong');
    [...document.querySelectorAll('button')].find((b) => b.textContent === 'Sign in')?.click();
  });
  expect(dialog()?.textContent).toContain('The password is wrong.');
  answer = () => {
    throw new TypeError('network down');
  };
  await act(async () => {
    [...document.querySelectorAll('button')].find((b) => b.textContent === 'Check sign-in again')?.click();
  });
  for (let i = 0; i < 20 && !dialog()?.textContent?.includes('Could not reach the server.'); i++) {
    await act(async () => new Promise((resolve) => setTimeout(resolve, 0)));
  }
  expect(dialog()?.textContent).toContain('Could not reach the server.');
  expect(dialog()?.textContent).not.toContain('The password is wrong.');
});

test('the session-ended dialog can keep the next session', async () => {
  recordExpiry(iso(t0 + 60 * minute));
  await mount('u1');
  await act(async () => sessionState.end());
  const checkbox = () => dialog()?.querySelector<HTMLElement>('[role="checkbox"]');
  for (let i = 0; i < 20 && !checkbox(); i++) await act(async () => new Promise((resolve) => setTimeout(resolve, 0)));
  answer = () => Response.json({ detail: 'The password is wrong.' }, { status: 401 });
  const box = checkbox();
  expect(box?.getAttribute('aria-checked')).toBe('false');
  // Base UI toggles through its hidden checkbox in the test DOM.
  await act(async () => box?.closest('label')?.querySelector('input')?.click());
  await act(async () => {
    for (const [id, value] of [['session-email', 'u1@example.com'], ['session-password', 'pw']]) {
      const el = document.querySelector<HTMLInputElement>(`#${id}`);
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(el, value);
      el?.dispatchEvent(new Event('input', { bubbles: true }));
    }
    [...document.querySelectorAll('button')].find((b) => b.textContent === 'Sign in')?.click();
  });
  expect(dialog()?.textContent).toContain('The password is wrong.');
  expect(await sent.at(-1)?.json()).toEqual({ email: 'u1@example.com', password: 'pw', keep_signed_in: true });
});

test('the session-ended dialog does not offer to keep the next session while the policy does not allow it', async () => {
  recordExpiry(iso(t0 + 60 * minute));
  await mount('u1');
  allowKeep = false;
  await act(async () => sessionState.end());
  for (let i = 0; i < 20; i++) await act(async () => new Promise((resolve) => setTimeout(resolve, 0)));
  expect(dialog()?.querySelector('#session-password')).not.toBeNull();
  expect(dialog()?.querySelector('[role="checkbox"]')).toBeNull();
});

test('Stay closes the warning even when the session request cannot reach the server', async () => {
  recordExpiry(iso(t0 + 4 * minute));
  await mount();
  expect(dialog()).not.toBeNull();
  answer = () => {
    throw new TypeError('network down');
  };
  await act(async () => {
    [...document.querySelectorAll('button')].find((b) => b.textContent === 'Stay signed in')?.click();
  });
  await second();
  expect(dialog()).toBeNull();
});

test('the same user signing in again keeps the form as typed and marks the data under it old', async () => {
  recordExpiry(iso(t0 + 60 * minute));
  const client = await mount('u1');
  const mine = field();
  mine.value = 'typed';
  await act(async () => sessionState.end());
  expect(dialog()?.textContent).toContain('Sign in again as u1@example.com');
  now += 5000;
  setSystemTime(now);
  answer = () => Response.json({ data: profile('u1', now + 60 * minute) });
  // Signed in on the sign-in page in another tab.
  stored({ checkedAt: now, expiresAt: now + 60 * minute, userId: 'u1' });
  await second();
  await second();
  expect(dialog()).toBeNull();
  expect(field()).toBe(mine);
  expect(field().value).toBe('typed');
  expect(client.getQueryState(['entries'])?.isInvalidated).toBe(true);
});

test('a write left behind by an error screen does not hold up the next one of its kind', async () => {
  const client = await mount('u1');
  let ran = false;
  const write = (mutationFn: () => Promise<unknown>) =>
    void client.getMutationCache().build(client, { scope: { id: 'terms-e1' }, mutationFn }).execute(undefined);
  write(() => new Promise(() => {}));
  for (const c of cleanups.splice(0)) await c();
  write(async () => {
    ran = true;
  });
  await second();
  expect(ran).toBe(true);
});

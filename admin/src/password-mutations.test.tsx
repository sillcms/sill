/// <reference types="bun" />
import { capabilitiesFor, editsOwnPublished } from './test-capabilities';
import './test-dom';
import { afterEach, describe, expect, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRootRoute, createRouter, type RouteComponent, RouterProvider } from '@tanstack/react-router';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { securityKeys } from './account-security';
import { type Profile, sessionQuery } from './api';
import { DeleteAccountSection } from './delete-account';
import { Route as AcceptInviteRoute } from './routes/accept-invite';
import { Route as AccountRoute } from './routes/_app/account/index';
import { Route as ResetPasswordRoute } from './routes/reset-password';
import { sessionState } from './session-expiry';
import { SessionWatch } from './SessionDialogs';

// A finished mutation keeps its variables, so every form that sends a password
// has to take it out of the query client's mutation cache once it has the answer.

const PASSWORD = 'correct horse battery';
const me: Profile = {
  id: 'u1',
  email: 'a@example.com',
  name: 'Ada',
  role: 'author',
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
  capabilities: capabilitiesFor('author'),
  edits_own_published: editsOwnPublished('author'),
};

const realFetch = globalThis.fetch;
const cleanups: (() => Promise<void>)[] = [];
afterEach(async () => {
  for (const c of cleanups.splice(0)) await c();
  sessionState.signedIn();
  globalThis.fetch = realFetch;
  window.history.replaceState(null, '', '/');
  document.body.innerHTML = '';
});

function page(component: RouteComponent | undefined): RouteComponent {
  if (!component) throw new Error('the route has no component');
  return component;
}

async function mount(Component: RouteComponent) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
  client.setQueryData(sessionQuery.queryKey, me);
  client.setQueryData(securityKeys.emailChange, null);
  client.setQueryData(['password-requirements'], { min_length: 12, max_length: 128 });
  const router = createRouter({
    routeTree: createRootRoute({ component: Component }),
    history: createMemoryHistory({ initialEntries: ['/'] }),
    origin: 'http://localhost',
  });
  await router.load();
  const host = document.body.appendChild(document.createElement('div'));
  const mounted = createRoot(host);
  cleanups.push(() => act(async () => mounted.unmount()));
  await act(async () =>
    mounted.render(
      <QueryClientProvider client={client}>
        <RouterProvider router={router} />
      </QueryClientProvider>,
    ),
  );
  return { client, router };
}

const text = () => document.body.textContent ?? '';
async function until(check: () => boolean, what: string) {
  for (let i = 0; i < 100; i++) {
    if (check()) return;
    await act(async () => new Promise((resolve) => setTimeout(resolve, 2)));
  }
  throw new Error(`timed out waiting for ${what}`);
}
const press = async (label: string) => {
  const found = [...document.querySelectorAll('button')].find((b) => b.textContent === label);
  if (!found) throw new Error(`no button ${label}`);
  await act(async () => found.click());
};
async function fill(selector: string, value: string) {
  const inputs = document.querySelectorAll<HTMLInputElement>(selector);
  if (inputs.length === 0) throw new Error(`no ${selector}`);
  await act(async () => {
    for (const el of inputs) {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(el, value);
      el.dispatchEvent(new Event('input', { bubbles: true }));
    }
  });
}

// Answers the password request once with a refusal and then with the given success.
function answer(path: string, method: string, success: () => Response) {
  const sent: string[] = [];
  globalThis.fetch = Object.assign(
    async (input: Parameters<typeof fetch>[0], init?: RequestInit) => {
      const url = new URL(String(input), 'http://localhost');
      if (url.pathname === `/api/v1/admin${path}` && init?.method === method) {
        sent.push(String(init.body));
        return sent.length === 1 ? Response.json({ detail: 'Refused once.' }, { status: 422 }) : success();
      }
      if (url.pathname.endsWith('/invite/lookup')) {
        return Response.json({ data: { email: 'a@example.com', role: 'author', invited_by_name: 'Admin', expires_at: '2027-01-01T00:00:00Z' } });
      }
      return new Promise<Response>(() => {});
    },
    { preconnect: realFetch.preconnect },
  );
  return sent;
}

const done = () => new Response(null, { status: 204 });
const forms: { name: string; component: () => RouteComponent; hash?: string; open?: string; submit: string; path: string; method: string; success: () => Response; finished: (path: string) => boolean }[] = [
  {
    name: 'reset password', component: () => page(ResetPasswordRoute.options.component), hash: '#token=t1',
    submit: 'Save password', path: '/password-reset', method: 'POST', success: done, finished: () => text().includes('Password saved'),
  },
  {
    name: 'accept an invite', component: () => page(AcceptInviteRoute.options.component), hash: '#token=t1',
    submit: 'Create account', path: '/invite/accept', method: 'POST',
    success: () => Response.json({ data: {} }, { status: 201 }), finished: (path) => path === '/login',
  },
  {
    name: 'delete the account', component: () => DeleteAccountSection, open: 'Delete my account…',
    submit: 'Delete account', path: '/session/account', method: 'DELETE', success: done, finished: (path) => path === '/login',
  },
  {
    name: 'change the email', component: () => page(AccountRoute.options.component), open: 'Change email',
    submit: 'Send confirmation', path: '/session/email-change', method: 'POST',
    success: () => Response.json({ data: { new_email: 'new@example.com', expires_at: '2027-01-01T00:00:00Z' } }, { status: 202 }),
    finished: () => text().includes('A confirmation link was sent to'),
  },
];

describe('a sent password leaves the mutation cache', () => {
  for (const form of forms) {
    test(form.name, async () => {
      const sent = answer(form.path, form.method, form.success);
      if (form.hash) window.history.replaceState(null, '', `/${form.hash}`);
      const { client, router } = await mount(form.component());
      if (form.open) await press(form.open);
      const submit = () => [...document.querySelectorAll('button')].some((b) => b.textContent === form.submit);
      await until(submit, 'the form');
      if (document.querySelector('#accept-name')) await fill('#accept-name', 'Ada');
      if (form.name === 'change the email') await fill('[role="dialog"] input[type="email"]', 'new@example.com');
      await fill('input[type="password"]', PASSWORD);

      await press(form.submit);
      await until(() => sent.length === 1, 'the refused request');
      expect(sent[0]).toContain(PASSWORD);
      await until(() => client.getMutationCache().getAll().length === 0, 'the refused password to go');
      expect(submit()).toBe(true);

      await press(form.submit);
      await until(() => sent.length === 2, 'the accepted request');
      await until(() => client.getMutationCache().getAll().length === 0, 'the accepted password to go');
      await until(() => form.finished(router.state.location.pathname), 'the result');
    });
  }

  test('the sign-in dialog, once a second step is needed', async () => {
    globalThis.fetch = Object.assign(
      async (_input: Parameters<typeof fetch>[0], init?: RequestInit) =>
        init?.method === 'POST'
          ? Response.json({ data: { two_factor_required: true, setup_required: false, method: 'totp', can_trust_browser: false, can_use_recovery_code: true } }, { status: 202 })
          : new Promise<Response>(() => {}),
      { preconnect: realFetch.preconnect },
    );
    const { client } = await mount(SessionWatch);
    await act(async () => sessionState.end());
    await fill('#session-email', 'a@example.com');
    await fill('#session-password', PASSWORD);
    await press('Sign in');
    await until(() => text().includes('This account needs a second step.'), 'the second step');
    await until(() => client.getMutationCache().getAll().length === 0, 'the password to go');
  });
});

test('closing the delete dialog clears the typed password', async () => {
  await mount(DeleteAccountSection);
  await press('Delete my account…');
  await fill('input[type="password"]', PASSWORD);
  await press('Keep my account');
  await press('Delete my account…');
  await until(() => document.querySelector('input[type="password"]') !== null, 'the dialog');
  expect(document.querySelector<HTMLInputElement>('input[type="password"]')?.value).toBe('');
});

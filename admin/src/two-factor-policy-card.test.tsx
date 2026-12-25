/// <reference types="bun" />
import './test-dom';
import { afterEach, expect, test } from 'bun:test';
import { QueryClient, QueryClientProvider, useQuery } from '@tanstack/react-query';
import { createMemoryHistory, createRootRoute, createRouter, RouterProvider } from '@tanstack/react-router';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { formatShortDate } from './format';
import { type TwoFactorPolicy, twoFactorPolicyQuery } from './security-policies';
import { roleList } from './test-capabilities';
import { TwoStepBanner } from './shell/TwoStepBanner';
import { TwoFactorPolicyCard } from './two-factor-policy-card';

const realFetch = globalThis.fetch;
afterEach(() => {
  globalThis.fetch = realFetch;
  document.body.innerHTML = '';
});

const policy: TwoFactorPolicy = {
  required_roles: ['author', 'administrator'],
  grace_days: 0,
  allowed_methods: ['totp', 'passkey'],
  allow_trusted_browsers: false,
  people: [
    { role: 'administrator', with_second_step: 1, without_second_step: 0 },
    { role: 'editor', with_second_step: 2, without_second_step: 3 },
    { role: 'author', with_second_step: 0, without_second_step: 1 },
    { role: 'contributor', with_second_step: 0, without_second_step: 0 },
  ],
  updated_at: '2026-12-01T00:00:00Z',
};

async function mount(component: () => React.ReactNode, client = new QueryClient()) {
  const router = createRouter({
    routeTree: createRootRoute({ component }),
    history: createMemoryHistory({ initialEntries: ['/'] }),
    origin: 'http://admin.test',
  });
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
  await act(async () => router.load());
  return { host, unmount: () => act(async () => mounted.unmount()) };
}

async function settle(check: () => boolean, what: string) {
  for (let i = 0; i < 100; i++) {
    await act(async () => new Promise((resolve) => setTimeout(resolve, 2)));
    if (check()) return;
  }
  throw new Error(`timed out waiting for ${what}`);
}

test('the two-step card says who is missing and saves the days with the roles', async () => {
  const sent: unknown[] = [];
  const answer = Promise.withResolvers<void>();
  globalThis.fetch = Object.assign(
    async (_input: RequestInfo | URL, init?: RequestInit) => {
      const input = JSON.parse(String(init?.body));
      sent.push(input);
      await answer.promise;
      return Response.json({ data: { ...policy, ...input } });
    },
    { preconnect: realFetch.preconnect },
  );
  const client = new QueryClient();
  client.setQueryData(twoFactorPolicyQuery.queryKey, policy);
  const { host, unmount } = await mount(() => {
    const { data } = useQuery({ ...twoFactorPolicyQuery, staleTime: Infinity });
    return data ? <TwoFactorPolicyCard roles={roleList().data} policy={data} unavailable={false} /> : null;
  }, client);
  const button = (text: string) => [...host.querySelectorAll('button')].find((b) => b.textContent === text);
  const days = host.querySelector<HTMLInputElement>('input[type="number"]');
  if (!days) throw new Error('no field for the days');
  const type = (text: string) =>
    act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(days, text);
      days.dispatchEvent(new Event('input', { bubbles: true }));
    });
  const toggle = (role: string) =>
    act(async () => [...host.querySelectorAll('label')].find((l) => l.textContent === role)?.querySelector('input')?.click());
  try {
    expect([...host.querySelectorAll('.pg-note')].slice(0, 4).map((p) => p.textContent)).toEqual([
      '1 of 1 person has a second step.',
      '2 of 5 people have a second step. Show who has none with the role Editor',
      '0 of 1 person has a second step. Show who has none with the role Author',
      'Nobody has this role.',
    ]);
    const link = new URL(host.querySelector('a')?.getAttribute('href') ?? '', 'http://admin.test');
    expect(link.pathname).toBe('/users');
    expect(Object.fromEntries(link.searchParams)).toEqual({ tab: 'people', page: '1', role: 'editor', status: 'active', secondStep: 'missing' });

    expect(button('Save')?.disabled).toBe(true);
    await toggle('Administrator');
    await toggle('Administrator');
    expect(button('Save')?.disabled).toBe(true);

    for (const wrong of ['91', '-1', '1.5', '']) {
      await type(wrong);
      await act(async () => button('Save')?.click());
      await settle(() => host.textContent?.includes('Enter a whole number from 0 to 90.') ?? false, `the error for "${wrong}"`);
    }
    expect(sent).toEqual([]);

    await type('14');
    await toggle('Editor');
    await act(async () => button('Save')?.click());
    await settle(() => sent.length > 0, 'the save');
    const saving = button('Saving…');
    expect(saving?.disabled).toBe(false);
    expect(saving?.getAttribute('aria-disabled')).toBe('true');
    await act(async () => saving?.click());
    answer.resolve();
    await settle(() => button('Save')?.disabled === true, 'the card to be clean');
    expect(sent).toEqual([
      { required_roles: ['administrator', 'editor', 'author'], grace_days: 14, allowed_methods: ['totp', 'passkey'], allow_trusted_browsers: false },
    ]);
  } finally {
    answer.resolve();
    await unmount();
    client.clear();
  }
});

test('the two-step card keeps one method on and saves which count and whether browsers can be trusted', async () => {
  const sent: unknown[] = [];
  globalThis.fetch = Object.assign(
    async (_input: RequestInfo | URL, init?: RequestInit) => {
      const input = JSON.parse(String(init?.body));
      sent.push(input);
      if (sent.length === 1) {
        const message = "add a passkey to an administrator's account first, or no administrator could sign in";
        return Response.json({ detail: message, errors: [{ field: 'allowed_methods', message }] }, { status: 422 });
      }
      return Response.json({ data: { ...policy, ...input } });
    },
    { preconnect: realFetch.preconnect },
  );
  const client = new QueryClient();
  const { host, unmount } = await mount(() => <TwoFactorPolicyCard roles={roleList().data} policy={policy} unavailable={false} />, client);
  const save = () => act(async () => [...host.querySelectorAll('button')].find((b) => b.textContent === 'Save')?.click());
  const label = (text: string) => [...host.querySelectorAll('label')].find((l) => l.textContent === text);
  const toggle = (text: string) => act(async () => label(text)?.querySelector('input')?.click());
  const toggleState = (text: string) => {
    const el = label(text)?.querySelector('[role="switch"]');
    return [el?.getAttribute('aria-checked'), el?.getAttribute('aria-disabled') ?? 'false'];
  };
  try {
    expect(toggleState('Let people trust a browser for 30 days')).toEqual(['false', 'false']);
    await toggle('Authenticator app');
    expect(toggleState('Authenticator app')).toEqual(['false', 'false']);
    expect(toggleState('Passkey')).toEqual(['true', 'true']);
    await act(async () => [...host.querySelectorAll('button')].find((b) => b.textContent === 'Discard')?.click());
    expect(toggleState('Authenticator app')).toEqual(['true', 'false']);
    await toggle('Authenticator app');

    await save();
    await settle(() => host.querySelector('[role="alert"]')?.textContent?.includes("administrator's account first") ?? false, 'the refusal');
    await toggle('Authenticator app');
    await toggle('Passkey');
    await toggle('Let people trust a browser for 30 days');
    await save();
    await settle(() => sent.length === 2, 'the save');
    const kept = { required_roles: ['administrator', 'author'], grace_days: 0 };
    expect(sent).toEqual([
      { ...kept, allowed_methods: ['passkey'], allow_trusted_browsers: false },
      { ...kept, allowed_methods: ['totp'], allow_trusted_browsers: true },
    ]);
  } finally {
    await unmount();
    client.clear();
  }
});

test('the banner gives the day sign-in starts to ask and a way to set it up', async () => {
  const deadline = '2027-01-08T10:00:00Z';
  const { host, unmount } = await mount(() => <TwoStepBanner deadline={deadline} />);
  try {
    expect(host.textContent).toContain(`From ${formatShortDate(deadline)}, you can't sign in without it.`);
    expect(host.querySelector('a')?.getAttribute('href')).toBe('/account/security');
  } finally {
    await unmount();
  }
});

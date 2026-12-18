/// <reference types="bun" />
import './test-dom';
import { afterEach, expect, test } from 'bun:test';
import { QueryClient, QueryClientProvider, useQuery } from '@tanstack/react-query';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { SessionPolicyCard } from './session-policy-card';
import { sessionPolicyQuery } from './security-policies';

// The security page passes the cached policy, which the save updates.
function CachedCard() {
  const { data } = useQuery({ ...sessionPolicyQuery, staleTime: Infinity });
  return data ? <SessionPolicyCard policy={data} /> : null;
}

const realFetch = globalThis.fetch;
afterEach(() => {
  globalThis.fetch = realFetch;
});

test('saving 120 minutes leaves the session card clean once it reads back as 2 hours', async () => {
  globalThis.fetch = Object.assign(
    async (_input: RequestInfo | URL, init?: RequestInit) =>
      Response.json({ data: { ...JSON.parse(String(init?.body)), updated_at: '2026-12-17T00:00:00Z' } }),
    { preconnect: realFetch.preconnect },
  );
  const client = new QueryClient();
  client.setQueryData(sessionPolicyQuery.queryKey, {
    idle_timeout_seconds: 1800,
    absolute_lifetime_seconds: 86400,
    updated_at: '2026-01-01T00:00:00Z',
  });
  const host = document.createElement('div');
  document.body.append(host);
  const mounted = createRoot(host);
  try {
    await act(async () => {
      mounted.render(
        <QueryClientProvider client={client}>
          <CachedCard />
        </QueryClientProvider>,
      );
    });
    const idle = host.querySelector<HTMLInputElement>('input[type="number"]');
    if (!idle) throw new Error('no idle input');
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(idle, '120');
      idle.dispatchEvent(new Event('input', { bubbles: true }));
    });
    const save = () => [...host.querySelectorAll('button')].find((b) => b.textContent === 'Save');
    expect(save()?.disabled).toBe(false);
    await act(async () => save()?.click());
    for (let i = 0; i < 50 && !save()?.disabled; i++) {
      await act(async () => new Promise((resolve) => setTimeout(resolve, 10)));
    }
    expect(save()?.disabled).toBe(true);
    expect(host.querySelector<HTMLInputElement>('input[type="number"]')?.value).toBe('2');
  } finally {
    await act(async () => mounted.unmount());
  }
});

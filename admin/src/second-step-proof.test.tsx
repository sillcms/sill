/// <reference types="bun" />
import './test-dom';
import { afterEach, expect, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { api } from './api';
import { SecondStepProofGate } from './second-step-proof';
import { finishSecondStepProof, listenForSecondStepProof } from './second-step-proof-requests';

const realFetch = globalThis.fetch;
let unmount: (() => Promise<void>) | undefined;

afterEach(async () => {
  await unmount?.();
  unmount = undefined;
  globalThis.fetch = realFetch;
  document.body.innerHTML = '';
  finishSecondStepProof(false);
  await new Promise((resolve) => setTimeout(resolve, 60));
});

async function openGate() {
  const root = createRoot(document.body.appendChild(document.createElement('div')));
  unmount = () => act(async () => root.unmount());
  await act(async () => root.render(<QueryClientProvider client={new QueryClient()}><SecondStepProofGate /></QueryClientProvider>));
  await settle();
}

async function type(value: string) {
  const field = document.querySelector<HTMLInputElement>('input[type="password"]');
  if (!field) throw new Error('no password field');
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(field, value);
    field.dispatchEvent(new Event('input', { bubbles: true }));
  });
}

async function press(name: string) {
  const button = [...document.querySelectorAll('button')].find((candidate) => candidate.textContent === name);
  if (!button) throw new Error(`no ${name} button`);
  await act(async () => button.click());
  await settle();
}

const settle = () => act(async () => { await new Promise((resolve) => setTimeout(resolve, 30)); });

function fakeFetch(answer: (path: string, init?: RequestInit) => Response | Promise<Response>) {
  const sent: { path: string; body: string; idempotency: string | null }[] = [];
  globalThis.fetch = Object.assign(
    async (input: RequestInfo | URL, init?: RequestInit) => {
      const path = String(input).replace('/api/v1/admin', '');
      const headers = new Headers(init?.headers);
      sent.push({ path, body: init?.body ? String(init.body) : '', idempotency: headers.get('Idempotency-Key') });
      return answer(path, init);
    },
    { preconnect: realFetch.preconnect },
  );
  return sent;
}

test('the proof dialog retries the first request once with the same body and idempotency key', async () => {
  let trustedAnswer = true;
  const sent = fakeFetch((path) => {
    if (path === '/tokens') {
      const first = sent.filter((entry) => entry.path === '/tokens').length === 1;
      if (first) return Response.json({ detail: 'second step proof is required', code: 'second_step_required' }, { status: 403 });
      return Response.json({ data: { id: 'tok1' } }, { status: 201 });
    }
    if (path === '/session/proof') {
      if (trustedAnswer) {
        trustedAnswer = false;
        return Response.json({ detail: 'enter a current authenticator code or use a passkey' }, { status: 401 });
      }
      return new Response(null, { status: 204 });
    }
    return new Response(null, { status: 404 });
  });
  const host = document.body.appendChild(document.createElement('div'));
  const root = createRoot(host);
  unmount = () => act(async () => root.unmount());
  const queryClient = new QueryClient();
  await act(async () => root.render(<QueryClientProvider client={queryClient}><SecondStepProofGate /></QueryClientProvider>));
  await settle();

  let created: unknown;
  let failed: unknown;
  const writing = api('/tokens', {
    method: 'POST',
    body: JSON.stringify({ name: 'agent' }),
    headers: { 'Idempotency-Key': 'same-key' },
  }).then(
    (result) => { created = result; },
    (err) => { failed = err; },
  );
  await settle();
  expect(document.body.textContent).toContain("Confirm it's you");

  const password = document.querySelector<HTMLInputElement>('input[type="password"]');
  if (!password) throw new Error('no password field');
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(password, 'pw');
    password.dispatchEvent(new Event('input', { bubbles: true }));
  });
  const continueButton = () => {
    const button = [...document.querySelectorAll('button')].find((candidate) => candidate.textContent === 'Continue');
    if (!button) throw new Error('no Continue button');
    return button;
  };
  await act(async () => continueButton().click());
  await settle();
  expect(document.body.textContent).toContain('This browser skipped the second step at sign-in.');

  const code = document.querySelector<HTMLInputElement>('input[inputmode="numeric"]');
  if (!code) throw new Error('no code field');
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(code, '123456');
    code.dispatchEvent(new Event('input', { bubbles: true }));
  });
  await act(async () => continueButton().click());
  await writing;
  await settle();

  expect(failed).toBeUndefined();
  expect(created).toEqual({ data: { id: 'tok1' } });
  expect(sent.filter((entry) => entry.path === '/tokens')).toEqual([
    { path: '/tokens', body: '{"name":"agent"}', idempotency: 'same-key' },
    { path: '/tokens', body: '{"name":"agent"}', idempotency: 'same-key' },
  ]);
  expect(sent.filter((entry) => entry.path === '/session/proof').map((entry) => entry.body)).toEqual(['{"password":"pw"}', '{"password":"pw","code":"123456"}']);
  expect(document.body.textContent).not.toContain("Confirm it's you");
});

test('cancel leaves the refused write unsent and says nothing changed', async () => {
  const sent = fakeFetch(() => Response.json({ detail: 'second step proof is required', code: 'second_step_required' }, { status: 403 }));
  let opened = 0;
  const stop = listenForSecondStepProof(() => opened++);
  let failure: unknown;
  const writing = api('/tokens', { method: 'POST', body: '{"name":"agent"}' }).catch((err) => { failure = err; });
  await new Promise((resolve) => setTimeout(resolve, 0));
  expect(opened).toBe(1);
  finishSecondStepProof(false);
  await writing;
  stop();

  expect(failure).toMatchObject({ status: 403, message: 'Nothing changed.' });
  expect(sent).toHaveLength(1);
});

const refused = () => Response.json({ detail: 'second step proof is required', code: 'second_step_required' }, { status: 403 });

test('a request that waits ends when the dialog goes away with its page', async () => {
  fakeFetch(refused);
  await openGate();
  let first: unknown;
  void api('/tokens', { method: 'POST' }).catch((err) => { first = err; });
  await settle();
  await unmount?.();
  await settle();
  expect(first).toMatchObject({ status: 403, message: 'Nothing changed.' });

  // Signed in again: the next request opens a dialog of its own.
  await openGate();
  void api('/tokens', { method: 'POST' }).catch(() => undefined);
  await settle();
  expect(document.body.textContent).toContain("Confirm it's you");
});

test('the password is sent as it was typed', async () => {
  const sent = fakeFetch((path) => (path === '/session/proof' ? new Response(null, { status: 204 }) : refused()));
  await openGate();
  void api('/tokens', { method: 'POST' }).catch(() => undefined);
  await settle();
  await type(' long passphrase ');
  await press('Continue');
  expect(sent.filter((entry) => entry.path === '/session/proof').map((entry) => entry.body)).toEqual(['{"password":" long passphrase "}']);
});

test('cancel also stops a proof that is on its way', async () => {
  let signal: AbortSignal | null | undefined;
  fakeFetch((path, init) => {
    if (path !== '/session/proof') return refused();
    signal = init?.signal;
    return new Promise<Response>(() => undefined);
  });
  await openGate();
  void api('/tokens', { method: 'POST' }).catch(() => undefined);
  await settle();
  await type('pw');
  await press('Continue');
  expect(signal?.aborted).toBe(false);
  await press('Cancel');
  expect(signal?.aborted).toBe(true);
});

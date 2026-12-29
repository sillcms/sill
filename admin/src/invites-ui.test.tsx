/// <reference types="bun" />
import './test-dom';
import { afterEach, expect, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { InvitesTable } from './invites-ui';
import type { Invite } from './users';

const realFetch = globalThis.fetch;
const realClipboard = Object.getOwnPropertyDescriptor(navigator, 'clipboard');
const roots: Root[] = [];

afterEach(() => {
  globalThis.fetch = realFetch;
  if (realClipboard) Object.defineProperty(navigator, 'clipboard', realClipboard);
  else Reflect.deleteProperty(navigator, 'clipboard');
  for (const root of roots.splice(0)) root.unmount();
  document.body.innerHTML = '';
});

function invite(change: Partial<Invite> = {}): Invite {
  return {
    id: 'invite-1',
    email: 'person@example.org',
    role: 'author',
    can_publish: true,
    note: '',
    invited_by: 'u1',
    invited_by_name: 'Admin',
    status: 'pending',
    email_status: 'sent',
    sent_at: '2026-12-01T10:00:00Z',
    expires_at: '2027-01-01T10:00:00Z',
    used_at: null,
    revoked_at: null,
    created_at: '2026-12-01T10:00:00Z',
    ...change,
  };
}

async function settle(check: () => boolean, what: string) {
  for (let i = 0; i < 100; i++) {
    await act(async () => new Promise((resolve) => setTimeout(resolve, 1)));
    if (check()) return;
  }
  throw new Error(`timed out waiting for ${what}`);
}

async function renderInvites(row: Invite) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const host = document.createElement('div');
  document.body.append(host);
  const root = createRoot(host);
  roots.push(root);
  await act(async () => {
    root.render(
      <QueryClientProvider client={client}>
        <InvitesTable invites={[row]} meId="u1" loading={false} busy={false} />
      </QueryClientProvider>,
    );
  });
}

function fakeApi(row: Invite, link: string) {
  globalThis.fetch = Object.assign(
    async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url === '/api/v1/admin/roles') return Response.json({ data: [], assignable: [] });
      if (init?.method === 'POST' && url === `/api/v1/admin/invites/${row.id}/link`) return Response.json({ data: { ...row, link } });
      return new Promise<Response>(() => {});
    },
    { preconnect: realFetch.preconnect },
  );
}

async function click(element: Element | null | undefined, what: string) {
  if (!(element instanceof HTMLElement)) throw new Error(`${what} is not rendered`);
  await act(async () => element.click());
}

function menuItem(text: string) {
  return [...document.querySelectorAll<HTMLElement>('[role="menuitem"]')].find((item) => item.textContent === text);
}

function button(text: string) {
  return [...document.querySelectorAll('button')].find((item) => item.textContent === text);
}

async function openCopyConfirm(row: Invite) {
  await click(document.querySelector(`button[aria-label="Actions for ${row.email}"]`), 'the invite actions');
  await settle(() => menuItem('Copy link') !== undefined, 'the Copy link menu item');
  await click(menuItem('Copy link'), 'the Copy link menu item');
  await settle(() => document.querySelector('[role="alertdialog"]') !== null, 'the new-link confirmation');
}

async function copyNewLink() {
  await click(button('Copy new link'), 'the Copy new link button');
  await settle(() => document.querySelector('[role="dialog"]') !== null, 'the invite link dialog');
  const dialog = document.querySelector('[role="dialog"]');
  if (!dialog) throw new Error('the invite link dialog is not rendered');
  return dialog;
}

test('the new-link confirmation names the emailed link of an emailed invite', async () => {
  const row = invite();
  fakeApi(row, 'http://localhost/accept-invite#token=made-up');
  await renderInvites(row);
  await openCopyConfirm(row);
  expect(document.querySelector('[role="alertdialog"]')?.textContent).toContain(
    'This replaces the emailed link: the link already sent to person@example.org stops working.',
  );
});

for (const sentAt of [null, '2026-12-01T10:00:00Z']) test(`the new-link confirmation of a link-only invite with sent_at ${sentAt} does not call its earlier link emailed`, async () => {
  const row = invite({ email_status: 'not_sent', sent_at: sentAt });
  fakeApi(row, 'http://localhost/accept-invite#token=made-up');
  await renderInvites(row);
  await openCopyConfirm(row);
  expect(document.querySelector('[role="alertdialog"]')?.textContent).toContain('This replaces the earlier link, which stops working.');
});

test('a copied invite link on another origin opens the dialog with an ADMIN_URL warning', async () => {
  const row = invite({ email_status: 'not_sent', sent_at: null });
  const link = 'http://localhost:5173/accept-invite#token=made-up';
  fakeApi(row, link);
  Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText: async () => {} } });
  await renderInvites(row);
  await openCopyConfirm(row);
  const dialog = await copyNewLink();
  expect(dialog.textContent).toContain(
    "This link opens http://localhost:5173, but you are using http://localhost. If people can't open it, set ADMIN_URL on the server and make a new link.",
  );
});

test('the copy dialog for a link on the same origin has no origin warning', async () => {
  const row = invite({ email_status: 'not_sent', sent_at: null });
  fakeApi(row, 'http://localhost/accept-invite#token=made-up');
  Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText: () => Promise.reject(new Error('denied')) } });
  await renderInvites(row);
  await openCopyConfirm(row);
  const dialog = await copyNewLink();
  expect(dialog.textContent).toContain('The link could not be copied for you. Select it and copy it by hand.');
  expect(dialog.textContent).not.toContain('This link opens');
});

test('clicking the invite link field selects the whole link after the selection moved', async () => {
  const row = invite({ email_status: 'not_sent', sent_at: null });
  const link = 'http://localhost/accept-invite#token=made-up';
  fakeApi(row, link);
  Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText: () => Promise.reject(new Error('denied')) } });
  await renderInvites(row);
  await openCopyConfirm(row);
  const dialog = await copyNewLink();
  const field = dialog.querySelector<HTMLInputElement>('input[aria-label="Invite link"]');
  if (!field) throw new Error('the invite link field is not rendered');
  field.focus();
  field.setSelectionRange(0, 1);
  await click(field, 'the invite link field');
  expect([field.selectionStart, field.selectionEnd]).toEqual([0, link.length]);
});

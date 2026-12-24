/// <reference types="bun" />
import { afterEach, expect, test } from 'bun:test';
import { createMemoryHistory, createRootRoute, createRoute, createRouter } from '@tanstack/react-router';
import { api, logout } from './api';
import { leaveAfterSignOut } from './auth';
import { pageOwner } from './session-expiry';

const realFetch = globalThis.fetch;
const realDocument = Object.getOwnPropertyDescriptor(globalThis, 'document');

afterEach(() => {
  globalThis.fetch = realFetch;
  if (realDocument) Object.defineProperty(globalThis, 'document', realDocument);
  else Reflect.deleteProperty(globalThis, 'document');
});

function fakeSignOutStatus(status: number) {
  globalThis.fetch = Object.assign(
    async () => new Response(JSON.stringify({ detail: 'sign-out failed' }), { status, headers: { 'Content-Type': 'application/json' } }),
    { preconnect: realFetch.preconnect },
  );
}

test('sign-out leaves past an unsaved-changes guard that would say Stay', async () => {
  const root = createRootRoute();
  const editor = createRoute({ getParentRoute: () => root, path: '/editor' });
  const login = createRoute({ getParentRoute: () => root, path: '/login' });
  const history = createMemoryHistory({ initialEntries: ['/editor'] });
  const router = createRouter({ routeTree: root.addChildren([editor, login]), history, isServer: false, origin: 'http://admin.test' });
  await router.load();
  // The history consults blockers only where a document exists; use a stub so
  // the real happy-dom document does not observe the simulated navigation.
  Object.defineProperty(globalThis, 'document', { value: {}, configurable: true, writable: true });
  let asked = 0;
  history.block({
    blockerFn: () => {
      asked++;
      return true; // block: the user chose Stay
    },
  });
  let cleared = false;
  await leaveAfterSignOut((opts) => router.navigate(opts), () => {
    cleared = true;
  });
  expect(asked).toBe(0);
  expect(history.location.pathname).toBe('/login');
  expect(cleared).toBe(true);
});

test('a 401 from DELETE /session means the session is already signed out', async () => {
  fakeSignOutStatus(401);
  await expect(logout()).resolves.toBeUndefined();
});

test('a server failure from DELETE /session stays retryable', async () => {
  fakeSignOutStatus(500);
  await expect(logout()).rejects.toMatchObject({ status: 500 });
});

test('a network failure from DELETE /session stays retryable', async () => {
  globalThis.fetch = Object.assign(
    async () => {
      throw new TypeError('network down');
    },
    { preconnect: realFetch.preconnect },
  );
  await expect(logout()).rejects.toBeInstanceOf(TypeError);
});

test('signing out removes the kept drafts and comment text of this browser', async () => {
  const { saveDraft, readDrafts } = await import('./editor/draft-store');
  type EntryFormValues = import('./editor/form').EntryFormValues;
  const { commentDrafts } = await import('./editor/comment-drafts');
  const form: EntryFormValues = {
    title: 't',
    slug: 's',
    body: [],
    seo: { title: '', description: '', canonical: '', robots: '', og_image: '', ai_usage: { search: 'follow', ai_input: 'follow', ai_train: 'follow' } },
    translation_status: '',
    cover_media_id: null,
    fields: {},
  };
  saveDraft(localStorage, 'u1', 'e1', 'p1-1', { base: form, values: form }, Date.now());
  commentDrafts.setReply('e1', 't1', 'unsent');
  await leaveAfterSignOut(async () => {}, () => {});
  expect(readDrafts(localStorage, 'u1', 'e1')).toEqual([]);
  expect(commentDrafts.snapshot('e1')).toBeNull();
});

test('an answer that arrives after signing out reaches nobody, and the next page names its own user', async () => {
  const waiting: ((res: Response) => void)[] = [];
  const typists: (string | null)[] = [];
  globalThis.fetch = Object.assign(
    (_: RequestInfo | URL, init?: RequestInit) => {
      typists.push(new Headers(init?.headers).get('X-CMS-User'));
      return new Promise<Response>((resolve) => waiting.push(resolve));
    },
    { preconnect: realFetch.preconnect },
  );
  pageOwner.open('u1');
  let settled = false;
  const done = () => {
    settled = true;
  };
  api('/entries', { method: 'POST', body: '{}' }).then(done, done);
  await leaveAfterSignOut(async () => {}, () => {});
  pageOwner.open('u2');
  waiting.splice(0).forEach((resolve) => resolve(Response.json({ data: { title: 'Secret plans' } })));
  await new Promise((resolve) => setTimeout(resolve, 5));
  expect(settled).toBe(false);
  const next = api('/entries', { method: 'POST', body: '{}' });
  waiting.splice(0).forEach((resolve) => resolve(Response.json({ data: { title: 'Mine' } })));
  expect(await next).toEqual({ data: { title: 'Mine' } });
  expect(typists).toEqual(['u1', 'u2']);
  pageOwner.leave();
});

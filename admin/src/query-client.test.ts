/// <reference types="bun" />
import { capabilitiesFor, editsOwnPublished } from './test-capabilities';
import { afterEach, expect, spyOn, test } from 'bun:test';
import { focusManager, type MutationOptions, notifyManager, type QueryClient, QueryObserver } from '@tanstack/react-query';
import { createMemoryHistory, createRootRoute, createRoute, createRouter } from '@tanstack/react-router';
import { ApiError, api, type Profile, sessionQuery } from './api';
import { endExpiredSession } from './auth';
import { createQueryClient } from './query-client';
import { sessionState } from './session-expiry';
import { toastManager } from './toast';

const realFetch = globalThis.fetch;

const add = spyOn(toastManager, 'add');

afterEach(() => {
  globalThis.fetch = realFetch;
  add.mockClear();
  sessionState.signedIn();
});

const user: Profile = {
  id: 'u1',
  email: 'a@b.c',
  name: 'A',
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
};

// Every request answers 401, as after the session was revoked server-side;
// with screenStatus 403, other requests answer 403 and the session holds.
function fakeSignedOut(screenStatus = 401): { sessionRequests: () => number } {
  let sessionRequests = 0;
  globalThis.fetch = Object.assign(
    async (input: string | URL | Request) => {
      const session = String(input).endsWith('/session');
      if (session) sessionRequests++;
      // A real answer arrives on a later task; an instant one would starve the test's timer.
      await new Promise((resolve) => setTimeout(resolve, 1));
      if (session && screenStatus !== 401) return new Response(JSON.stringify({ data: user }), { headers: { 'Content-Type': 'application/json' } });
      return new Response(JSON.stringify({ detail: 'sign in' }), {
        status: session ? 401 : screenStatus,
        headers: { 'Content-Type': 'application/json' },
      });
    },
    { preconnect: realFetch.preconnect },
  );
  return { sessionRequests: () => sessionRequests };
}

test('a 401 inside the shell refetches the session once and signs out once', async () => {
  const { sessionRequests } = fakeSignedOut();
  let signedOut = 0;
  const queryClient = createQueryClient(() => signedOut++);
  queryClient.setQueryData(sessionQuery.queryKey, user);
  // The shell's useSuspenseQuery keeps the session query active.
  const unsubscribe = new QueryObserver(queryClient, sessionQuery).subscribe(() => {});

  await queryClient.fetchQuery({ queryKey: ['entries'], queryFn: () => api('/entries'), retry: false }).catch(() => {});
  await new Promise((resolve) => setTimeout(resolve, 100));
  unsubscribe();

  expect(sessionRequests()).toBe(1);
  expect(signedOut).toBe(1);
});

test('a 403 inside the shell refetches the session and keeps the editor signed in', async () => {
  const { sessionRequests } = fakeSignedOut(403);
  let signedOut = 0;
  const queryClient = createQueryClient(() => signedOut++);
  queryClient.setQueryData(sessionQuery.queryKey, user);
  const unsubscribe = new QueryObserver(queryClient, sessionQuery).subscribe(() => {});

  await queryClient.fetchQuery({ queryKey: ['entries'], queryFn: () => api('/entries'), retry: false }).catch(() => {});
  await new Promise((resolve) => setTimeout(resolve, 100));
  unsubscribe();

  expect(sessionRequests()).toBe(1);
  expect(signedOut).toBe(0);
});

test('a refusal drops what the query read before, which a later failure cannot bring back', async () => {
  const queryClient = createQueryClient();
  const key = ['protected-read'];
  let status = 200;
  const read = {
    queryKey: key,
    retry: false,
    queryFn: async () => {
      if (status !== 200) throw new ApiError(status, 'no');
      return 'secret';
    },
  };

  await queryClient.fetchQuery(read);
  expect(queryClient.getQueryData(key)).toBe('secret');
  status = 403;
  await queryClient.fetchQuery(read).catch(() => {});
  expect(queryClient.getQueryData(key)).toBeUndefined();
  status = 500;
  await queryClient.fetchQuery(read).catch(() => {});
  expect(queryClient.getQueryData(key)).toBeUndefined();
  status = 200;
  await queryClient.fetchQuery(read);
  expect(queryClient.getQueryData(key)).toBe('secret');
});

test('a write refused because someone else is signed in asks who that is', async () => {
  let sessionRequests = 0;
  globalThis.fetch = Object.assign(
    async (input: string | URL | Request) => {
      if (!String(input).endsWith('/session')) return Response.json({ detail: 'This was typed as another user, so it was not saved.', code: 'user_changed' }, { status: 409 });
      sessionRequests++;
      return Response.json({ data: { ...user, id: 'u2' } });
    },
    { preconnect: realFetch.preconnect },
  );
  const queryClient = createQueryClient();
  queryClient.setQueryData(sessionQuery.queryKey, user);
  const unsubscribe = new QueryObserver(queryClient, sessionQuery).subscribe(() => {});
  await queryClient.getMutationCache().build(queryClient, { mutationFn: () => api('/menus/m1', { method: 'PUT', body: '{}' }) }).execute(undefined).catch(() => {});
  await new Promise((resolve) => setTimeout(resolve, 20));
  unsubscribe();
  expect(sessionRequests).toBe(1);
  expect(queryClient.getQueryData(sessionQuery.queryKey)?.id).toBe('u2');
});

test('once the session answered 401, a later 401 elsewhere does not refetch it', async () => {
  const { sessionRequests } = fakeSignedOut();
  let signedOut = 0;
  const queryClient = createQueryClient(() => signedOut++);
  queryClient.setQueryData(sessionQuery.queryKey, user);
  const unsubscribe = new QueryObserver(queryClient, sessionQuery).subscribe(() => {});
  const screen = new QueryObserver(queryClient, { queryKey: ['entries'], queryFn: () => api('/entries'), retry: false, enabled: false });
  const off = screen.subscribe(() => {});

  await queryClient.refetchQueries({ queryKey: sessionQuery.queryKey, exact: true });
  expect(signedOut).toBe(1);
  expect(sessionRequests()).toBe(1);

  await screen.refetch();
  await new Promise((resolve) => setTimeout(resolve, 100));
  off();
  unsubscribe();

  expect(screen.getCurrentResult().error).toBeInstanceOf(ApiError);
  expect(sessionRequests()).toBe(1);
});

test('a 401 on the first session load is left to the guard', async () => {
  fakeSignedOut();
  let signedOut = 0;
  const queryClient = createQueryClient(() => signedOut++);
  await queryClient.ensureQueryData(sessionQuery).catch(() => {});
  expect(signedOut).toBe(0);
});

test('an expired session keeps the page and the cached user and asks to sign in again', async () => {
  const root = createRootRoute();
  const entries = createRoute({ getParentRoute: () => root, path: '/entries' });
  const login = createRoute({ getParentRoute: () => root, path: '/login' });
  const router = createRouter({
    routeTree: root.addChildren([entries, login]),
    history: createMemoryHistory({ initialEntries: ['/entries?page=2'] }),
    isServer: false,
    origin: 'http://admin.test',
  });
  await router.load();
  const queryClient = createQueryClient();
  queryClient.setQueryData(sessionQuery.queryKey, user);

  endExpiredSession(router, queryClient);

  expect(router.state.location.pathname).toBe('/entries');
  expect(queryClient.getQueryData(sessionQuery.queryKey)).toEqual(user);
  expect(sessionState.get().ended).toBe(true);
});

test('an expired session already on /login only drops the cached user', async () => {
  const root = createRootRoute();
  const login = createRoute({ getParentRoute: () => root, path: '/login' });
  const router = createRouter({
    routeTree: root.addChildren([login]),
    history: createMemoryHistory({ initialEntries: ['/login?redirect=%2Fentries'] }),
    isServer: false,
    origin: 'http://admin.test',
  });
  await router.load();
  const navigate = spyOn(router, 'navigate');
  const queryClient = createQueryClient();
  queryClient.setQueryData(sessionQuery.queryKey, user);

  endExpiredSession(router, queryClient);

  expect(sessionState.get().ended).toBe(false);
  expect(navigate).not.toHaveBeenCalled();
  expect(router.state.location.search).toEqual({ redirect: '/entries' });
  expect(queryClient.getQueryData(sessionQuery.queryKey)).toBeUndefined();
});

test('a session that ends keeps the page and the cached session, and each focus refetches the session once', async () => {
  const { sessionRequests } = fakeSignedOut();
  const root = createRootRoute();
  const entries = createRoute({ getParentRoute: () => root, path: '/entries' });
  const login = createRoute({ getParentRoute: () => root, path: '/login' });
  const router = createRouter({
    routeTree: root.addChildren([entries, login]),
    history: createMemoryHistory({ initialEntries: ['/entries'] }),
    isServer: false,
    origin: 'http://admin.test',
  });
  await router.load();
  const queryClient: QueryClient = createQueryClient(() => endExpiredSession(router, queryClient));
  // Older than the session's staleTime, so a focus refetches it; the shell has
  // been mounted for a while, so mounting here must not.
  queryClient.setQueryData(sessionQuery.queryKey, user, { updatedAt: Date.now() - 120_000 });
  const unsubscribe = new QueryObserver(queryClient, { ...sessionQuery, refetchOnMount: false }).subscribe(() => {});
  // Other screens' queries: each 401s again on every focus.
  const screens = ['entries', 'languages', 'revisions'].map((name) =>
    new QueryObserver(queryClient, { queryKey: [name], queryFn: () => api(`/${name}`), retry: false, refetchOnMount: false }).subscribe(() => {}),
  );
  // QueryClientProvider mounts the client, which wires up focus refetches.
  queryClient.mount();

  try {
    await Promise.all(['entries', 'languages', 'revisions'].map((name) => queryClient.refetchQueries({ queryKey: [name] })));
    await new Promise((resolve) => setTimeout(resolve, 100));
    expect(sessionRequests()).toBe(1);

    focusManager.setFocused(false);
    focusManager.setFocused(true);
    await new Promise((resolve) => setTimeout(resolve, 100));
    expect(sessionRequests()).toBe(2);
  } finally {
    queryClient.unmount();
    for (const off of screens) off();
    unsubscribe();
    focusManager.setFocused(undefined);
  }

  expect(router.state.location.pathname).toBe('/entries');
  expect(queryClient.getQueryData(sessionQuery.queryKey)).toEqual(user);
  expect(sessionState.get().ended).toBe(true);
});

test('a 401 while refetching leaves the answer on screen, so a form does not turn into an error message', async () => {
  fakeSignedOut();
  const queryClient = createQueryClient();
  queryClient.setQueryData(sessionQuery.queryKey, user);
  const screen = new QueryObserver(queryClient, { queryKey: ['menu'], queryFn: () => api('/menu'), initialData: 'saved', retry: false, staleTime: Number.POSITIVE_INFINITY });
  const seen: string[] = [];
  // As useQuery subscribes: notified in a later task, then reads the current result.
  const off = screen.subscribe(notifyManager.batchCalls(() => void seen.push(screen.getCurrentResult().status)));
  await screen.refetch();
  await new Promise((resolve) => setTimeout(resolve, 20));
  off();
  expect(screen.getCurrentResult().data).toBe('saved');
  expect(new Set(seen)).toEqual(new Set(['success']));
});

async function fail(error: Error, meta?: MutationOptions['meta']) {
  const client = createQueryClient();
  const mutation = client.getMutationCache().build(client, {
    mutationFn: () => Promise.reject(error),
    ...(meta && { meta }),
  });
  await mutation.execute(undefined).catch(() => undefined);
  return add.mock.calls.map(([options]) => options.description);
}

test('a write error toast can build its text from the error', async () => {
  const toasts = await fail(new ApiError(409, 'The entry changed.'), { errorMessage: (err) => `Not changed: ${err.message}` });
  expect(toasts).toEqual(['Not changed: The entry changed.']);
});

test('a write error toast without a message falls back to the error text', async () => {
  expect(await fail(new TypeError('fetch failed'))).toEqual(['Could not reach the server.']);
});

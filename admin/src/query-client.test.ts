/// <reference types="bun" />
import { afterEach, expect, spyOn, test } from 'bun:test';
import { focusManager, type MutationOptions, type QueryClient, QueryObserver } from '@tanstack/react-query';
import { createMemoryHistory, createRootRoute, createRoute, createRouter } from '@tanstack/react-router';
import { ApiError, api, sessionQuery } from './api';
import { leaveExpiredSession } from './auth';
import { createQueryClient } from './query-client';
import { toastManager } from './toast';

const realFetch = globalThis.fetch;

const add = spyOn(toastManager, 'add');

afterEach(() => {
  globalThis.fetch = realFetch;
  add.mockClear();
});

// Every request answers 401, as after the session was revoked server-side.
function fakeSignedOut(): { sessionRequests: () => number } {
  let sessionRequests = 0;
  globalThis.fetch = Object.assign(
    async (input: string | URL | Request) => {
      if (String(input).endsWith('/session')) sessionRequests++;
      // A real answer arrives on a later task; an instant one would starve the test's timer.
      await new Promise((resolve) => setTimeout(resolve, 1));
      return new Response(JSON.stringify({ detail: 'sign in' }), { status: 401, headers: { 'Content-Type': 'application/json' } });
    },
    { preconnect: realFetch.preconnect },
  );
  return { sessionRequests: () => sessionRequests };
}

test('a 401 inside the shell refetches the session once and signs out once', async () => {
  const { sessionRequests } = fakeSignedOut();
  let signedOut = 0;
  const queryClient = createQueryClient(() => signedOut++);
  queryClient.setQueryData(sessionQuery.queryKey, { id: 'u1', email: 'a@b.c', name: 'A', role: 'admin' } as never);
  // The shell's useSuspenseQuery keeps the session query active.
  const unsubscribe = new QueryObserver(queryClient, sessionQuery).subscribe(() => {});

  await queryClient.fetchQuery({ queryKey: ['entries'], queryFn: () => api('/entries'), retry: false }).catch(() => {});
  await new Promise((resolve) => setTimeout(resolve, 100));
  unsubscribe();

  expect(sessionRequests()).toBe(1);
  expect(signedOut).toBe(1);
});

test('a 401 on the first session load is left to the guard', async () => {
  fakeSignedOut();
  let signedOut = 0;
  const queryClient = createQueryClient(() => signedOut++);
  await queryClient.ensureQueryData(sessionQuery).catch(() => {});
  expect(signedOut).toBe(0);
});

test('an expired session goes to /login with the page as the return path', async () => {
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
  queryClient.setQueryData(sessionQuery.queryKey, { id: 'u1', email: 'a@b.c', name: 'A', role: 'admin' } as never);

  await leaveExpiredSession(router, queryClient);

  expect(router.state.location.pathname).toBe('/login');
  expect(router.state.location.search).toEqual({ redirect: '/entries?page=2' });
  expect(queryClient.getQueryData(sessionQuery.queryKey)).toBeUndefined();
});

test('an unsaved-changes guard keeps the page and the cached session, and each focus refetches the session once', async () => {
  const { sessionRequests } = fakeSignedOut();
  // The history only consults blockers when a document exists.
  const hadDocument = 'document' in globalThis;
  if (!hadDocument) Object.assign(globalThis, { document: {} });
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
  // The editor answers "Stay" to every leave.
  const unblock = router.history.block({ blockerFn: () => true });
  const queryClient: QueryClient = createQueryClient(() => void leaveExpiredSession(router, queryClient));
  const user = { id: 'u1', email: 'a@b.c', name: 'A', role: 'admin' } as never;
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
    unblock();
    focusManager.setFocused(undefined);
    if (!hadDocument) Reflect.deleteProperty(globalThis, 'document');
  }

  expect(router.state.location.pathname).toBe('/entries');
  expect(queryClient.getQueryData(sessionQuery.queryKey)).toEqual(user);
  expect(add.mock.calls.map(([options]) => options.description)).toContain('Your session ended. Sign in again to save your changes.');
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

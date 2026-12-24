import { QueryClient } from '@tanstack/react-query';
import { afterEach, expect, test } from 'bun:test';
import { focusModeWriter, preferencesQuery, type UserPreferences } from './preferences';
import { pageOwner } from './session-expiry';

const realFetch = globalThis.fetch;
afterEach(() => {
  globalThis.fetch = realFetch;
});

const flush = () => new Promise((resolve) => setTimeout(resolve, 0));

// Two editor mounts in a row: the first editor's write is still running when
// the user navigates to another entry and toggles there.
test('a write left by a previous editor cannot overwrite the next editor toggle', async () => {
  const queryClient = new QueryClient();
  const stored: boolean[] = [];
  const releases: Array<() => void> = [];
  const save = (enabled: boolean) =>
    new Promise<UserPreferences>((resolve) => {
      releases.push(() => {
        stored.push(enabled);
        resolve({ editor_focus_mode: enabled });
      });
    });
  focusModeWriter(queryClient, 'u1', save)(true);
  // The first editor unmounts; the second gets the writer for the same user.
  focusModeWriter(queryClient, 'u1', save)(false);
  await flush();

  expect(releases).toHaveLength(1);
  releases[0]?.();
  await flush();
  expect(releases).toHaveLength(2);
  releases[1]?.();
  await flush();

  expect(stored).toEqual([true, false]);
  expect(queryClient.getQueryData(preferencesQuery.queryKey)).toEqual({ editor_focus_mode: false });
});

test('each signed-in user gets their own writer', () => {
  const queryClient = new QueryClient();
  const save = async (enabled: boolean): Promise<UserPreferences> => ({ editor_focus_mode: enabled });
  expect(focusModeWriter(queryClient, 'u1', save)).toBe(focusModeWriter(queryClient, 'u1', save));
  expect(focusModeWriter(queryClient, 'u1', save)).not.toBe(focusModeWriter(queryClient, 'u2', save));
});

test('a write a finished page left behind does not hold back the same user on a new page', async () => {
  const queryClient = new QueryClient();
  const stored: boolean[] = [];
  pageOwner.open('u1');
  focusModeWriter(queryClient, 'u1', () => new Promise(() => {}))(true);
  pageOwner.leave();
  pageOwner.open('u1');
  focusModeWriter(queryClient, 'u1', async (enabled) => {
    stored.push(enabled);
    return { editor_focus_mode: enabled };
  })(false);
  await flush();
  pageOwner.leave();
  expect(stored).toEqual([false]);
});

test('a focus mode toggle keeps a language another tab saved after this one loaded', async () => {
  const queryClient = new QueryClient();
  let stored: UserPreferences = { admin_locale: '', home_sections: [], editor_focus_mode: false };
  queryClient.setQueryData(preferencesQuery.queryKey, stored);
  globalThis.fetch = Object.assign(
    async (_: RequestInfo | URL, init?: RequestInit) => {
      const body: UserPreferences = JSON.parse(String(init?.body));
      stored = init?.method === 'PATCH' ? { ...stored, ...body } : body;
      return Response.json({ data: stored });
    },
    { preconnect: realFetch.preconnect },
  );
  stored = { ...stored, admin_locale: 'he' };

  focusModeWriter(queryClient, 'u1')(true);
  await flush();

  expect(stored).toEqual({ admin_locale: 'he', home_sections: [], editor_focus_mode: true });
  expect(queryClient.getQueryData(preferencesQuery.queryKey)).toEqual(stored);
});

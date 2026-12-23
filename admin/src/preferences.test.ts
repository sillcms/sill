import { QueryClient } from '@tanstack/react-query';
import { expect, test } from 'bun:test';
import { preferencesQuery, preferenceWriter, type UserPreferences } from './preferences';

const flush = () => new Promise((resolve) => setTimeout(resolve, 0));

// Two editor mounts in a row: the first editor's write is still running when
// the user navigates to another entry and toggles there.
test('a write left by a previous editor cannot overwrite the next editor toggle', async () => {
  const queryClient = new QueryClient();
  const stored: UserPreferences[] = [];
  const releases: Array<() => void> = [];
  const save = (value: UserPreferences) =>
    new Promise<UserPreferences>((resolve) => {
      releases.push(() => {
        stored.push(value);
        resolve(value);
      });
    });
  const on: UserPreferences = { editor_focus_mode: true };
  const off: UserPreferences = { editor_focus_mode: false };

  preferenceWriter(queryClient, 'u1', save)(on);
  // The first editor unmounts; the second gets the writer for the same user.
  preferenceWriter(queryClient, 'u1', save)(off);
  await flush();

  expect(releases).toHaveLength(1);
  releases[0]?.();
  await flush();
  expect(releases).toHaveLength(2);
  releases[1]?.();
  await flush();

  expect(stored).toEqual([on, off]);
  expect(queryClient.getQueryData(preferencesQuery.queryKey)).toEqual(off);
});

test('each signed-in user gets their own writer', () => {
  const queryClient = new QueryClient();
  const save = async (value: UserPreferences) => value;
  expect(preferenceWriter(queryClient, 'u1', save)).toBe(preferenceWriter(queryClient, 'u1', save));
  expect(preferenceWriter(queryClient, 'u1', save)).not.toBe(preferenceWriter(queryClient, 'u2', save));
});

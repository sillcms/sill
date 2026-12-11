import { afterEach, expect, spyOn, test } from 'bun:test';
import type { MutationOptions } from '@tanstack/react-query';
import { ApiError } from './api';
import { createQueryClient } from './query-client';
import { toastManager } from './toast';

const add = spyOn(toastManager, 'add');
afterEach(() => add.mockClear());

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

/// <reference types="bun" />
import './test-dom';
import { expect, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { Route } from './routes/reset-password';

test('removes the reset token fragment right after reading it', async () => {
  window.history.replaceState({ key: 'k1' }, '', '/reset-password?x=1#token=secret');
  const realReplaceState = window.history.replaceState;
  const replaced: { state: unknown; url: string | URL | null | undefined }[] = [];
  window.history.replaceState = function (state, unused, url) {
    replaced.push({ state, url });
    realReplaceState.call(window.history, state, unused, url);
  };

  const client = new QueryClient();
  client.setQueryData(['password-requirements'], { min_length: 12, max_length: 128 });
  const component = Route.options.component;
  if (!component) throw new Error('the reset-password route has no component');
  const Component = component;
  const host = document.createElement('div');
  document.body.append(host);
  const root = createRoot(host);
  try {
    await act(async () => {
      root.render(
        <QueryClientProvider client={client}>
          <Component />
        </QueryClientProvider>,
      );
    });

    expect(host.textContent).toContain('Choose a new password');
    expect(replaced).toEqual([{ state: { key: 'k1' }, url: '/reset-password?x=1' }]);
    expect(window.location.hash).toBe('');
  } finally {
    await act(async () => root.unmount());
    host.remove();
    window.history.replaceState = realReplaceState;
    window.history.replaceState(null, '', '/');
  }
});

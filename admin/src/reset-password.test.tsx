/// <reference types="bun" />
import { afterAll, expect, mock, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { renderToStaticMarkup } from 'react-dom/server';
import * as react from 'react';

// Static markup never runs effects, so this test collects the effects and
// runs them after the render. Bun's module mocks are process-wide, hence the
// flag and the restore. The suite preload registers a real DOM, so the
// original window is saved and put back rather than deleted.
const realReact = { ...react };
const realWindow = Object.getOwnPropertyDescriptor(globalThis, 'window');
const effects: react.EffectCallback[] = [];
let collecting = false;
const useEffectForTest: typeof react.useEffect = (effect) => {
  if (collecting) effects.push(effect);
};
mock.module('react', () => ({ ...realReact, useEffect: useEffectForTest }));
const { Route } = await import('./routes/reset-password');

afterAll(() => {
  mock.module('react', () => realReact);
  if (realWindow) Object.defineProperty(globalThis, 'window', realWindow);
  else Reflect.deleteProperty(globalThis, 'window');
});

test('removes the reset token fragment right after reading it', () => {
  const replaced: { state: unknown; url: string | URL | null | undefined }[] = [];
  const win = {
    location: { host: 'admin.test', pathname: '/reset-password', search: '?x=1', hash: '#token=secret' },
    history: {
      state: { key: 'k1' },
      replaceState: (state: unknown, _title: string, next?: string | URL | null) => {
        replaced.push({ state, url: next });
      },
    },
  };
  Object.defineProperty(globalThis, 'window', { value: win, configurable: true });

  const client = new QueryClient();
  client.setQueryData(['password-requirements'], { min_length: 12, max_length: 128 });
  const component = Route.options.component;
  if (!component) throw new Error('the reset-password route has no component');
  const Component = component;
  let html: string;
  collecting = true;
  try {
    html = renderToStaticMarkup(
      <QueryClientProvider client={client}>
        <Component />
      </QueryClientProvider>,
    );
  } finally {
    collecting = false;
  }

  for (const effect of effects) effect();

  expect(html).toContain('Choose a new password');
  expect(replaced).toEqual([{ state: { key: 'k1' }, url: '/reset-password?x=1' }]);
});

/// <reference types="bun" />
import '../test-dom';
import { expect, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { type Global, globalsQuery } from '../globals';
import { GlobalDialog } from './BodyEditor';

function global(key: string, values: Global['values']): Global {
  return { id: `id-${key}`, key, label: key, type: 'text', public: true, values, created_at: '2026-01-01T00:00:00Z', updated_at: '2026-01-01T00:00:00Z' };
}

test("the picker shows the entry language's value with its direction before the default language", async () => {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  client.setQueryData(globalsQuery.queryKey, [global('phone', { en: '555 0100', he: '03 555 0100' })]);
  const host = document.createElement('div');
  document.body.append(host);
  const root = createRoot(host);
  await act(async () =>
    root.render(
      <QueryClientProvider client={client}>
        <GlobalDialog
          language={{ code: 'he', direction: 'rtl' }}
          defaultLanguage={{ code: 'en', direction: 'ltr' }}
          onClose={() => {}}
          onPick={() => {}}
        />
      </QueryClientProvider>,
    ),
  );
  await act(async () => new Promise((resolve) => setTimeout(resolve, 20)));
  const item = document.body.querySelector('.global-pick-item');
  const summary = item?.querySelector('.ui-help');
  expect(summary?.textContent).toBe('03 555 0100');
  expect(summary?.getAttribute('lang')).toBe('he');
  expect(summary?.getAttribute('dir')).toBe('rtl');
  await act(async () => root.unmount());
  host.remove();
});

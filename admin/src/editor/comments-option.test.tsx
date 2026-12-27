/// <reference types="bun" />
import '../test-dom';
import { afterEach, expect, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { FormProvider, useForm } from 'react-hook-form';
import { contentModelQuery } from '../content-model';
import type { Entry } from '../entries';
import { publicCommentsQuery } from '../settings';
import { BUILT_IN_MODEL } from '../test-content-model';
import { Details } from './Details';
import { type EntryFormValues, formValues, toInput } from './form';

const realFetch = globalThis.fetch;
afterEach(() => {
  globalThis.fetch = realFetch;
  document.body.innerHTML = '';
});

const entry: Entry = {
  id: 'e1',
  type: 'post',
  slug: 'hello',
  lang: 'en',
  translation_group: 'g1',
  status: 'draft',
  title: 'Hello',
  body: [],
  seo: {},
  created_at: '2026-12-01T09:00:00Z',
  updated_at: '2026-12-01T09:00:00Z',
  version: 1,
  translation_status: 'done',
  source_changed: false,
  comments_closed: false,
  excerpt: '',
};

let readValues: (() => EntryFormValues) | undefined;

function Harness() {
  const form = useForm<EntryFormValues>({ defaultValues: formValues(entry) });
  readValues = form.getValues;
  return (
    <FormProvider {...form}>
      <Details entry={entry} readOnly={false} slugHelp="Lowercase letters, digits and dashes" onSlugEdit={() => {}} onSchedule={undefined} canPickTags={false} />
    </FormProvider>
  );
}

async function mount(comments: { enabled: boolean; types: string[] }) {
  globalThis.fetch = Object.assign(async () => Response.json({ detail: 'not found' }, { status: 404 }), { preconnect: realFetch.preconnect });
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  client.setQueryData(contentModelQuery.queryKey, BUILT_IN_MODEL);
  client.setQueryData(publicCommentsQuery.queryKey, comments);
  const host = document.createElement('div');
  document.body.append(host);
  const mounted = createRoot(host);
  await act(async () => {
    mounted.render(
      <QueryClientProvider client={client}>
        <Harness />
      </QueryClientProvider>,
    );
  });
  return {
    close: async () => {
      await act(async () => mounted.unmount());
      host.remove();
      client.clear();
    },
  };
}

test('the entry editor offers Close comments only when comments are on for the type, and saves its value', async () => {
  const page = await mount({ enabled: true, types: ['post'] });
  try {
    const control = document.querySelector<HTMLElement>('[role="switch"]');
    expect(control?.closest('label')?.textContent).toBe('Close comments');
    expect(control?.getAttribute('aria-checked')).toBe('false');
    await act(async () => control?.closest('label')?.querySelector<HTMLInputElement>('input')?.click());
    expect(control?.getAttribute('aria-checked')).toBe('true');
    const values = readValues?.();
    if (!values) throw new Error('the form values are missing');
    expect(values.comments_closed).toBe(true);
    expect(toInput(entry, values).comments_closed).toBe(true);
  } finally {
    await page.close();
  }

  const withoutComments = await mount({ enabled: true, types: ['page'] });
  try {
    expect(document.body.textContent).not.toContain('Close comments');
  } finally {
    await withoutComments.close();
  }

  const switchedOff = await mount({ enabled: false, types: ['post'] });
  try {
    expect(document.body.textContent).not.toContain('Close comments');
  } finally {
    await switchedOff.close();
  }
});

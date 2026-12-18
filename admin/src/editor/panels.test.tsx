/// <reference types="bun" />
import { capabilitiesFor, editsOwnPublished } from '../test-capabilities';
import { afterEach, expect, test } from 'bun:test';
import { QueryClient, QueryClientProvider, QueryObserver } from '@tanstack/react-query';
import { renderToStaticMarkup } from 'react-dom/server';
import { FormProvider, useForm } from 'react-hook-form';
import { type Profile, sessionQuery } from '../api';
import type { Entry } from '../entries';
import { settingsQuery } from '../settings';
import { type EntryFormValues, formValues } from './form';
import { SeoPanel } from './panels';

function profile(role: Profile['role']): Profile {
  return {
    id: 'u1',
    email: 'editor@example.com',
    name: 'Erin Editor',
    role,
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
    capabilities: capabilitiesFor(role),
    edits_own_published: editsOwnPublished(role),
  };
}

const entry: Entry = {
  id: 'e1',
  type: 'post',
  slug: 'winter-menu',
  lang: 'en',
  translation_group: 'g1',
  status: 'draft',
  title: 'Winter menu',
  body: [],
  seo: {},
  created_at: '2026-12-01T09:00:00Z',
  updated_at: '2026-12-01T09:00:00Z',
  version: 1,
  translation_status: 'done',
  source_changed: false,
  excerpt: '',
};

function Harness() {
  const form = useForm<EntryFormValues>({ defaultValues: formValues(entry) });
  return (
    <FormProvider {...form}>
      <SeoPanel entry={entry} defaultTitle={entry.title} />
    </FormProvider>
  );
}

const realFetch = globalThis.fetch;
afterEach(() => {
  globalThis.fetch = realFetch;
});

test('the SEO panel makes no settings request for an editor', async () => {
  const client = new QueryClient();
  client.setQueryData(sessionQuery.queryKey, profile('editor'));
  const requests: string[] = [];
  globalThis.fetch = Object.assign(
    async (input: Parameters<typeof fetch>[0]) => {
      requests.push(String(input));
      return new Response(JSON.stringify({ data: {} }), { status: 200, headers: { 'Content-Type': 'application/json' } });
    },
    { preconnect: realFetch.preconnect },
  );

  const html = renderToStaticMarkup(
    <QueryClientProvider client={client}>
      <Harness />
    </QueryClientProvider>,
  );
  expect(html).toContain('Search preview');

  const settings = client.getQueryCache().find({ queryKey: settingsQuery.queryKey, exact: true });
  if (!settings) throw new Error('the SEO panel did not create the settings query');
  // Server rendering creates the query but never subscribes; the observer
  // applies the options the panel rendered with, as the browser would.
  const observer = new QueryObserver(client, { ...settings.options, queryKey: settingsQuery.queryKey });
  const unsubscribe = observer.subscribe(() => {});
  await new Promise((resolve) => setTimeout(resolve, 10));
  unsubscribe();

  expect(requests.filter((url) => url.endsWith('/api/v1/admin/settings'))).toEqual([]);
});

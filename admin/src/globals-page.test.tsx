/// <reference types="bun" />
import { capabilitiesFor, editsOwnPublished } from './test-capabilities';
import { expect, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from '@tanstack/react-router';
import { renderToStaticMarkup } from 'react-dom/server';
import { type Profile, sessionQuery } from './api';
import { type AdminLanguage, languagesQuery } from './languages';
import { Route as GlobalsRoute } from './routes/_app/settings/globals';
import { fetchGlobals, type Global, pickerValue, globalsQuery, textToValue, valueToText } from './globals';

function profile(role: Profile['role']): Profile {
  return {
    id: 'u1',
    email: 'a@example.com',
    name: 'Admin',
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

function language(code: string, extra: Partial<AdminLanguage> = {}): AdminLanguage {
  return { code, name: code, url_prefix: code, is_default: false, active: true, direction: 'ltr', ...extra };
}

function global(key: string, extra: Partial<Global> = {}): Global {
  return { id: `id-${key}`, key, label: key, type: 'text', public: true, values: {}, created_at: '2026-01-01T00:00:00Z', updated_at: '2026-01-01T00:00:00Z', ...extra };
}

async function renderPage(role: Profile['role'], globals: Global[] = [], languages: AdminLanguage[] = []): Promise<string> {
  const client = new QueryClient();
  client.setQueryData(sessionQuery.queryKey, profile(role));
  client.setQueryData(languagesQuery.queryKey, languages);
  client.setQueryData(globalsQuery.queryKey, globals);
  const component = GlobalsRoute.options.component;
  if (!component) throw new Error('the globals route has no component');
  const root = createRootRoute();
  const page = createRoute({ getParentRoute: () => root, path: '/settings/globals', component });
  const router = createRouter({
    routeTree: root.addChildren([page]),
    history: createMemoryHistory({ initialEntries: ['/settings/globals'] }),
    isServer: true,
    origin: 'http://admin.test',
  });
  await router.load();
  return renderToStaticMarkup(
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
    </QueryClientProvider>,
  );
}



test('the picker value falls back to the default language only when the entry language has none', () => {
  const entry = { code: 'he', direction: 'rtl' as const };
  const fallback = { code: 'en', direction: 'ltr' as const };
  const phone = global('phone', { values: { en: '555 0100', he: '03 555 0100' } });
  expect(pickerValue(phone, entry, fallback)).toEqual({ text: '03 555 0100', lang: 'he', direction: 'rtl' });
  expect(pickerValue(global('phone', { values: { en: '555 0100' } }), entry, fallback)).toEqual({ text: '555 0100', lang: 'en', direction: 'ltr' });
  expect(pickerValue(global('phone', { values: { fr: '555 0100' } }), entry, fallback)).toBeNull();
});

test('the globals query reads every page instead of losing fields after the first hundred', async () => {
  const rows = Array.from({ length: 101 }, (_, index) => global(`g${index}`));
  const offsets: number[] = [];
  const fetched = await fetchGlobals(async (offset) => {
    offsets.push(offset);
    return rows.slice(offset, offset + 100);
  });
  expect(offsets).toEqual([0, 100]);
  expect(fetched.map((g) => g.key)).toEqual(rows.map((g) => g.key));
});

test('the administrator sees each global with its default-language value', async () => {
  const html = await renderPage(
    'administrator',
    [global('phone', { label: 'Phone', values: { en: '555 0100', he: '03 555 0100' } }), global('internal_note', { label: 'Note', public: false })],
    [language('en', { name: 'English', is_default: true }), language('he', { name: 'Hebrew', direction: 'rtl' })],
  );
  expect(html).toContain('Phone');
  expect(html).toContain('555 0100');
  expect(html).not.toContain('03 555 0100');
  expect(html).toContain('2 of 2');
  expect(html).toContain('Hidden');
  expect(html).toContain('No value');
});

test('an editor cannot open the screen to change globals', async () => {
  const html = await renderPage('editor', [global('phone', { label: 'Phone', values: { en: '555 0100' } })]);
  expect(html).toContain('Only administrators can manage globals.');
  expect(html).not.toContain('555 0100');
  expect(html).not.toContain('Add global');
});

test('link lists go to text and back as one "label | href" per line', () => {
  const links = [
    { label: 'Mastodon', href: 'https://social.example/@sill' },
    { label: 'Mail', href: 'mailto:hi@example.com' },
  ];
  const text = valueToText('links', links);
  expect(text).toBe('Mastodon | https://social.example/@sill\nMail | mailto:hi@example.com');
  expect(textToValue('links', text)).toEqual(links);
  expect(textToValue('text', '   ')).toBeNull();
});

/// <reference types="bun" />
import { capabilitiesFor, editsOwnPublished } from './test-capabilities';
import { expect, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from '@tanstack/react-router';
import { renderToStaticMarkup } from 'react-dom/server';
import { type Profile, sessionQuery } from './api';
import { type AdminLanguage, languagesQuery } from './languages';
import { Route as LanguagesRoute } from './routes/_app/settings/languages';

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

async function renderPage(role: Profile['role'], languages: AdminLanguage[] = []): Promise<string> {
  const client = new QueryClient();
  client.setQueryData(sessionQuery.queryKey, profile(role));
  client.setQueryData(languagesQuery.queryKey, languages);
  const component = LanguagesRoute.options.component;
  if (!component) throw new Error('the languages route has no component');
  const root = createRootRoute();
  const page = createRoute({ getParentRoute: () => root, path: '/settings/languages', component });
  const router = createRouter({
    routeTree: root.addChildren([page]),
    history: createMemoryHistory({ initialEntries: ['/settings/languages'] }),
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

test('the administrator sees every language with the default first and its switch disabled', async () => {
  const html = await renderPage('administrator', [
    language('en', { name: 'English', url_prefix: '', is_default: true }),
    language('fr', { name: 'Français', active: false }),
    language('he', { name: 'Hebrew', direction: 'rtl' }),
  ]);

  expect(html.indexOf('English')).toBeLessThan(html.indexOf('Français'));
  expect(html.indexOf('Français')).toBeLessThan(html.indexOf('Hebrew'));
  expect(html).toContain('Default');
  expect(html).toContain('/fr/');
  expect(html).toContain('Right to left');
  expect(html).toContain('Inactive');
  expect(html).toContain('The default language is always active.');
  expect(html).toContain('disabled');
});

test('an editor sees the no-access state', async () => {
  const html = await renderPage('editor');
  expect(html).toContain('Only administrators can manage languages.');
  expect(html).not.toContain('aria-label="Languages"');
});

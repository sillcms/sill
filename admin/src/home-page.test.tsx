/// <reference types="bun" />
import { expect, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from '@tanstack/react-router';
import { renderToStaticMarkup } from 'react-dom/server';
import { type Profile, sessionQuery } from './api';
import { homeKeys, type MyAssignments } from './home';
import { Route as HomeRoute } from './routes/_app/index';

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
  };
}

function assignments(): MyAssignments {
  return {
    overdue_drafts: [
      {
        id: 'e1',
        type: 'post',
        lang: 'he',
        title: 'כותרת בעברית',
        status: 'draft',
        due_at: '2026-01-01T10:00:00Z',
      },
    ],
    due_this_week: [],
    reviews_waiting: [],
    missing_alt: { count: 0, items: [] },
  };
}

async function renderHome(role: Profile['role'], work: MyAssignments = assignments()): Promise<string> {
  const client = new QueryClient();
  client.setQueryData(sessionQuery.queryKey, profile(role));
  client.setQueryData(homeKeys.setup(), { items: [], complete: true, dismissed: false });
  client.setQueryData(homeKeys.live(), { live: null, latest_failed: null });
  client.setQueryData(homeKeys.assignments(), work);
  client.setQueryData(homeKeys.metrics(), { days: 7, total: { current: 0, previous: 0 }, languages: [] });
  client.setQueryData(homeKeys.health(), { checks: [] });
  const component = HomeRoute.options.component;
  if (!component) throw new Error('the home route has no component');
  const root = createRootRoute();
  const page = createRoute({ getParentRoute: () => root, path: '/', component });
  const router = createRouter({
    routeTree: root.addChildren([page]),
    history: createMemoryHistory({ initialEntries: ['/'] }),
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

test('an administrator sees the live site card and Hebrew entry titles keep their direction', async () => {
  const html = await renderHome('administrator');
  expect(html).toContain('Live site');
  expect(html).toContain('No publish has run yet.');
  expect(html).toContain('dir="auto" lang="he"');
  expect(html).toContain('כותרת בעברית');
});

test('waiting reviews render even when there are no other assignments', async () => {
  const html = await renderHome('editor', {
    overdue_drafts: [],
    due_this_week: [],
    missing_alt: { count: 0, items: [] },
    reviews_waiting: [{ id: 'review1', type: 'post', lang: 'he', title: 'מחכה לבדיקה', status: 'review', submitted_at: '2026-12-15T10:00:00Z' }],
  });
  expect(html).toContain('Waiting for your review');
  expect(html).toContain('מחכה לבדיקה');
  expect(html).toContain('/entries/review1');
  expect(html).toContain('dir="auto" lang="he"');
  expect(html).not.toContain('Nothing is waiting on you.');
});

test('an editor does not see the live site card', async () => {
  const html = await renderHome('editor');
  expect(html).not.toContain('Live site');
  expect(html).not.toContain('Could not load the live site state');
  expect(html).toContain('Needs you');
});

/// <reference types="bun" />
import '../test-dom';
import { afterEach, beforeEach, expect, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from '@tanstack/react-router';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { type Profile, sessionQuery } from '../api';
import type { Entry } from '../entries';
import { siteQuery } from '../nav';
import { preferencesQuery } from '../preferences';
import type { PTObject } from '../pt/convert';
import { SlotContext } from '../shell/Shell';
import { capabilitiesFor, editsOwnPublished } from '../test-capabilities';
import { EntryEditor } from './EntryEditor';
import { sectionStylesQuery } from './section-styles';
import { sectionType, setSectionKeySource } from './sections';

// The real EntryEditor, mounted with its router and queries, so the Form and
// Visual views, the picker and the phone sheet are driven the way a person does.

const PREVIEW = 'http://site.test/preview/lp_abc/';
const realFetch = globalThis.fetch;
const realMatchMedia = window.matchMedia;

const me: Profile = {
  id: 'u1',
  email: 'editor@example.com',
  name: 'Erin Editor',
  role: 'editor',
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
  capabilities: capabilitiesFor('editor'),
  edits_own_published: editsOwnPublished('editor'),
};

const section = (type: string, key: string): PTObject => {
  const t = sectionType(type);
  if (!t) throw new Error(type);
  return { _type: type, _key: key, ...t.starter(), settings: { anchorId: `${t.anchor}-${key}` } };
};

const entry: Entry = {
  id: 'e1',
  type: 'page',
  slug: 'home',
  lang: 'en',
  translation_group: 'g1',
  status: 'draft',
  title: 'Home',
  body: [section('sectionHero', 'hero'), section('sectionCta', 'cta')],
  seo: {},
  created_at: '2026-12-01T09:00:00Z',
  updated_at: '2026-12-01T09:00:00Z',
  version: 1,
  translation_status: 'done',
  source_changed: false,
  excerpt: '',
};

let puts: string[] = [];
let next = 0;
beforeEach(() => {
  next = 0;
  puts = [];
  localStorage.clear();
  setSectionKeySource(() => `k${++next}`);
  globalThis.fetch = Object.assign(
    async (input: Parameters<typeof fetch>[0], init?: RequestInit) => {
      const url = new URL(String(input), 'http://localhost');
      if (init?.method === 'PUT' && url.pathname.endsWith('/live-preview')) {
        puts.push(url.pathname);
        return Response.json({ data: { url: PREVIEW, expires_at: '2099-01-01T00:00:00Z' } });
      }
      return Response.json({ data: [] });
    },
    { preconnect: realFetch.preconnect },
  );
});
afterEach(() => {
  globalThis.fetch = realFetch;
  window.matchMedia = realMatchMedia;
  localStorage.clear();
  document.body.innerHTML = '';
});

function phone(on: boolean) {
  window.matchMedia = (query: string): MediaQueryList => ({
    matches: on && (query.includes('max-width: 767px') || query.includes('width < 768px')),
    media: query,
    addEventListener: () => {},
    removeEventListener: () => {},
    addListener: () => {},
    removeListener: () => {},
    onchange: null,
    dispatchEvent: () => false,
  });
}

const settle = () => act(async () => new Promise((resolve) => setTimeout(resolve, 20)));

async function mount(view: 'form' | 'visual' = 'form') {
  localStorage.setItem(`sill.editor.view.${me.id}`, view);
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  client.setQueryData(sessionQuery.queryKey, me);
  client.setQueryData(preferencesQuery.queryKey, {});
  client.setQueryData(siteQuery.queryKey, { name: 'Site', site_url: 'http://site.test', timezone: 'UTC', languages: [] });
  client.setQueryData(sectionStylesQuery.queryKey, { theme: 'business', styles: {} });
  const root = createRootRoute();
  const page = createRoute({ getParentRoute: () => root, path: '/', component: () => <EntryEditor entry={entry} onReload={() => {}} /> });
  const router = createRouter({ routeTree: root.addChildren([page]), history: createMemoryHistory({ initialEntries: ['/'] }), origin: 'http://localhost' });
  await router.load();
  const host = document.createElement('div');
  document.body.append(host);
  const mounted = createRoot(host);
  // The editor's top-bar controls render into the shell's slots.
  const slots = Object.fromEntries(['lead', 'crumb', 'status', 'action'].map((name) => [name, document.body.appendChild(document.createElement('div'))]));
  await act(async () =>
    mounted.render(
      <QueryClientProvider client={client}>
        <SlotContext.Provider value={slots}>
          <RouterProvider router={router} />
        </SlotContext.Provider>
      </QueryClientProvider>,
    ),
  );
  await settle();
  await settle();
  return { host, unmount: () => act(async () => mounted.unmount()) };
}

const q = <T extends HTMLElement>(sel: string): T => {
  const el = document.querySelector<T>(sel);
  if (!el) throw new Error(`no ${sel}`);
  return el;
};
const click = async (el: HTMLElement) => {
  await act(async () => el.click());
  await settle();
};
const hero = () => q('.sec-host');
const hasSetValue = (v: unknown): v is { setValue: (value: string) => void } => typeof v === 'object' && v !== null && 'setValue' in v;
const setTitle = async (value: string) => {
  const input = q<HTMLInputElement>('.ed-title');
  await act(async () => {
    // React skips an input event whose value its tracker already holds.
    if ('_valueTracker' in input && hasSetValue(input._valueTracker)) input._valueTracker.setValue('');
    input.value = value;
    input.dispatchEvent(new Event('input', { bubbles: true }));
  });
};
const selectHero = async () => {
  const handle = hero().querySelector<HTMLElement>('.sec-handle, .sec-head');
  if (!handle) throw new Error('no handle');
  await act(async () => handle.focus());
  await settle();
};

test('the form picker draws each choice from a private preview address while the preview pane is closed', async () => {
  phone(false);
  const page = await mount('form');
  try {
    expect(document.querySelector('.ed-live')).toBeNull();
    await click(q('.sec-add'));
    await settle();
    expect(puts.length).toBeGreaterThan(0);
    const frames = [...document.querySelectorAll('.sec-pick iframe')];
    expect(frames.length).toBeGreaterThan(0);
    expect(frames[0]?.getAttribute('src')).toStartWith(`${PREVIEW}sample/`);
  } finally {
    await page.unmount();
  }
});

test('switching Form to Visual and back keeps an unsaved edit, the editor and the selection', async () => {
  phone(false);
  const page = await mount('form');
  try {
    const card = hero();
    await setTitle('Home, edited');
    await selectHero();
    expect(card.hasAttribute('data-selected')).toBe(true);

    await click(q('.ed-view-btn'));
    expect(q('.ed').getAttribute('data-view')).toBe('visual');
    expect(q<HTMLInputElement>('.ed-title').value).toBe('Home, edited');
    expect(hero()).toBe(card);
    expect(card.hasAttribute('data-selected')).toBe(true);

    await click(q('.ed-view-btn'));
    expect(q('.ed').getAttribute('data-view')).toBeNull();
    expect(q<HTMLInputElement>('.ed-title').value).toBe('Home, edited');
    expect(hero()).toBe(card);
    expect(card.hasAttribute('data-selected')).toBe(true);
  } finally {
    await page.unmount();
  }
});

for (const how of ['close button', 'Escape'] as const) {
  test(`at 390 px, dismissing the section sheet with ${how} leaves focus on the preview`, async () => {
    phone(true);
    const page = await mount('visual');
    try {
      await settle();
      await selectHero();
      expect(q('.ed').hasAttribute('data-picked')).toBe(true);
      if (how === 'close button') {
        await click(q('button[aria-label="Close section fields"]'));
      } else {
        const field = q('.ed-main').querySelector<HTMLElement>('input, textarea, button');
        await act(async () => field?.focus());
        await act(async () => {
          window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
        });
        await settle();
      }
      expect(q('.ed').hasAttribute('data-picked')).toBe(false);
      expect(document.activeElement).toBe(q('.ed-live-frame'));
    } finally {
      await page.unmount();
    }
  });
}

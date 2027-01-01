/// <reference types="bun" />
import '../test-dom';
import { afterEach, beforeEach, expect, jest, setSystemTime, spyOn, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from '@tanstack/react-router';
import { act, useState } from 'react';
import { createRoot } from 'react-dom/client';
import { type Profile, sessionQuery } from '../api';
import { contentModelQuery } from '../content-model';
import type { Entry } from '../entries';
import type { DeployRun } from '../deploys';
import { type AdminSite, siteQuery } from '../nav';
import { publishStateKeys } from '../publish-state-query';
import { preferencesQuery, type UserPreferences } from '../preferences';
import type { PTObject } from '../pt/convert';
import { startLiveEdit } from '../../../web/src/scripts/live-edit';
import { shellCommands } from '../shell/commands';
import { SlotContext } from '../shell/Shell';
import { capabilitiesFor, editsOwnPublished, withoutPublishing } from '../test-capabilities';
import { BUILT_IN_MODEL } from '../test-content-model';
import { SAVE_REFUSED } from '../entry-save';
import { closeToasts, showToast } from '../toast';
import { Toasts } from '../Toasts';
import { EntryEditor } from './EntryEditor';
import { sessionState } from '../session-expiry';
import { readDrafts, saveDraft } from './draft-store';
import { formValues } from './form';
import { newToken } from './liveEditProtocol';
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
  comments_closed: false,
  excerpt: '',
};

let puts: string[] = [];
let liveBodies: unknown[] = [];
// The bodies of the saves sent to the entry itself.
let saves: unknown[] = [];
// Who each of those saves says typed it, and whom the browser's session belongs to.
let typists: (string | null)[] = [];
let signedInAs = 'u1';
let revisionDetailRequests: string[] = [];
let deploysRequests = 0;
let deploysQuery = '';
// The entry's live time stamp in GET /entries/e1: that of the last write, unless a test changes it.
let storedAt = '';
let deployRunResponses: (DeployRun[] | Promise<DeployRun[]>)[] = [];
// The status GET /entries/e1 answers: what the last write left, unless a test changes it.
let storedStatus: Entry['status'] = 'draft';
// Holds back the answer of a publish until a test lets it go.
let publishAnswer: Promise<void> | null = null;
const defaultRevisionRows = () => [
  { id: 'r1', title: 'Old', slug: 'start', status: 'draft', created_at: '2026-12-01T09:00:00Z' },
  { id: 'r2', title: 'First', slug: 'start', status: 'draft', created_at: '2026-12-01T08:00:00Z' },
];
let revisionRows = defaultRevisionRows();
let next = 0;
beforeEach(() => {
  next = 0;
  puts = [];
  liveBodies = [];
  saves = [];
  typists = [];
  signedInAs = 'u1';
  revisionDetailRequests = [];
  deploysRequests = 0;
  storedAt = '';
  deployRunResponses = [];
  storedStatus = 'draft';
  publishAnswer = null;
  revisionRows = defaultRevisionRows();
  told = [];
  localStorage.clear();
  setSectionKeySource(() => `k${++next}`);
  globalThis.fetch = Object.assign(
    async (input: Parameters<typeof fetch>[0], init?: RequestInit) => {
      const url = new URL(String(input), 'http://localhost');
      if (init?.method === 'PUT' && url.pathname.endsWith('/live-preview')) {
        puts.push(url.pathname);
        liveBodies.push(JSON.parse(String(init.body)));
        return Response.json({ data: { url: PREVIEW, expires_at: '2099-01-01T00:00:00Z' } });
      }
      if (init?.method === 'PUT' && url.pathname.endsWith('/entries/e1')) {
        const sent: { body: Entry['body'] } = JSON.parse(String(init.body));
        const typist = new Headers(init.headers).get('X-CMS-User');
        typists.push(typist);
        if (typist !== null && typist !== signedInAs) {
          return Response.json({ status: 409, code: 'user_changed', detail: 'This was typed as another user, so it was not saved.' }, { status: 409 });
        }
        saves.push(sent.body);
        return Response.json({ data: { ...entry, body: sent.body, version: 2 } });
      }
      if (url.pathname.endsWith('/entries/e1/terms')) {
        return Response.json({ data: [{ id: 't1', taxonomy: 'tag', name: 'News', slug: 'news', lang: 'en' }], version: 'v1' });
      }
      if (init?.method === 'POST' && url.pathname.endsWith('/entries/e1/draft/publish')) {
        await publishAnswer;
        storedStatus = 'published';
        storedAt = new Date().toISOString();
        return Response.json({ data: { ...entry, status: 'published', has_draft: false, version: 3, updated_at: storedAt } });
      }
      if (init?.method === 'POST' && url.pathname.endsWith('/entries/e1/status')) {
        const sent: { status: Entry['status'] } = JSON.parse(String(init.body));
        storedStatus = sent.status;
        storedAt = new Date().toISOString();
        return Response.json({ data: { ...entry, status: sent.status, version: 3, updated_at: storedAt } });
      }
      if (url.pathname.endsWith('/deploys')) {
        deploysRequests++;
        deploysQuery = url.search;
        return Response.json({ data: (await deployRunResponses.shift()) ?? [] });
      }
      if (url.pathname.endsWith('/entries/e1')) {
        return Response.json({ data: { ...entry, status: storedStatus, updated_at: storedAt } });
      }
      if (url.pathname.endsWith('/entries/e1/revisions')) {
        return Response.json({ data: revisionRows });
      }
      if (url.pathname.includes('/revisions/r')) {
        revisionDetailRequests.push(url.pathname);
        return Response.json({ data: { id: 'r1', title: 'Old', body: [] } });
      }
      return Response.json({ data: [] });
    },
    { preconnect: realFetch.preconnect },
  );
});
afterEach(() => {
  jest.useRealTimers();
  closeToasts();
  globalThis.fetch = realFetch;
  window.matchMedia = realMatchMedia;
  localStorage.clear();
  document.body.innerHTML = '';
});

function phone(on: boolean) {
  window.matchMedia = (query: string): MediaQueryList => ({
    matches:
      (on && (query.includes('max-width: 767px') || query.includes('width < 768px') || query.includes('width < 600px'))) ||
      (!on && (query.includes('width >= 768px') || query.includes('width >= 1100px'))),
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
const flushMicrotasks = async (times = 8) => {
  for (let i = 0; i < times; i++) await act(async () => Promise.resolve());
};
const advancePublishClock = async (ms: number) => {
  await act(async () => {
    jest.advanceTimersByTime(ms);
    await Promise.resolve();
  });
  await flushMicrotasks();
};

function deployRun(status: DeployRun['status'], started: string): DeployRun {
  return {
    id: 1,
    kind: 'publish',
    status,
    actor: null,
    impersonator: null,
    upload_skipped: false,
    summary: 'Published “Home”',
    started_at: started,
    finished_at: status === 'running' ? null : started,
    duration_ms: status === 'running' ? null : 20,
    pages_total: 1,
    pages_done: 1,
    failed_page: '',
    failure_reason: '',
    hook_name: '',
    http_status: null,
  };
}

async function mount(view: 'form' | 'visual' = 'form', shown: Entry = entry, who: Profile = me, prefs: UserPreferences = {}, preview = false, siteState?: Partial<AdminSite> | null) {
  localStorage.setItem(`sill.editor.view.${who.id}`, view);
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  client.setQueryData(sessionQuery.queryKey, who);
  client.setQueryData(preferencesQuery.queryKey, prefs);
  client.setQueryData(contentModelQuery.queryKey, BUILT_IN_MODEL);
  // null: the editor has to ask for the site's settings itself.
  if (siteState !== null) client.setQueryData(siteQuery.queryKey, { name: 'Site', site_url: 'http://site.test', timezone: 'UTC', effective_render_mode: 'live', automatic_publishing: true, languages: [], ...siteState });
  client.setQueryData(sectionStylesQuery.queryKey, { theme: 'business', styles: {} });
  const root = createRootRoute();
  const page = createRoute({ getParentRoute: () => root, path: '/', component: () => <EntryEditor entry={shown} onReload={() => {}} startLivePreview={preview} /> });
  const router = createRouter({ routeTree: root.addChildren([page]), history: createMemoryHistory({ initialEntries: ['/'] }), origin: 'http://localhost' });
  await router.load();
  const host = document.createElement('div');
  document.body.append(host);
  const mounted = createRoot(host);
  // The editor's top-bar controls render into the shell's slots.
  const slots = Object.fromEntries(['lead', 'crumb', 'status', 'action'].map((name) => [name, document.body.appendChild(document.createElement('div'))]));
  // The toasts outlive the editor, as they do in the shell: leaving the
  // editor's route does not take their answers with it.
  let leaveEditor = () => {};
  const Harness = () => {
    const [left, setLeft] = useState(false);
    leaveEditor = () => setLeft(true);
    return (
      <QueryClientProvider client={client}>
        <SlotContext.Provider value={slots}>
          {left ? null : <RouterProvider key="editor" router={router} />}
          <Toasts key="toasts" />
        </SlotContext.Provider>
      </QueryClientProvider>
    );
  };
  await act(async () => mounted.render(<Harness />));
  await settle();
  await settle();
  return {
    client,
    host,
    leave: () => act(async () => leaveEditor()),
    unmount: () => act(async () => mounted.unmount()),
  };
}

const q = <T extends HTMLElement>(sel: string): T => {
  const el = document.querySelector<T>(sel);
  if (!el) throw new Error(`no ${sel}`);
  return el;
};
const announcementText = () => {
  const regions = [...document.querySelectorAll('.visually-hidden[aria-live="polite"]')];
  return regions[regions.length - 1]?.textContent;
};
const click = async (el: HTMLElement) => {
  await act(async () => el.click());
  await settle();
};
const press = async (el: HTMLElement) => {
  await act(async () => el.click());
  await flushMicrotasks();
};
const hero = () => q('.sec-host');
const hasSetValue = (v: unknown): v is { setValue: (value: string) => void } => typeof v === 'object' && v !== null && 'setValue' in v;
const hasEditor = (v: unknown): v is { editor: { commands: { clearContent: (emitUpdate: boolean) => void; } } } => typeof v === 'object' && v !== null && 'editor' in v;
const setTitle = (value: string) => type(q<HTMLInputElement>('.ed-title'), value);
const type = async (input: HTMLInputElement | HTMLTextAreaElement, value: string) => {
  await act(async () => {
    // React skips an input event whose value its tracker already holds.
    input.value = value;
    if ('_valueTracker' in input && hasSetValue(input._valueTracker)) input._valueTracker.setValue(`not ${value}`);
    input.dispatchEvent(new Event('input', { bubbles: true }));
  });
};
const selectHero = async () => {
  const handle = hero().querySelector<HTMLElement>('.sec-handle, .sec-head');
  if (!handle) throw new Error('no handle');
  await act(async () => handle.focus());
  await settle();
};


test('a publish message replaces the save message before it', async () => {
  phone(false);
  const live = { ...entry, author_id: 'u1', status: 'published' as const, has_draft: true, version: 2 };
  const page = await mount('form', live);
  try {
    showToast('Saved to the working draft. The change is not live yet.', undefined, { id: 'entry-write-result' });
    await settle();
    const publish = [...document.querySelectorAll<HTMLButtonElement>('button')].find((b) => b.textContent?.trim() === 'Publish changes');
    if (!publish) throw new Error('no Publish changes button');
    await click(publish);
    for (let i = 0; i < 100 && !document.body.textContent?.includes('Changes published.'); i++) await settle();
    const texts = [...document.querySelectorAll('.ui-toast-text')].map((t) => t.textContent);
    expect(texts).toEqual(['Changes published.']);
    expect(deploysRequests).toBe(0);
  } finally {
    await page.unmount();
  }
});

test('a static publish says when the change is online', async () => {
  phone(false);
  const live = { ...entry, author_id: 'u1', status: 'published' as const, has_draft: true, version: 2 };
  const page = await mount('form', live, me, {}, false, {
    effective_render_mode: 'static',
    languages: [{ code: 'en', name: 'English', direction: 'ltr', url_prefix: '', is_default: true }],
  });
  const started = new Date(Date.now() + 1000).toISOString();
  deployRunResponses = [[], [deployRun('running', started)], [deployRun('succeeded', started)]];
  jest.useFakeTimers();
  try {
    page.client.setQueryData(publishStateKeys.all, {});
    const publish = [...document.querySelectorAll<HTMLButtonElement>('button')].find((b) => b.textContent?.trim() === 'Publish changes');
    if (!publish) throw new Error('no Publish changes button');
    await press(publish);
    expect(page.client.getQueryState(publishStateKeys.all)?.isInvalidated).toBe(true);
    expect(document.body.textContent).toContain('Published. The change is going online.');
    expect(announcementText()).toBe('Published. The change is going online.');
    expect(deploysRequests).toBe(1);

    await advancePublishClock(2999);
    expect(deploysRequests).toBe(1);
    await advancePublishClock(1);
    expect(deploysRequests).toBe(2);
    expect(document.body.textContent).toContain('Published. The change is going online.');
    expect(document.body.textContent).not.toContain('The change is online.');

    await advancePublishClock(3000);
    expect(deploysRequests).toBe(3);
    expect(document.body.textContent).toContain('The change is online.');
    expect(document.body.textContent).not.toContain('Published. The change is going online.');
    expect(announcementText()).toBe('The change is online.');
    const action = document.querySelector<HTMLAnchorElement>('.ui-toast-act');
    expect(action?.textContent).toBe('View page');
    expect(action?.getAttribute('href')).toBe('http://site.test/');

    await advancePublishClock(3000);
    expect(deploysRequests).toBe(3);
  } finally {
    await page.unmount();
  }
});

const STATIC_SITE: Partial<AdminSite> = {
  effective_render_mode: 'static',
  languages: [{ code: 'en', name: 'English', direction: 'ltr', url_prefix: '', is_default: true }],
};
const publishChanges = () => {
  const found = [...document.querySelectorAll<HTMLButtonElement>('button')].reverse().find((b) => b.textContent?.trim() === 'Publish changes');
  if (!found) throw new Error('no Publish changes button');
  return found;
};
const answerLater = () => {
  let answer: (runs: DeployRun[]) => void = () => {};
  const runs = new Promise<DeployRun[]>((resolve) => {
    answer = resolve;
  });
  return { runs, answer: (list: DeployRun[]) => act(async () => answer(list)) };
};

for (const [write, was, now] of [
  ['publish', 'Published. The change is going online.', 'draft'],
  ['publish', 'Published. The change is going online.', 'published'],
  ['unpublish', 'The page is being taken offline.', 'published'],
] as const) {
  test(`a static ${write} that someone else changed to ${now} before the run is not reported as done`, async () => {
    phone(false);
    const live = { ...entry, author_id: 'u1', status: 'published' as const, has_draft: write === 'publish', version: 2 };
    const page = await mount('form', live, me, {}, false, STATIC_SITE);
    const started = new Date(Date.now() + 1000).toISOString();
    deployRunResponses = [[], [deployRun('succeeded', started)]];
    if (write === 'unpublish') await click(need('More publish options'));
    jest.useFakeTimers();
    try {
      await press(write === 'publish' ? publishChanges() : need('Unpublish'));
      expect(document.body.textContent).toContain(was);
      storedStatus = now;
      storedAt = '2099-01-01T00:00:00Z';
      await advancePublishClock(3000);
      await flushMicrotasks(30);
      expect([...document.querySelectorAll('.ui-toast-text')].map((t) => t.textContent)).toEqual(['This page was changed again after your change.']);
      expect(document.querySelector('.ui-toast-act')?.textContent).toBe('Open Publishing');
    } finally {
      await page.unmount();
    }
  });
}

test('a change whose run skipped the upload is saved for the next publish', async () => {
  phone(false);
  const live = { ...entry, author_id: 'u1', status: 'published' as const, version: 2 };
  const page = await mount('form', live, me, {}, false, STATIC_SITE);
  const started = new Date(Date.now() + 1000).toISOString();
  deployRunResponses = [[], [{ ...deployRun('succeeded', started), upload_skipped: true }]];
  await click(need('More publish options'));
  jest.useFakeTimers();
  try {
    await press(need('Unpublish'));
    expect(new URLSearchParams(deploysQuery).get('entry')).toBe('e1');
    expect(Date.parse(new URLSearchParams(deploysQuery).get('since') ?? '')).toBeGreaterThan(0);
    await advancePublishClock(3000);
    await flushMicrotasks(30);
    expect([...document.querySelectorAll('.ui-toast-text')].map((t) => t.textContent)).toEqual(['Saved for the next publish.']);
    expect(document.querySelector('.ui-toast-act')?.textContent).toBe('Open Publishing');
  } finally {
    await page.unmount();
  }
});

test('a static publish answered after the editor was left starts no watch', async () => {
  phone(false);
  const live = { ...entry, author_id: 'u1', status: 'published' as const, has_draft: true, version: 2 };
  const page = await mount('form', live, me, {}, false, STATIC_SITE);
  let release = () => {};
  publishAnswer = new Promise((resolve) => {
    release = resolve;
  });
  await press(publishChanges());
  await page.unmount();
  release();
  await settle();
  await settle();
  expect(storedStatus).toBe('published');
  expect(deploysRequests).toBe(0);
});

test('a run answer that arrives after five minutes is dropped', async () => {
  phone(false);
  const live = { ...entry, author_id: 'u1', status: 'published' as const, has_draft: true, version: 2 };
  const page = await mount('form', live, me, {}, false, STATIC_SITE);
  const started = new Date(Date.now() + 1000).toISOString();
  const late = answerLater();
  deployRunResponses = [late.runs];
  jest.useFakeTimers();
  try {
    await press(publishChanges());
    expect(deploysRequests).toBe(1);
    await advancePublishClock(5 * 60_000);
    await late.answer([deployRun('succeeded', started)]);
    await flushMicrotasks(30);
    expect(document.body.textContent).toContain('Published. The change is going online.');
    expect(document.body.textContent).not.toContain('The change is online.');
  } finally {
    await page.unmount();
  }
});

test('a second static publish replaces the first watch while it still waits', async () => {
  phone(false);
  const live = { ...entry, author_id: 'u1', status: 'published' as const, has_draft: true, version: 2 };
  const page = await mount('form', live, me, {}, false, STATIC_SITE);
  const started = new Date(Date.now() + 1000).toISOString();
  const first = answerLater();
  deployRunResponses = [first.runs, []];
  try {
    await press(publishChanges());
    expect(deploysRequests).toBe(1);
    await press(publishChanges());
    await flushMicrotasks(30);
    expect(deploysRequests).toBe(2);

    await first.answer([deployRun('succeeded', started)]);
    await settle();
    expect([...document.querySelectorAll('.ui-toast-text')].map((t) => t.textContent)).toEqual(['Published. The change is going online.']);
  } finally {
    await page.unmount();
  }
});

test('a static publish watch stops asking after five minutes', async () => {
  phone(false);
  const live = { ...entry, author_id: 'u1', status: 'published' as const, has_draft: true, version: 2 };
  const page = await mount('form', live, me, {}, false, {
    effective_render_mode: 'static',
    languages: [{ code: 'en', name: 'English', direction: 'ltr', url_prefix: '', is_default: true }],
  });
  jest.useFakeTimers();
  try {
    const publish = [...document.querySelectorAll<HTMLButtonElement>('button')].find((b) => b.textContent?.trim() === 'Publish changes');
    if (!publish) throw new Error('no Publish changes button');
    await press(publish);
    expect(deploysRequests).toBe(1);
    for (let i = 0; i < 99; i++) await advancePublishClock(3000);
    expect(deploysRequests).toBe(100);
    await advancePublishClock(3000);
    expect(deploysRequests).toBe(100);
    expect(document.body.textContent).toContain('Published. The change is going online.');
  } finally {
    await page.unmount();
  }
});

test('leaving the editor stops the static publish watch', async () => {
  phone(false);
  const live = { ...entry, author_id: 'u1', status: 'published' as const, has_draft: true, version: 2 };
  const page = await mount('form', live, me, {}, false, {
    effective_render_mode: 'static',
    languages: [{ code: 'en', name: 'English', direction: 'ltr', url_prefix: '', is_default: true }],
  });
  jest.useFakeTimers();
  const publish = [...document.querySelectorAll<HTMLButtonElement>('button')].find((b) => b.textContent?.trim() === 'Publish changes');
  if (!publish) throw new Error('no Publish changes button');
  await press(publish);
  expect(deploysRequests).toBe(1);
  await page.unmount();
  await advancePublishClock(6000);
  expect(deploysRequests).toBe(1);
});

test('a publisher who may not read deploys keeps the first static publish message', async () => {
  phone(false);
  const answer = globalThis.fetch;
  let denied = 0;
  globalThis.fetch = Object.assign(
    async (input: Parameters<typeof fetch>[0], init?: RequestInit) => {
      if (new URL(String(input), 'http://localhost').pathname.endsWith('/deploys')) {
        denied++;
        return Response.json({ detail: 'Forbidden' }, { status: 403 });
      }
      return answer(input, init);
    },
    { preconnect: realFetch.preconnect },
  );
  const live = { ...entry, author_id: 'u1', status: 'published' as const, has_draft: true, version: 2 };
  const page = await mount('form', live, me, {}, false, {
    effective_render_mode: 'static',
    languages: [{ code: 'en', name: 'English', direction: 'ltr', url_prefix: '', is_default: true }],
  });
  jest.useFakeTimers();
  try {
    const publish = [...document.querySelectorAll<HTMLButtonElement>('button')].find((b) => b.textContent?.trim() === 'Publish changes');
    if (!publish) throw new Error('no Publish changes button');
    await press(publish);
    expect(document.body.textContent).toContain('Published. The change is going online.');
    expect(document.body.textContent).not.toContain('Forbidden');
    expect(denied).toBe(1);

    await advancePublishClock(3000);
    expect(denied).toBe(1);
    expect(document.body.textContent).toContain('Published. The change is going online.');
  } finally {
    await page.unmount();
  }
});


test('leaving the editor closes the static publish message for the top bar', async () => {
  phone(false);
  const live = { ...entry, author_id: 'u1', status: 'published' as const, has_draft: true, version: 2 };
  const page = await mount('form', live, me, {}, false, {
    effective_render_mode: 'static',
    languages: [{ code: 'en', name: 'English', direction: 'ltr', url_prefix: '', is_default: true }],
  });
  const publish = [...document.querySelectorAll<HTMLButtonElement>('button')].find((b) => b.textContent?.trim() === 'Publish changes');
  if (!publish) throw new Error('no Publish changes button');
  await press(publish);
  expect(document.body.textContent).toContain('Published. The change is going online.');
  await page.leave();
  expect(document.body.textContent).not.toContain('Published. The change is going online.');
});

test('a failed static publish links to Publishing', async () => {
  phone(false);
  const live = { ...entry, author_id: 'u1', status: 'published' as const, has_draft: true, version: 2 };
  const page = await mount('form', live, me, {}, false, {
    effective_render_mode: 'static',
    languages: [{ code: 'en', name: 'English', direction: 'ltr', url_prefix: '', is_default: true }],
  });
  const started = new Date(Date.now() + 1000).toISOString();
  deployRunResponses = [[deployRun('failed', started)]];
  jest.useFakeTimers();
  try {
    const publish = [...document.querySelectorAll<HTMLButtonElement>('button')].find((b) => b.textContent?.trim() === 'Publish changes');
    if (!publish) throw new Error('no Publish changes button');
    await press(publish);
    expect(document.body.textContent).toContain('The change is not online yet: publishing failed.');
    expect(document.body.textContent).not.toContain('Published. The change is going online.');
    const action = document.querySelector<HTMLAnchorElement>('.ui-toast-act');
    expect(action?.textContent).toBe('Open Publishing');
    expect(action?.getAttribute('href')).toBe('/publishing');

    await advancePublishClock(3000);
    expect(deploysRequests).toBe(1);
  } finally {
    await page.unmount();
  }
});

test('a static unpublish says when the page is offline', async () => {
  phone(false);
  const live = { ...entry, author_id: 'u1', status: 'published' as const, version: 2 };
  const page = await mount('form', live, me, {}, false, {
    effective_render_mode: 'static',
    languages: [{ code: 'en', name: 'English', direction: 'ltr', url_prefix: '', is_default: true }],
  });
  const started = new Date(Date.now() + 1000).toISOString();
  deployRunResponses = [[deployRun('running', started)], [deployRun('succeeded', started)]];
  await click(need('More publish options'));
  jest.useFakeTimers();
  try {
    await press(need('Unpublish'));
    expect(document.body.textContent).toContain('The page is being taken offline.');
    expect(deploysRequests).toBe(1);

    await advancePublishClock(3000);
    expect(deploysRequests).toBe(2);
    expect(document.body.textContent).toContain('The page is offline.');
    expect(document.body.textContent).not.toContain('The page is being taken offline.');
    const action = document.querySelector('.ui-toast-act');
    expect(action).toBeNull();

    await advancePublishClock(3000);
    expect(deploysRequests).toBe(2);
  } finally {
    await page.unmount();
  }
});

test('moving a static page to the trash says when the page is offline', async () => {
  phone(false);
  const answer = globalThis.fetch;
  globalThis.fetch = Object.assign(
    async (input: Parameters<typeof fetch>[0], init?: RequestInit) => {
      if (new URL(String(input), 'http://localhost').pathname.endsWith('/entries/e1/references')) {
        return Response.json({ data: [], total: 0, restricted_entries: 0, restricted_menus: 0, complete: true });
      }
      return answer(input, init);
    },
    { preconnect: realFetch.preconnect },
  );
  const live = { ...entry, author_id: 'u1', status: 'published' as const, version: 2 };
  const page = await mount('form', live, me, {}, false, {
    effective_render_mode: 'static',
    languages: [{ code: 'en', name: 'English', direction: 'ltr', url_prefix: '', is_default: true }],
  });
  const started = new Date(Date.now() + 1000).toISOString();
  deployRunResponses = [[deployRun('running', started)], [deployRun('succeeded', started)]];
  await click(need('More actions'));
  await act(async () => menuItem('Move to trash')?.click());
  await settle();
  jest.useFakeTimers();
  try {
    const dialog = q('[role="alertdialog"]');
    const confirm = [...dialog.querySelectorAll<HTMLButtonElement>('button')].find((b) => b.textContent === 'Move to trash');
    if (!confirm) throw new Error('no trash confirmation');
    await press(confirm);
    expect(document.body.textContent).toContain('The page is being taken offline.');
    expect(document.body.textContent).toContain('Moved to trash. It will be deleted for good in 30 days.');
    expect(deploysRequests).toBe(1);
    await advancePublishClock(3000);
    expect(deploysRequests).toBe(2);
    expect(document.body.textContent).toContain('The page is offline.');
    expect(document.querySelector<HTMLAnchorElement>('.ui-toast-act')?.textContent).not.toBe('View page');
  } finally {
    await page.unmount();
  }
});

test('a static unpublish without automatic publishing waits for the next publish', async () => {
  phone(false);
  const live = { ...entry, author_id: 'u1', status: 'published' as const, version: 2 };
  const page = await mount('form', live, me, {}, false, {
    effective_render_mode: 'static',
    automatic_publishing: false,
    languages: [{ code: 'en', name: 'English', direction: 'ltr', url_prefix: '', is_default: true }],
  });
  try {
    await click(need('More publish options'));
    await act(async () => need('Unpublish').click());
    await flushMicrotasks();
    expect(document.body.textContent).toContain('Saved for the next publish.');
    expect(document.body.textContent).not.toContain('The page is being taken offline.');
    const action = document.querySelector<HTMLAnchorElement>('.ui-toast-act');
    expect(action?.textContent).toBe('Open Publishing');
    expect(action?.getAttribute('href')).toBe('/publishing');
    expect(deploysRequests).toBe(0);
  } finally {
    await page.unmount();
  }
});

test('history rows name the changes their metadata shows without reading each revision', async () => {
  phone(false);
  const page = await mount('form');
  try {
    await click(need('History'));
    const rows = [...document.querySelectorAll('.ed-rev')].map((row) => row.textContent);
    expect(rows[0]).toContain('Title and address changed');
    expect(rows[1]).toContain('Title changed');
    expect(revisionDetailRequests).toEqual([]);
  } finally {
    await page.unmount();
  }
});

test('an unsaved title does not rewrite the newest history row', async () => {
  phone(false);
  revisionRows = [
    { id: 'r1', title: 'Home', slug: 'home', status: 'draft', created_at: '2026-12-01T09:00:00Z' },
    { id: 'r2', title: 'First', slug: 'start', status: 'draft', created_at: '2026-12-01T08:00:00Z' },
  ];
  const page = await mount('form');
  try {
    await click(need('History'));
    const labels = () => {
      const row = document.querySelector('.ed-rev');
      if (!row) throw new Error('no history row');
      return [...row.querySelectorAll('.ed-rev-s')].map((span) => span.textContent);
    };
    expect(labels()).toEqual(['draft · Home']);
    await setTitle('Typed but unsaved');
    await settle();
    expect(labels()).toEqual(['draft · Home']);
  } finally {
    await page.unmount();
  }
});

test('the focus bar announces the save state, not the word count', async () => {
  phone(false);
  const page = await mount('form');
  try {
    await click(q('.ed-focus-button'));
    expect(q('.ed').hasAttribute('data-focus')).toBe(true);
    const bar = q('.ed-focus-bar');
    expect(bar.getAttribute('role')).toBeNull();
    const live = bar.querySelector('[role="status"]');
    expect(live?.textContent).toBe('Saved to draft');
    expect(live?.textContent).not.toContain('words');
  } finally {
    await page.unmount();
  }
});

test('focus mode saved in the preferences is active when the editor opens again', async () => {
  const { unmount } = await mount('form', entry, me, { editor_focus_mode: true });
  try {
    expect(document.querySelector('.ed[data-focus]')).not.toBeNull();
    expect(document.querySelector('.ed-focus-button')?.getAttribute('aria-pressed')).toBe('true');
  } finally {
    await unmount();
  }
});

test('the live preview layout is gated by the same permission as the pane', async () => {
  const withoutRead: Profile = { ...me, capabilities: me.capabilities.filter((capability) => capability !== 'entries:read') };
  const { unmount } = await mount('form', entry, withoutRead, {}, true);
  try {
    expect(document.querySelector('.ed-live')).toBeNull();
    expect(q('.ed').getAttribute('data-live')).toBeNull();
  } finally {
    await unmount();
  }
});

test('the editor registers focus mode with the shell while it is mounted', async () => {
  phone(false);
  expect(shellCommands().some((command) => command.id === 'focus-mode')).toBe(false);
  const page = await mount('form');
  try {
    const command = shellCommands().find((item) => item.id === 'focus-mode');
    expect(command).toBeDefined();
    expect(q('.ed').hasAttribute('data-focus')).toBe(false);
    await act(async () => command?.run());
    await settle();
    expect(q('.ed').hasAttribute('data-focus')).toBe(true);
  } finally {
    await page.unmount();
  }
  expect(shellCommands().some((command) => command.id === 'focus-mode')).toBe(false);
});

test('a stored width below the narrow window minimum is raised to the width drawn', async () => {
  phone(false);
  class FakeResizeObserver {
    callback: (...args: unknown[]) => void;
    element: Element | null = null;
    constructor(callback: (...args: unknown[]) => void) {
      this.callback = callback;
      observers.push(this);
    }
    observe(element: Element) {
      this.element = element;
    }
    unobserve() {}
    disconnect() {}
    fire() {
      this.callback([], this);
    }
  }
  const observers: FakeResizeObserver[] = [];
  const realObserver = Object.getOwnPropertyDescriptor(globalThis, 'ResizeObserver');
  Object.defineProperty(globalThis, 'ResizeObserver', { configurable: true, writable: true, value: FakeResizeObserver });
  localStorage.setItem('sill.editor.fields-width', '10');
  const page = await mount('visual');
  try {
    const ed = q('.ed');
    ed.getBoundingClientRect = () => new DOMRect(0, 0, 1200, 800);
    await act(async () => observers.forEach((observer) => observer.fire()));
    await settle();
    expect(localStorage.getItem('sill.editor.fields-width')).toBe('14');
    expect(ed.style.getPropertyValue('--ed-fields')).toBe('14%');
    expect(q('[role="separator"]').getAttribute('aria-valuenow')).toBe('14');
  } finally {
    if (realObserver) Object.defineProperty(globalThis, 'ResizeObserver', realObserver);
    else Reflect.deleteProperty(globalThis, 'ResizeObserver');
    await page.unmount();
  }
});


test('a phone minimum does not overwrite the stored desktop width', async () => {
  phone(true);
  class FakeResizeObserver {
    callback: (...args: unknown[]) => void;
    constructor(callback: (...args: unknown[]) => void) {
      this.callback = callback;
      observers.push(this);
    }
    observe() {}
    unobserve() {}
    disconnect() {}
    fire() {
      this.callback([], this);
    }
  }
  const observers: FakeResizeObserver[] = [];
  const realObserver = Object.getOwnPropertyDescriptor(globalThis, 'ResizeObserver');
  Object.defineProperty(globalThis, 'ResizeObserver', { configurable: true, writable: true, value: FakeResizeObserver });
  localStorage.setItem('sill.editor.fields-width', '10');
  const page = await mount('visual');
  try {
    const ed = q('.ed');
    ed.getBoundingClientRect = () => new DOMRect(0, 0, 390, 800);
    await act(async () => observers.forEach((observer) => observer.fire()));
    await settle();
    expect(ed.style.getPropertyValue('--ed-fields')).toBe('42%');
    expect(localStorage.getItem('sill.editor.fields-width')).toBe('10');
  } finally {
    if (realObserver) Object.defineProperty(globalThis, 'ResizeObserver', realObserver);
    else Reflect.deleteProperty(globalThis, 'ResizeObserver');
    await page.unmount();
  }
});

test('the form picker draws each choice from a private preview address while the preview pane is closed', async () => {
  phone(false);
  const page = await mount('form');
  try {
    expect(document.querySelector('.ed-live')).toBeNull();
    await click(q('.sec-add'));
    await settle();
    expect(puts.length).toBeGreaterThan(0);
    expect(liveBodies.at(-1)).toEqual({ type: 'page', slug: 'home', lang: 'en', title: 'Section samples', body: [], seo: {} });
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

// ---- the popover on the page (#795) ---------------------------------------------------

// A click on a marked field, as the page's edit layer reports it.
const pageSelect = (key: string, field: string, click = newToken()) => fromPage({ type: 'select', key, field, rect: { x: 20, y: 30, width: 90, height: 40 }, session: click });

// What the admin sent the page, reloads included.
let told: unknown[] = [];
const source = { postMessage: (message: unknown) => void told.push(message) };
async function fromPage(data: Record<string, unknown>) {
  const frame = q<HTMLIFrameElement>('.ed-live-frame');
  Object.defineProperty(frame, 'contentWindow', { configurable: true, get: () => source });
  const token = /sill-token=([0-9a-f]{32})/.exec(frame.src)?.[1];
  const event = new MessageEvent('message', {
    origin: new URL(PREVIEW).origin,
    data: { sill: 'live-edit', v: 1, token, ...data },
  });
  Object.defineProperty(event, 'source', { value: source });
  await act(async () => {
    window.dispatchEvent(event);
  });
  await settle();
}
const popover = () => document.querySelector<HTMLElement>('.ed-short');
const inPopover = (label: string) => {
  const found = [...(popover()?.querySelectorAll('label') ?? [])].find((l) => l.textContent === label);
  const input = found && document.getElementById(found.htmlFor);
  if (!(input instanceof HTMLInputElement)) throw new Error(`no ${label}`);
  return input;
};
const popoverButton = (text: string) => {
  const b = [...(popover()?.querySelectorAll('button') ?? [])].find((el) => el.textContent === text);
  if (!b) throw new Error(`no ${text}`);
  return b;
};
const save = async () => {
  await act(async () => {
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 's', ctrlKey: true, bubbles: true }));
  });
  await settle();
  return saves.at(-1);
};

test('a button saved in the popover stores the same body as the form', async () => {
  phone(false);
  const form = await mount('form');
  const field = (sel: string) => q<HTMLInputElement>(`.sec-host[data-key="cta"] ${sel}`);
  await type(field('[data-field="button.text"]'), 'Join');
  const link = [...document.querySelectorAll<HTMLInputElement>('.sec-host[data-key="cta"] .sec-pair input')][1];
  if (!link) throw new Error('no link');
  await type(link, '/join/');
  const byForm = await save();
  await form.unmount();
  document.body.innerHTML = '';
  localStorage.clear();
  saves = [];

  const page = await mount('visual');
  try {
    await settle();
    await pageSelect('cta', 'button.text');
    expect(document.activeElement).toBe(inPopover('Button text'));
    await type(inPopover('Button text'), 'Join');
    await type(inPopover('Button link'), '/join/');
    await click(popoverButton('Save'));
    expect(popover()).toBeNull();
    expect(document.activeElement).toBe(q('.ed-live-frame'));
    const byPopover = await save();
    expect(JSON.stringify(byForm)).toContain('"button":{"text":"Join","href":"/join/"}');
    expect(byPopover).toEqual(byForm);
  } finally {
    await page.unmount();
  }
});

for (const how of ['Escape', 'Cancel'] as const) {
  test(`${how} closes the popover, changes nothing and gives focus back to the page`, async () => {
    phone(false);
    const page = await mount('visual');
    try {
      await settle();
      await pageSelect('cta', 'button.text');
      const input = inPopover('Button text');
      await type(input, 'Dropped');
      if (how === 'Cancel') await click(popoverButton('Cancel'));
      else {
        await act(async () => {
          input.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true }));
        });
        await settle();
      }
      expect(popover()).toBeNull();
      expect(document.activeElement).toBe(q('.ed-live-frame'));
      expect(q<HTMLInputElement>('[data-field="button.text"]').value).not.toBe('Dropped');
      // The section stays selected, and its fields stay beside the page.
      expect(q('.sec-host[data-key="cta"]').hasAttribute('data-selected')).toBe(true);
    } finally {
      await page.unmount();
    }
  });
}

test('at 390 px Escape in the popover closes only it, not the section sheet', async () => {
  phone(true);
  const page = await mount('visual');
  try {
    await settle();
    await pageSelect('cta', 'button.text');
    expect(popover()).not.toBeNull();
    expect(q('.ed').hasAttribute('data-picked')).toBe(true);
    await act(async () => {
      inPopover('Button text').dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true }));
    });
    await settle();
    expect(popover()).toBeNull();
    expect(q('.ed').hasAttribute('data-picked')).toBe(true);
  } finally {
    await page.unmount();
  }
});

test('a blank button text is not saved, and an unknown section or field opens nothing', async () => {
  phone(false);
  const page = await mount('visual');
  try {
    await settle();
    await pageSelect('nope', 'button.text');
    expect(popover()).toBeNull();
    await pageSelect('cta', 'buttons.0.text');
    expect(popover()).toBeNull();
    expect(q('.ed').hasAttribute('data-picked')).toBe(false);
    await pageSelect('cta', 'button.text');
    await type(inPopover('Button text'), ' ');
    await click(popoverButton('Save'));
    expect(popover()?.textContent).toContain('Button text is required.');
  } finally {
    await page.unmount();
  }
});

test('a collapsed card shows the draft section drawn by the theme, with no preview pane open', async () => {
  phone(false);
  const [first, ...rest] = entry.body;
  if (!first) throw new Error('no hero');
  const page = await mount('form', { ...entry, body: [Object.assign({}, first, { collapsed: true }), ...rest] });
  try {
    await settle();
    expect(puts).toHaveLength(1);
    const thumbs = [...document.querySelectorAll('.sec-card-thumb iframe')].map((f) => f.getAttribute('src'));
    expect(thumbs).toEqual([`${PREVIEW}sample/_draft/hero/#sill-sample`]);
  } finally {
    await page.unmount();
  }
});

test('a collapsed card scrolled into view after its draft expired renews the drawing without an edit', async () => {
  phone(false);
  class FakeIntersectionObserver {
    element: Element | null = null;
    callback: (...args: unknown[]) => void;
    constructor(callback: (...args: unknown[]) => void) {
      this.callback = callback;
      observers.push(this);
    }
    observe(element: Element) {
      this.element = element;
    }
    unobserve() {}
    disconnect() {}
    fire(intersecting: boolean) {
      this.callback([{ isIntersecting: intersecting, target: this.element }], this);
    }
  }
  const observers: FakeIntersectionObserver[] = [];
  const realObserver = Object.getOwnPropertyDescriptor(globalThis, 'IntersectionObserver');
  Object.defineProperty(globalThis, 'IntersectionObserver', { configurable: true, writable: true, value: FakeIntersectionObserver });
  const [first, ...rest] = entry.body;
  if (!first) throw new Error('no hero');
  const page = await mount('form', { ...entry, body: [Object.assign({}, first, { collapsed: true }), ...rest] });
  const pause = () => act(async () => new Promise((resolve) => setTimeout(resolve, 1100)));
  try {
    await settle();
    expect(puts).toHaveLength(1);
    expect(observers.length).toBeGreaterThan(0);
    setSystemTime(Date.now() + 31 * 60_000);
    const stale = q('.sec-card-thumb iframe');
    await act(async () => observers.at(-1)?.fire(false));
    await act(async () => observers.at(-1)?.fire(true));
    await pause();
    expect(puts).toHaveLength(2);
    expect(q('.sec-card-thumb iframe')).not.toBe(stale);
  } finally {
    setSystemTime();
    if (realObserver) Object.defineProperty(globalThis, 'IntersectionObserver', realObserver);
    else Reflect.deleteProperty(globalThis, 'IntersectionObserver');
    await page.unmount();
  }
});

test('a second selection while the popover is open changes neither its field nor its text', async () => {
  phone(false);
  const page = await mount('visual', { ...entry, body: [...entry.body, section('sectionCta', 'last')] });
  try {
    await settle();
    await pageSelect('cta', 'button.text');
    await type(inPopover('Button text'), 'Join');
    await pageSelect('last', 'button.text');
    expect(inPopover('Button text').value).toBe('Join');
    await click(popoverButton('Save'));
    const body = await save();
    expect(body).toMatchObject([{ _key: 'hero' }, { _key: 'cta', button: { text: 'Join' } }, { _key: 'last', button: { text: q<HTMLInputElement>('.sec-host[data-key="last"] [data-field="button.text"]').value } }]);
    expect(q<HTMLInputElement>('.sec-host[data-key="last"] [data-field="button.text"]').value).not.toBe('Join');
  } finally {
    await page.unmount();
  }
});

test('a popover edit that cannot be applied stays open with its text until the editor cancels', async () => {
  phone(false);
  const page = await mount('visual');
  try {
    await settle();
    await pageSelect('cta', 'button.text');
    await type(inPopover('Button text'), 'Keep me');
    // The section goes away under the popover, as a change from outside it would.
    const body: unknown = q('.ProseMirror');
    if (!hasEditor(body)) throw new Error('no editor');
    await act(async () => {
      body.editor.commands.clearContent(true);
    });
    await settle();
    expect(document.querySelector('.sec-host[data-key="cta"]')).toBeNull();
    await click(popoverButton('Save'));
    expect(inPopover('Button text').value).toBe('Keep me');
    expect(popover()?.querySelector('[role="alert"]')?.textContent).toContain('can no longer be edited');
    await click(popoverButton('Cancel'));
    expect(popover()).toBeNull();
  } finally {
    await page.unmount();
  }
});

test('expanding and collapsing a card after its preview draft expired draws it from a fresh draft', async () => {
  phone(false);
  const [first, ...rest] = entry.body;
  if (!first) throw new Error('no hero');
  const page = await mount('form', { ...entry, body: [Object.assign({}, first, { collapsed: true }), ...rest] });
  // Longer than the pause before a draft goes out for the thumbnails.
  const pause = () => act(async () => new Promise((resolve) => setTimeout(resolve, 1100)));
  try {
    await settle();
    expect(puts).toHaveLength(1);
    setSystemTime(Date.now() + 31 * 60_000);
    await click(q('button[aria-label^="Expand"]'));
    await click(q('button[aria-label^="Collapse"]'));
    const stale = q('.sec-card-thumb iframe');
    await pause();
    expect(puts).toHaveLength(2);
    // The same address again, so only a new frame loads it.
    expect(q('.sec-card-thumb iframe')).not.toBe(stale);
  } finally {
    setSystemTime();
    await page.unmount();
  }
});

// ---- typing on the page (#786) ----------------------------------------------------------

// The id the admin gave the last typing it started.
const session = () => told.flatMap((m) => (typeof m === 'object' && m !== null && 'session' in m ? [m.session] : [])).at(-1);
let inputs = 0;
const typed = (text: string, key = 'hero', field = 'heading', id = session() ?? 'a'.repeat(32)) => fromPage({ type: 'input', key, field, text, session: id, n: ++inputs, seen: inputs - 1 });
const pageStep = (step: string, text: string) => fromPage({ type: 'history', step, from: { session: session(), n: ++inputs, seen: inputs - 1, text } });
const typingEnds = (id = session()) => fromPage({ type: 'edit-end', key: 'hero', field: 'heading', session: id });
const heading = () => q<HTMLInputElement>('.sec-host[data-key="hero"] [data-field="heading"]');

test('typing on the page updates the form each time, stores the same body as the form, and undoes at once', async () => {
  phone(false);
  const form = await mount('form');
  await type(heading(), 'Hello');
  const byForm = await save();
  await form.unmount();
  document.body.innerHTML = '';
  localStorage.clear();

  const page = await mount('visual');
  try {
    const before = heading().value;
    await pageSelect('hero', 'heading');
    expect(told.at(-1)).toEqual({ sill: 'live-edit', v: 1, type: 'edit-text', key: 'hero', field: 'heading', text: before, session: expect.any(String) });
    // Focus stays on the page, not in the form.
    expect(document.activeElement).not.toBe(heading());
    expect(q('.sec-host[data-key="hero"]').hasAttribute('data-selected')).toBe(true);
    for (const text of ['H', 'He', 'Hello']) {
      await typed(text);
      expect(heading().value).toBe(text);
      // Longer than the pause that starts a new undo step while typing in the form.
      await act(async () => new Promise((resolve) => setTimeout(resolve, 550)));
    }
    expect(await save()).toEqual(byForm);
    // Enter or Escape on the page.
    await typingEnds();
    await click(historyButton('Undo'));
    expect(heading().value).toBe(before);
    expect(told.at(-1)).toMatchObject({ type: 'set-text', key: 'hero', field: 'heading', text: before });
    expect(historyButton('Undo').getAttribute('aria-disabled')).toBe('true');
    await click(historyButton('Redo'));
    expect(heading().value).toBe('Hello');
  } finally {
    await page.unmount();
  }
});

test('the page may change only the field being typed in, and only while it is', async () => {
  phone(false);
  const page = await mount('visual');
  try {
    const before = heading().value;
    await typed('Early');
    expect(heading().value).toBe(before);
    await pageSelect('hero', 'heading');
    await typed('Other', 'hero', 'subheading');
    await typed('Other', 'cta', 'heading');
    expect(q<HTMLTextAreaElement>('.sec-host[data-key="hero"] [data-field="subheading"]').value).not.toBe('Other');
    expect(q<HTMLInputElement>('.sec-host[data-key="cta"] [data-field="heading"]').value).not.toBe('Other');
    await typed('Two\nlines');
    expect(heading().value).toBe('Two lines');
    expect(told.at(-1)).toMatchObject({ type: 'set-text', field: 'heading', text: 'Two lines' });
    await typingEnds();
    await typed('Late');
    expect(heading().value).toBe('Two lines');
  } finally {
    await page.unmount();
  }
});

const historyButton = (name: string) => q<HTMLButtonElement>(`.ed-live-history [aria-label="${name}"]`);
async function shortcut(target: Element, init: KeyboardEventInit = {}) {
  const event = new KeyboardEvent('keydown', { key: 'z', code: 'KeyZ', ctrlKey: true, bubbles: true, cancelable: true, ...init });
  await act(async () => void target.dispatchEvent(event));
  await settle();
  return event.defaultPrevented;
}

test('the shortcut undoes typing on the page from the page, during and after it, and from the admin around it', async () => {
  phone(false);
  const page = await mount('visual');
  try {
    const before = heading().value;
    await pageSelect('hero', 'heading');
    await typed('One');
    await typed('One two');
    await pageStep('undo', 'One two');
    expect(heading().value).toBe(before);
    // Typing goes on, so the page gets the text as the answer to its last message.
    expect(told.at(-1)).toMatchObject({ type: 'set-text', text: before, answers: { session: session(), n: inputs } });
    await pageStep('redo', before);
    expect(heading().value).toBe('One two');
    await typingEnds();
    await fromPage({ type: 'history', step: 'undo' });
    expect(heading().value).toBe(before);
    expect(await shortcut(document.body, { shiftKey: true, key: 'Z' })).toBe(true);
    expect(heading().value).toBe('One two');
    expect(await shortcut(q('.ed-live-width'))).toBe(true);
    expect(heading().value).toBe(before);
    await shortcut(document.body, { key: 'y', code: 'KeyY' });
    expect(await shortcut(q('.ed-title'))).toBe(false);
    expect(heading().value).toBe('One two');
  } finally {
    await page.unmount();
  }
});

test('the shortcut leaves a contenteditable control outside the body editor its own undo', async () => {
  phone(false);
  const page = await mount('visual');
  try {
    await pageSelect('hero', 'heading');
    await typed('Typed');
    await typingEnds();
    const note = document.body.appendChild(document.createElement('div'));
    note.contentEditable = 'true';
    const word = note.appendChild(document.createElement('b'));
    expect(await shortcut(word)).toBe(false);
    expect(heading().value).toBe('Typed');
  } finally {
    await page.unmount();
  }
});

test('the end or the input of an earlier typing in the same field does not touch the newer one', async () => {
  phone(false);
  const page = await mount('visual');
  try {
    await pageSelect('hero', 'heading');
    const first = session();
    if (typeof first !== 'string') throw new Error('no typing');
    await pageSelect('hero', 'heading');
    expect(session()).not.toBe(first);
    const before = heading().value;
    await typed('Earlier', 'hero', 'heading', first);
    expect(heading().value).toBe(before);
    await typingEnds(first);
    await typed('Kept');
    expect(heading().value).toBe('Kept');
  } finally {
    await page.unmount();
  }
});

test('typing in the form shows on the page with no request', async () => {
  phone(false);
  const page = await mount('visual');
  try {
    await fromPage({ type: 'ready' });
    const sent = puts.length;
    await type(heading(), 'From the form');
    expect(told.at(-1)).toEqual({ sill: 'live-edit', v: 1, type: 'set-text', key: 'hero', field: 'heading', text: 'From the form' });
    expect(puts).toHaveLength(sent);
  } finally {
    await page.unmount();
  }
});

for (const [where, view, small] of [['on a phone', 'visual', true], ['in the form view', 'form', false]] as const) {
  test(`${where} a click on the page's text focuses the form field instead`, async () => {
    phone(small);
    const page = await mount(view);
    try {
      if (view === 'form') await click(q('.ed-top-live'));
      await settle();
      await pageSelect('hero', 'heading');
      expect(document.activeElement).toBe(heading());
      expect(told).not.toContainEqual(expect.objectContaining({ type: 'edit-text' }));
    } finally {
      await page.unmount();
    }
  });
}

// ---- the page's own edit layer and the editor, joined (#786) ------------------------------

// Runs the real edit layer in this window as the framed page. Messages wait in
// a queue each way until the test delivers them, so either side can act first.
async function joinPage(sections: string) {
  const toPage: unknown[] = [];
  const toAdmin: unknown[] = [];
  const pageWindow = { postMessage: (message: unknown) => void toPage.push(message) };
  const adminWindow = { postMessage: (message: unknown) => void toAdmin.push(message) };
  const frame = q<HTMLIFrameElement>('.ed-live-frame');
  Object.defineProperty(frame, 'contentWindow', { configurable: true, get: () => pageWindow });
  const site = document.body.appendChild(document.createElement('main'));
  site.innerHTML = sections;
  const real = Object.getOwnPropertyDescriptor(window, 'parent');
  Object.defineProperty(window, 'parent', { configurable: true, value: adminWindow });
  location.hash = new URL(frame.src).hash;
  const stopLiveEdit = startLiveEdit();
  if (real) Object.defineProperty(window, 'parent', real);
  else Reflect.deleteProperty(window, 'parent');
  const send = async (data: unknown, origin: string, from: unknown) => {
    const event = new MessageEvent('message', { origin, data });
    Object.defineProperty(event, 'source', { value: from });
    await act(async () => void window.dispatchEvent(event));
  };
  const admin = async (count = toAdmin.length) => {
    for (const message of toAdmin.splice(0, count)) await send(message, new URL(PREVIEW).origin, pageWindow);
    await settle();
  };
  const pageGets = async () => {
    for (const message of toPage.splice(0)) await send(message, location.origin, adminWindow);
  };
  const all = async () => {
    while (toAdmin.length + toPage.length > 0) {
      await admin();
      await pageGets();
    }
  };
  const area = () => q('[data-sill-typing]');
  await all();
  return {
    admin,
    pageGets,
    all,
    area,
    enter: (html: string) => {
      area().innerHTML = html;
      area().dispatchEvent(new Event('input', { bubbles: true }));
    },
    key: (key: string, init: KeyboardEventInit = {}) => void area().dispatchEvent(new KeyboardEvent('keydown', { key, bubbles: true, cancelable: true, ...init })),
    leave: () => send({ sill: 'live-edit', v: 1, type: 'select', key: null, edit: false }, location.origin, adminWindow),
    stop: stopLiveEdit,
  };
}
const HERO = '<section data-sill-section="hero" data-sill-type="sectionHero"><h1 data-sill-field="heading"></h1><p data-sill-field="subheading" data-sill-multiline="true"></p></section>';
const CTRL_Z = { code: 'KeyZ', ctrlKey: true };
const typingNow = () => document.querySelector('[data-sill-typing]');

async function joined(run: (page: Awaited<ReturnType<typeof joinPage>>, title: HTMLElement) => Promise<void>) {
  phone(false);
  const editor = await mount('visual');
  try {
    const page = await joinPage(HERO);
    try {
      await run(page, q('main [data-sill-field="heading"]'));
      await page.leave();
    } finally {
      page.stop();
    }
  } finally {
    await editor.unmount();
  }
}

test('text typed and ended with Enter before the answer to a second quick click is kept', () =>
  joined(async (page, title) => {
    title.click();
    title.click();
    await page.admin(1);
    await page.pageGets();
    page.enter('Typed');
    page.key('Enter');
    await page.all();
    expect(heading().value).toBe('Typed');
    expect(title.textContent).toBe('Typed');
    expect(typingNow()).toBeNull();
  }));

test('of clicks on one field, another and the first again, the last one starts the typing', () =>
  joined(async (page, title) => {
    title.click();
    q('main [data-sill-field="subheading"]').click();
    title.click();
    await page.admin(1);
    await page.pageGets();
    // The answer to the first click: typing now would be lost to the later ones.
    expect(typingNow()).toBeNull();
    await page.all();
    page.enter('Typed');
    page.key('Enter');
    await page.all();
    expect(heading().value).toBe('Typed');
    expect(title.textContent).toBe('Typed');
    expect(typingNow()).toBeNull();
  }));

for (const end of ['goes on', 'ends with Enter'] as const) {
  test(`a key pressed after undo, before the page has the answer, goes into the restored text when typing ${end}`, () =>
    joined(async (page, title) => {
      const before = heading().value;
      title.click();
      await page.all();
      page.enter(`${before}B`);
      await page.all();
      page.key('z', CTRL_Z);
      page.enter(`${before}BC`);
      if (end === 'ends with Enter') page.key('Enter');
      await page.all();
      expect(heading().value).toBe(`${before}C`);
      expect(title.textContent).toBe(`${before}C`);
      if (end === 'ends with Enter') return;
      // The page has the answer now, so what it sends next is taken as it is.
      page.enter(`${before}CD`);
      await page.all();
      expect(heading().value).toBe(`${before}CD`);
      page.key('z', CTRL_Z);
      await page.all();
      expect(heading().value).toBe(before);
      expect(title.textContent).toBe(before);
    }));
}

test('two keys after undo, in different places and before the answer, both go into the restored text', () =>
  joined(async (page, title) => {
    const before = heading().value;
    title.click();
    await page.all();
    page.enter(`${before}B`);
    await page.all();
    page.key('z', CTRL_Z);
    await page.admin();
    page.enter(`${before}BC`);
    await page.admin();
    page.enter(`X${before}BC`);
    await page.admin();
    await page.all();
    expect(heading().value).toBe(`X${before}C`);
    expect(title.textContent).toBe(`X${before}C`);
  }));

test('undo, a key and undo again, all before the first answer, leave the restored text', () =>
  joined(async (page, title) => {
    const before = heading().value;
    title.click();
    await page.all();
    page.enter(`${before}B`);
    await page.all();
    page.key('z', CTRL_Z);
    page.enter(`${before}BC`);
    page.key('z', CTRL_Z);
    await page.all();
    expect(heading().value).toBe(before);
    expect(title.textContent).toBe(before);
    page.enter(`${before}D`);
    await page.all();
    expect(heading().value).toBe(`${before}D`);
  }));


test('a key typed fast after an acknowledged undo and a delayed redo keeps the redone text', () =>
  joined(async (page, title) => {
    await type(heading(), 'A');
    title.click();
    await page.all();
    page.enter('AB');
    await page.all();
    expect(heading().value).toBe('AB');

    page.key('z', CTRL_Z);
    await page.all();
    expect(heading().value).toBe('A');
    expect(title.textContent).toBe('A');

    page.key('z', { ...CTRL_Z, shiftKey: true });
    // The admin takes the redo, but its answer has not reached the page yet.
    await page.admin();
    expect(heading().value).toBe('AB');
    expect(title.textContent).toBe('A');

    page.enter('AC');
    await page.all();
    expect(heading().value).toBe('ABC');
    expect(title.textContent).toBe('ABC');
  }));

test('an undo in the admin is not overridden by a key the page sent just before it', () =>
  joined(async (page, title) => {
    const before = heading().value;
    title.click();
    await page.all();
    page.enter(`${before}B`);
    await page.all();
    page.enter(`${before}BC`);
    await click(historyButton('Undo'));
    await page.all();
    expect(heading().value).toBe(before);
    expect(title.textContent).toBe(before);
  }));

test("typing past a field's length limit is cut in the form and on the page, and cannot grow it", async () => {
  phone(false);
  const comparison = {
    ...section('sectionComparison', 'cmp'),
    rows: [{ label: 'A feature', cells: [{ value: 'text', text: 'x' }, { value: 'no' }] }],
  };
  const editor = await mount('visual', { ...entry, body: [comparison] });
  try {
    const page = await joinPage('<section data-sill-section="cmp" data-sill-type="sectionComparison"><span data-sill-field="rows.0.cells.0.text">x</span></section>');
    try {
      const marked = q('main [data-sill-field="rows.0.cells.0.text"]');
      marked.click();
      await page.all();
      page.enter('a'.repeat(125));
      await page.all();
      const field = q<HTMLInputElement>('.sec-host[data-key="cmp"] [data-field="rows.0.cells.0.text"]');
      expect([...field.value]).toHaveLength(120);
      expect([...(marked.textContent ?? '')]).toHaveLength(120);
      page.enter(`${'a'.repeat(120)}b`);
      await page.all();
      expect([...field.value]).toHaveLength(120);
      expect(field.value.endsWith('b')).toBe(false);
      await page.leave();
    } finally {
      page.stop();
    }
  } finally {
    await editor.unmount();
  }
});

test('several lines typed on the page save the same body as the same lines typed in the form', async () => {
  const field = () => q<HTMLTextAreaElement>('.sec-host[data-key="hero"] [data-field="subheading"]');
  phone(false);
  const form = await mount('form');
  await type(field(), 'a\n\nb\nc\n');
  const byForm = await save();
  await form.unmount();
  document.body.innerHTML = '';
  localStorage.clear();
  await joined(async (page) => {
    q('main [data-sill-field="subheading"]').click();
    await page.all();
    // What Chromium and WebKit leave after a, Enter, Enter, b, a paste of "\nc" and Enter.
    page.enter('a\n\nb<div>c</div><div><br></div>');
    page.key('Escape');
    await page.all();
    expect(field().value).toBe('a\n\nb\nc\n');
    expect(await save()).toEqual(byForm);
  });
});

const scheduled: Entry = { ...entry, author_id: 'u1', status: 'scheduled', publish_at: '2027-01-18T09:00:00Z' };
const withdrawn: Profile = { ...me, role: 'author', can_publish: false, ...withoutPublishing('author') };

// A control is off when it is read-only, or it or a fieldset around it is disabled.
const off = (sel: string) => q(sel).matches(':disabled, textarea[readonly]') || q(sel).closest('fieldset[disabled]') !== null;
const button = (name: string) =>
  [...document.querySelectorAll<HTMLElement>('button, [role="menuitem"]')].find((b) => (b.getAttribute('aria-label') ?? b.textContent ?? '').trim().startsWith(name));
const menuItem = (name: string) => [...document.querySelectorAll<HTMLElement>('[role="menuitem"]')].find((i) => i.textContent?.trim() === name);
const need = (name: string) => {
  const found = button(name);
  if (!found) throw new Error(`no button ${name}`);
  return found;
};
const pressSave = async () => {
  await act(async () => window.dispatchEvent(new KeyboardEvent('keydown', { key: 's', ctrlKey: true, bubbles: true })));
  await settle();
};
const openRevision = async () => {
  await click(need('History'));
  await click(q('.ed-rev'));
};
const WRITABLE = ['.ed-title', '#slug', '#seo-title-input', '#seo-description', '#seo-robots', '.ui-sw'];

test('a scheduled entry the user may not publish is read-only as a whole', async () => {
  phone(false);
  const page = await mount('visual', scheduled, withdrawn);
  try {
    for (const sel of WRITABLE) expect([sel, off(sel)]).toEqual([sel, true]);
    for (const name of ['Choose from media', 'Remove News', 'Add a tag', 'Add a category']) {
      const control = button(name);
      expect([name, !control || control.matches(':disabled') || control.closest('fieldset[disabled]') !== null]).toEqual([name, true]);
    }
    // The stored choice of the Visual view does not apply.
    expect(q('.ed').getAttribute('data-view')).toBeNull();
    expect(document.querySelector('.ed-view-btn')).toBeNull();
    expect(q('.ed .pt-editor').getAttribute('contenteditable')).toBe('false');
    expect(document.body.textContent?.split(SAVE_REFUSED).length).toBe(2);

    // The switch is no form control: a browser still clicks it inside a disabled
    // fieldset, which happy-dom does not show, so it has to be disabled itself.
    expect(q('.ui-sw').getAttribute('aria-disabled')).toBe('true');

    await pressSave();
    expect(saves).toEqual([]);

    await click(need('More actions'));
    expect(button('Save a revision')).toBeUndefined();
    for (const name of ['Preview', 'Comments', 'History']) {
      const item = menuItem(name);
      expect([name, item !== undefined && !item.matches(':disabled, [aria-disabled="true"]')]).toEqual([name, true]);
    }
    // Trashing takes the publish right, so the API would answer 403.
    expect(menuItem('Move to trash')).toBeUndefined();
    await act(async () => document.activeElement?.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true })));

    await openRevision();
    expect(document.querySelector('.revision-diff .diff')).not.toBeNull();
    expect(button('Restore this revision')).toBeUndefined();
  } finally {
    await page.unmount();
  }
});

// What each person finds on a published translation of their own with a working
// draft, whose source changed and which has no French version yet.
async function controlsFor(who: Profile): Promise<string[]> {
  phone(false);
  const answer = globalThis.fetch;
  globalThis.fetch = Object.assign(
    async (input: Parameters<typeof fetch>[0], init?: RequestInit) => {
      if (new URL(String(input), 'http://localhost').pathname.endsWith('/translations')) {
        return Response.json({ data: [
          { lang: 'de', name: 'German', entry_exists: true, entry_id: 'e0', title: 'Start' },
          { lang: 'en', name: 'English', entry_exists: true, entry_id: 'e1', title: 'Home', translation_status: 'done' },
          { lang: 'fr', name: 'French', entry_exists: false },
        ] });
      }
      return answer(input, init);
    },
    { preconnect: realFetch.preconnect },
  );
  const page = await mount('form', { ...entry, author_id: 'u1', status: 'published', has_draft: true, source_changed: true }, who);
  const found = ['Send for review', 'Publish', 'Comment'].filter((name) => [...document.querySelectorAll('button')].some((b) => b.textContent?.trim() === name));
  const openTab = async (name: string) => {
    const tab = [...document.querySelectorAll<HTMLElement>('[role="tab"]')].find((el) => el.textContent?.trim() === name);
    if (!tab) throw new Error(`no ${name} tab`);
    await click(tab);
  };
  try {
    await openTab('Comments');
    if (document.body.textContent?.includes('Select text in the body and press Comment.')) found.push('how to comment');
    await openTab('Language');
    found.push(...['Mark as up to date', 'Create French translation'].filter((name) => button(name)));
    await click(need('More actions'));
    if (button('Discard draft changes')) found.push('Discard draft changes');
    return found;
  } finally {
    await page.unmount();
  }
}
const withRole = (capabilities: string[]): Profile => ({
  ...me, role: 'desk', capabilities, edits_own_published: capabilities.includes('entries:edit_any'),
});

test('a role that may edit but not publish or create sends the entry for review', async () => {
  expect(await controlsFor(withRole(['entries:read', 'entries:edit_own', 'entries:edit_any']))).toEqual([
    'Send for review', 'Comment', 'how to comment', 'Mark as up to date', 'Discard draft changes',
  ]);
});

test('a role that may create entries can start a translation', async () => {
  expect(await controlsFor(withRole(['entries:read', 'entries:edit_own', 'entries:edit_any', 'entries:create']))).toContain('Create French translation');
});

test('a role that may only read the entry gets no control that the API refuses', async () => {
  expect(await controlsFor(withRole(['entries:read', 'entries:edit_own']))).toEqual([]);
});

test('the editor names what links to the entry before it goes to the trash', async () => {
  phone(false);
  const answer = globalThis.fetch;
  const statuses: string[] = [];
  globalThis.fetch = Object.assign(
    async (input: Parameters<typeof fetch>[0], init?: RequestInit) => {
      const url = new URL(String(input), 'http://localhost');
      if (url.pathname.endsWith('/entries/e1/references')) {
        const about = { kind: 'entry', id: 'e2', title: 'About us', lang: 'en', type: 'page', status: 'published' };
        return Response.json({ data: [about], total: 1, restricted_entries: 0, restricted_menus: 0, complete: true });
      }
      if (url.pathname.endsWith('/entries/e1/status')) {
        statuses.push(String(init?.body));
        return Response.json({ data: { ...entry, status: 'trash', version: 2 } });
      }
      return answer(input, init);
    },
    { preconnect: realFetch.preconnect },
  );
  const page = await mount('form', entry);
  try {
    expect(q('#entry-references').textContent).toContain('1 entry');
    await click(need('More actions'));
    await act(async () => menuItem('Move to trash')?.click());
    await settle();
    const dialog = q('[role="alertdialog"]');
    expect(dialog.textContent).toContain('1 entry links to it');
    expect(dialog.textContent).toContain('About us');
    expect(statuses).toEqual([]);
    await act(async () => [...dialog.querySelectorAll('button')].find((b) => b.textContent === 'Move to trash')?.click());
    await settle();
    expect(statuses).toEqual(['{"status":"trash"}']);
  } finally {
    await page.unmount();
  }
});

test('the translation status of a scheduled entry can be saved without the right to publish', async () => {
  phone(false);
  const answer = globalThis.fetch;
  const sent: Record<string, unknown>[] = [];
  globalThis.fetch = Object.assign(
    async (input: Parameters<typeof fetch>[0], init?: RequestInit) => {
      const path = new URL(String(input), 'http://localhost').pathname;
      if (init?.method === 'PUT' && path.endsWith('/entries/e1')) sent.push(JSON.parse(String(init.body)));
      if (path.endsWith('/translations')) {
        return Response.json({ data: [
          { lang: 'fr', name: 'French', entry_exists: true, entry_id: 'e0', title: 'Accueil' },
          { lang: 'en', name: 'English', entry_exists: true, entry_id: 'e1', title: 'Home', translation_status: 'done' },
        ] });
      }
      return answer(input, init);
    },
    { preconnect: realFetch.preconnect },
  );
  const page = await mount('form', scheduled, withdrawn);
  try {
    const tab = [...document.querySelectorAll<HTMLElement>('[role="tab"]')].find((el) => el.textContent?.trim() === 'Language');
    if (!tab) throw new Error('no Language tab');
    await click(tab);
    const field = [...document.querySelectorAll('.ui-field')].find((el) => el.querySelector('.ui-label')?.textContent === 'Translation status');
    const trigger = field?.querySelector('button');
    if (!trigger) throw new Error('no translation status');
    expect(trigger.matches(':disabled') || trigger.closest('fieldset[disabled]') !== null).toBe(false);
    await click(trigger);
    const choice = [...document.querySelectorAll<HTMLElement>('[role="option"]')].find((el) => el.textContent?.trim() === 'Needs review');
    if (!choice) throw new Error('no Needs review option');
    await click(choice);
    await pressSave();
    expect(sent).toHaveLength(1);
    expect(sent[0]).toMatchObject({ translation_status: 'needs_review', title: scheduled.title, body: scheduled.body, seo: scheduled.seo });
  } finally {
    await page.unmount();
  }
});

test('a publisher edits a scheduled entry as before', async () => {
  phone(false);
  const page = await mount('form', scheduled);
  try {
    for (const sel of WRITABLE) expect([sel, off(sel)]).toEqual([sel, false]);
    expect(off('[aria-label="Remove News"]')).toBe(false);
    expect(document.querySelector('.ed-view-btn')).not.toBeNull();
    expect(document.body.textContent).not.toContain(SAVE_REFUSED);

    await click(need('More actions'));
    expect(button('Save a revision')).toBeDefined();
    expect(menuItem('Move to trash')).toBeDefined();
    await act(async () => document.activeElement?.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true })));
    await openRevision();
    expect(button('Restore this revision')).toBeDefined();

    await pressSave();
    expect(saves).toHaveLength(1);
  } finally {
    await page.unmount();
  }
});

test('Restore in the editor asks before it replaces a title typed since signing in', async () => {
  phone(false);
  const base = formValues(entry);
  saveDraft(localStorage, me.id, entry.id, 'p1-1', { base, baseVersion: 1, values: { ...base, title: 'Kept title' } });
  const { host, unmount } = await mount();
  const button = (name: string) => {
    const found = [...host.querySelectorAll<HTMLButtonElement>('.ed-kept button')].find((b) => b.textContent === name);
    if (!found) throw new Error(`no ${name}`);
    return found;
  };
  await setTitle('Typed since');
  await click(button('Restore'));
  expect(q<HTMLInputElement>('.ed-title').value).toBe('Typed since');
  expect(document.activeElement).toBe(button('Restore, keep the newer Title'));
  await click(button('Restore and replace the newer'));
  expect(q<HTMLInputElement>('.ed-title').value).toBe('Kept title');
  await unmount();
});

test('unsaved text is kept while signed out, and goes on saving once the same user is back', async () => {
  phone(false);
  const { unmount } = await mount();
  await setTitle('Typed before');
  await act(async () => sessionState.end());
  expect(readDrafts(localStorage, me.id, entry.id)[0]?.draft.values.title).toBe('Typed before');
  await act(async () => new Promise((resolve) => setTimeout(resolve, 2200)));
  expect(saves).toHaveLength(0);
  await act(async () => sessionState.signedIn());
  expect(q<HTMLInputElement>('.ed-title').value).toBe('Typed before');
  expect(readDrafts(localStorage, me.id, entry.id)).toEqual([]);
  await act(async () => new Promise((resolve) => setTimeout(resolve, 2200)));
  expect(saves).toHaveLength(1);
  await unmount();
});

test('a save before the tab notices another user names this one, so it is refused and the text stays', async () => {
  phone(false);
  const { client, unmount } = await mount();
  await setTitle('Mine');
  // Another tab changed the session; the session answer is new here too, but the watcher has not run.
  signedInAs = 'u2';
  await act(async () => client.setQueryData(sessionQuery.queryKey, { ...me, id: 'u2' }));
  await pressSave();
  expect(typists).toEqual(['u1']);
  expect(saves).toHaveLength(0);
  expect(q<HTMLInputElement>('.ed-title').value).toBe('Mine');
  expect(document.body.textContent).toContain('This was typed as another user, so it was not saved.');
  await unmount();
});

test("another user signing in sends none of this user's text and leaves a copy only under their name", async () => {
  phone(false);
  const { unmount } = await mount();
  await setTitle('Mine');
  await act(async () => sessionState.userChanged(false));
  await unmount();
  await settle();
  expect(saves).toHaveLength(0);
  expect(readDrafts(localStorage, me.id, entry.id)[0]?.draft.values.title).toBe('Mine');
  expect(readDrafts(localStorage, 'u2', entry.id)).toEqual([]);
});

// A static site has no page that draws a draft, so its address must not be asked
// for one, also not while the editor doesn't know the site's mode.
const STATIC_PREVIEW = "A static site can't show drafts. Publish to see this entry online, or have the site switched to live.";
const UNKNOWN_PREVIEW = "The site's settings are not loaded yet, so the preview can't open. Try again in a moment.";
for (const { site, message, state, answerSite } of [
  { site: 'a static site', message: STATIC_PREVIEW, state: { effective_render_mode: 'static' as const }, answerSite: undefined },
  { site: 'a site whose settings are on their way', message: UNKNOWN_PREVIEW, state: null, answerSite: () => new Promise<Response>(() => {}) },
  { site: 'a site whose settings could not be read', message: UNKNOWN_PREVIEW, state: null, answerSite: async () => Response.json({ status: 403, detail: 'forbidden' }, { status: 403 }) },
]) {
  test(`${site} offers no preview of a draft and says why`, async () => {
    const asked: string[] = [];
    const answer = globalThis.fetch;
    globalThis.fetch = Object.assign(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = new URL(input instanceof Request ? input.url : String(input), 'http://localhost');
      if (/live-preview|preview-links/.test(url.pathname)) asked.push(url.pathname);
      if (answerSite && url.pathname.endsWith('/admin/site')) return answerSite();
      return answer(input, init);
    }, { preconnect: answer.preconnect });
    const opened = spyOn(window, 'open').mockReturnValue(null);
    const { unmount } = await mount('visual', entry, me, {}, true, state);
    try {
      expect(document.querySelector('.ed-view-btn')).toBeNull();
      expect(document.querySelector('.ed-top-live')).toBeNull();
      expect(document.querySelector('iframe')).toBeNull();
      expect(document.querySelector('.ed-title')).not.toBeNull();

      for (const button of ['.ed-top-preview', '.ed-phone-bar button']) {
        await act(async () => closeToasts());
        await settle();
        expect(document.body.textContent).not.toContain(message);
        await click(q(button));
        expect(document.body.textContent).toContain(message);
      }
      await press(q('.ed-more-btn'));
      const items = [...document.querySelectorAll('[role="menuitem"]')].map((item) => item.textContent ?? '');
      expect(items.length).toBeGreaterThan(0);
      expect(items.filter((item) => item.includes('Share preview'))).toEqual([]);
      expect(opened).not.toHaveBeenCalled();
      expect(asked).toEqual([]);
    } finally {
      opened.mockRestore();
      globalThis.fetch = answer;
      await unmount();
    }
  });
}

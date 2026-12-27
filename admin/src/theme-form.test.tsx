/// <reference types="bun" />
import './test-dom';
import { afterEach, expect, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from '@tanstack/react-router';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { sectionStylesQuery } from './editor/section-styles';
import { type SiteSettings, settingsQuery } from './settings';
import { ThemeForm } from './theme-form';
import type { Theme } from './themes';

const accent = { key: 'accent', type: 'color', label: 'Accent colour', description: 'Links and buttons.', default: '#0057b8' } as const;
const themes: Theme[] = [
  { key: 'starter', name: 'Starter', description: 'Plain.', options: [accent] },
  { key: 'business', name: 'Business', description: 'For a company.', options: [accent, { key: 'opening_hours', type: 'text', label: 'Opening hours', description: 'In the footer.', max_length: 300 }] },
  { key: 'plain', name: 'Plain', description: 'Nothing to set.', options: [] },
];

function settings(theme: SiteSettings['theme'], extra: Partial<SiteSettings> = {}): SiteSettings {
  return {
    theme,
    seo_templates: {},
    default_language: 'en',
    google_site_verification: '',
    bing_site_verification: '',
    timezone: 'UTC',
    site_url: 'https://example.org',
    maintenance_mode: false,
    robots_txt: '',
    scheduled_publishing: true,
    require_approval: false,
    writing_brief: '',
    comments: { enabled: false, types: [], blocked_words: [] },
    cache_lifetime_seconds: {},
    cache_lifetime_default_seconds: {},
    render_mode: null,
    effective_render_mode: 'live',
    language_fallback: { post: 'hide', page: 'hide' },
    agent_settings: {},
    ai_policy_default: { search: true, ai_input: true, ai_train: false },
    languages: { en: { site_name: 'Example', tagline: '', description: '', home_entry_id: null } },
    updated_at: '2026-12-26T10:00:00Z',
    ...extra,
  };
}

const realFetch = globalThis.fetch;
afterEach(() => {
  globalThis.fetch = realFetch;
});

type Sent = { path: string; body: { key?: string; options?: Record<string, string>; theme?: SiteSettings['theme']; updated_at?: string } };
const previewURL = 'https://site.example/preview/lp_x/site/';

async function mount(saved: SiteSettings, answer: (sent: Sent) => Response | Promise<Response> | undefined = () => undefined) {
  const sent: Sent[] = [];
  globalThis.fetch = Object.assign(
    async (input: RequestInfo | URL, init?: RequestInit) => {
      const path = new URL(String(input), 'https://admin.example').pathname.replace('/api/v1/admin', '');
      if (init?.method !== 'PUT') return Response.json({ data: { theme: 'business', server_theme: 'business', styles: {} } });
      const call: Sent = { path, body: JSON.parse(String(init.body)) };
      sent.push(call);
      return (
        (await answer(call)) ??
        (path === '/themes/preview'
          ? Response.json({ data: { token: 'lp_x', url: previewURL, expires_at: '2026-12-26T10:30:00Z' } })
          : Response.json({ data: { ...saved, theme: call.body.theme, updated_at: '2026-12-26T11:00:00Z' }, home_redirects: [] }))
      );
    },
    { preconnect: realFetch.preconnect },
  );
  const client = new QueryClient();
  client.setQueryData(settingsQuery.queryKey, saved);
  client.setQueryData(sectionStylesQuery.queryKey, { theme: 'business', server_theme: 'business', styles: {} });
  const root = createRootRoute();
  const page = createRoute({ getParentRoute: () => root, path: '/', component: () => <ThemeForm settings={saved} themes={themes} /> });
  const router = createRouter({ routeTree: root.addChildren([page]), history: createMemoryHistory({ initialEntries: ['/'] }) });
  const host = document.createElement('div');
  document.body.append(host);
  const mounted = createRoot(host);
  await act(async () => {
    mounted.render(
      <QueryClientProvider client={client}>
        <RouterProvider router={router} />
      </QueryClientProvider>,
    );
  });
  await act(async () => router.load());
  return { host, sent, previews: () => sent.filter((call) => call.path === '/themes/preview'), unmount: () => act(async () => mounted.unmount()) };
}

const wait = (ms: number) => act(async () => new Promise((resolve) => setTimeout(resolve, ms)));
const previewDelay = 560;
const button = (host: HTMLElement, text: string) => [...host.querySelectorAll('button')].find((b) => b.textContent?.includes(text));
const card = (host: HTMLElement, text: string) => [...host.querySelectorAll('label')].find((label) => label.textContent?.startsWith(text));
const choose = (host: HTMLElement, text: string) => act(async () => card(host, text)?.querySelector<HTMLElement>('[role="radio"]')?.click());
const colorField = (host: HTMLElement) => {
  const input = host.querySelector<HTMLInputElement>('.th-color input.ui-inp');
  if (!input) throw new Error('no accent field');
  return input;
};
const hoursField = (host: HTMLElement) => {
  const input = host.querySelector('textarea');
  if (!input) throw new Error('no opening hours field');
  return input;
};
async function type(input: HTMLInputElement | HTMLTextAreaElement, value: string) {
  await act(async () => {
    Object.getOwnPropertyDescriptor(Object.getPrototypeOf(input), 'value')?.set?.call(input, value);
    input.dispatchEvent(new Event('input', { bubbles: true }));
  });
}

test('while nothing is chosen the screen says that SITE_THEME decides, and which theme it gives', async () => {
  const { host, previews, unmount } = await mount(settings({ key: null, options: { business: { accent: '#9b1c1c' } } }));
  try {
    expect(card(host, 'Set on the server')?.querySelector('[role="radio"]')?.getAttribute('aria-checked')).toBe('true');
    expect(card(host, 'Set on the server')?.textContent).toContain('SITE_THEME setting of the server decides: Business.');
    expect(card(host, 'Business')?.textContent).toContain('In use');
    expect(host.textContent).toContain('Choose a theme to set its options.');
    expect(host.querySelector('.th-color')).toBeNull();
    await wait(previewDelay);
    // The site has Business without the stored options, so the preview does too.
    expect(previews().map((call) => call.body)).toEqual([{ key: 'business', options: {} }]);
  } finally {
    await unmount();
  }
});

test('choosing a theme previews it unsaved, and saving sends the choice and its changed options', async () => {
  const { host, sent, previews, unmount } = await mount(settings({ key: 'business', options: { business: { opening_hours: 'Mon' } } }));
  try {
    await choose(host, 'Starter');
    expect(host.textContent).toContain('Starter options');
    expect(host.textContent).not.toContain('Opening hours');
    await type(colorField(host), '#9b1c1c');
    await wait(previewDelay);
    expect(previews().at(-1)?.body).toEqual({ key: 'starter', options: { accent: '#9b1c1c' } });
    const frame = host.querySelector('iframe');
    expect(frame?.getAttribute('src')).toBe(previewURL);
    expect(frame?.getAttribute('sandbox')).toBe('allow-scripts allow-same-origin allow-forms allow-popups');
    expect(frame?.getAttribute('referrerpolicy')).toBe('no-referrer');
    expect(sent.some((call) => call.path === '/settings')).toBe(false);
    expect(host.textContent).toContain('Visitors still see the saved theme.');

    await act(async () => button(host, 'Save theme')?.click());
    await wait(10);
    const save = sent.find((call) => call.path === '/settings');
    expect(save?.body.theme).toEqual({ key: 'starter', options: { starter: { accent: '#9b1c1c' } } });
    expect(save?.body.updated_at).toBe('2026-12-26T10:00:00Z');
    expect(card(host, 'Starter')?.textContent).toContain('In use');
    expect(card(host, 'Business')?.textContent).not.toContain('In use');
  } finally {
    await unmount();
  }
});

const storedAs = (saved: SiteSettings, theme: SiteSettings['theme']) => Response.json({ data: { ...saved, theme, updated_at: '2026-12-26T11:00:00Z' }, home_redirects: [] });
const saves = (sent: Sent[]) => sent.filter((call) => call.path === '/settings').map((call) => call.body.theme);

test('what is typed while a save runs stays in its field and is still to be saved', async () => {
  const saved = settings({ key: 'business', options: {} });
  let respond: (response: Response) => void = () => {};
  const { host, sent, unmount } = await mount(saved, (call) =>
    call.path === '/settings' && saves(sent).length === 1 ? new Promise<Response>((resolve) => (respond = resolve)) : undefined,
  );
  try {
    await type(colorField(host), '#9B1C1C');
    await type(hoursField(host), 'Mon');
    await act(async () => button(host, 'Save theme')?.click());
    await wait(10);
    await type(hoursField(host), 'Mon to Fri');
    await act(async () => respond(storedAs(saved, { key: 'business', options: { business: { accent: '#9b1c1c', opening_hours: 'Mon' } } })));
    await wait(10);
    expect(hoursField(host).value).toBe('Mon to Fri');
    expect(colorField(host).value).toBe('#9b1c1c');
    expect(host.textContent).toContain('Unsaved changes.');

    await act(async () => button(host, 'Save theme')?.click());
    await wait(10);
    expect(saves(sent)).toEqual([
      { key: 'business', options: { business: { accent: '#9B1C1C', opening_hours: 'Mon' } } },
      { key: 'business', options: { business: { accent: '#9b1c1c', opening_hours: 'Mon to Fri' } } },
    ]);
    expect(host.textContent).not.toContain('Unsaved changes.');
  } finally {
    await unmount();
  }
});

test('a wrong value in a theme that is not on screen stops neither the preview nor the save, and is not lost', async () => {
  const { host, sent, previews, unmount } = await mount(settings({ key: 'business', options: {} }));
  try {
    await type(colorField(host), 'red');
    await choose(host, 'Starter');
    expect(host.querySelector('.ui-error')).toBeNull();
    await wait(previewDelay);
    expect(previews().at(-1)?.body).toEqual({ key: 'starter', options: { accent: '' } });
    await act(async () => button(host, 'Save theme')?.click());
    await wait(10);
    expect(saves(sent)).toEqual([{ key: 'starter', options: {} }]);
    expect(card(host, 'Starter')?.textContent).toContain('In use');
    expect(host.textContent).toContain('The new options of Business were not saved, because one of them was not valid.');

    await choose(host, 'Business');
    await wait(10);
    expect(colorField(host).value).toBe('red');
    expect(host.querySelector('.ui-error')?.textContent).toContain('Use a hex colour');

    await type(colorField(host), '');
    await choose(host, 'Starter');
    await type(colorField(host), '#9b1c1c');
    expect(host.textContent).toContain('Unsaved changes.');
    expect(host.textContent).not.toContain('were not saved');
  } finally {
    await unmount();
  }
});

test('a colour only the server refuses in a theme that is not on screen does not stop the save either', async () => {
  const message = '#ffdd00 is hard to read as text on the theme’s background.';
  const { host, sent, unmount } = await mount(settings({ key: 'business', options: {} }), (call) =>
    (call.path === '/themes/preview' ? call.body.options?.accent : call.body.theme?.options.business?.accent) === '#ffdd00'
      ? Response.json({ detail: message, errors: [{ field: 'theme.options.business.accent', message }] }, { status: 422 })
      : undefined,
  );
  try {
    await type(colorField(host), '#ffdd00');
    await wait(previewDelay);
    expect(host.querySelector('.ui-error')?.textContent).toContain(message);
    await choose(host, 'Starter');
    // The refusal was about the field of Business.
    expect(host.querySelector('.ui-error')).toBeNull();
    await type(colorField(host), '#9b1c1c');
    await act(async () => button(host, 'Save theme')?.click());
    await wait(10);
    expect(saves(sent).at(-1)).toEqual({ key: 'starter', options: { starter: { accent: '#9b1c1c' } } });
    expect(card(host, 'Starter')?.textContent).toContain('In use');
    expect(host.textContent).toContain('The new options of Business were not saved');
  } finally {
    await unmount();
  }
});

test('a colour the server refuses shows its reason on the field and keeps the last preview', async () => {
  const message = '#ffdd00 is hard to read as text on the theme’s background.';
  const { host, unmount } = await mount(settings({ key: 'starter', options: {} }), (call) =>
    call.path === '/themes/preview' && call.body.options?.accent === '#ffdd00'
      ? Response.json({ detail: message, errors: [{ field: 'theme.options.starter.accent', message }] }, { status: 422 })
      : undefined,
  );
  try {
    await wait(previewDelay);
    expect(host.querySelector('iframe')).not.toBeNull();
    await type(colorField(host), '#ffdd00');
    await wait(previewDelay);
    expect(host.querySelector('.ui-error')?.textContent).toContain(message);
    expect(host.querySelector('iframe')).not.toBeNull();
    await type(colorField(host), '#0057b8');
    await wait(previewDelay);
    expect(host.querySelector('.ui-error')).toBeNull();
  } finally {
    await unmount();
  }
});

test('a late answer about one theme says nothing about the theme chosen since', async () => {
  const message = 'This colour is hard to read.';
  let answerLate = (_: Response) => {};
  const { host, unmount } = await mount(settings({ key: 'business', options: {} }), (call) =>
    call.path === '/themes/preview' && call.body.options?.accent === '#ffdd00' ? new Promise((resolve) => (answerLate = resolve)) : undefined,
  );
  try {
    await wait(previewDelay);
    await type(colorField(host), '#ffdd00');
    await wait(previewDelay);
    await choose(host, 'Starter');
    await act(async () => answerLate(Response.json({ detail: message, errors: [{ field: 'theme.options.business.accent', message }] }, { status: 422 })));
    await wait(10);
    expect(host.textContent).not.toContain(message);
    await wait(previewDelay);
    expect(host.textContent).not.toContain(message);
  } finally {
    await unmount();
  }
});

test('a late refusal of a colour says nothing about the colour typed since', async () => {
  const message = 'This colour is hard to read.';
  let refuse = () => {};
  const { host, unmount } = await mount(settings({ key: 'business', options: {} }), (call) =>
    call.path === '/themes/preview' && call.body.options?.accent === '#ffdd00'
      ? new Promise((resolve) => {
          refuse = () => resolve(Response.json({ detail: message, errors: [{ field: 'theme.options.business.accent', message }] }, { status: 422 }));
        })
      : undefined,
  );
  try {
    await type(colorField(host), '#ffdd00');
    await wait(previewDelay);
    await type(colorField(host), '#0057b8');
    await act(async () => refuse());
    await wait(10);
    expect(host.textContent).not.toContain(message);
  } finally {
    await unmount();
  }
});

test('a late failure of a preview says nothing once another theme is chosen', async () => {
  const failed = 'The preview could not be drawn';
  let fail = () => {};
  const { host, unmount } = await mount(settings({ key: 'business', options: {} }), (call) =>
    call.path === '/themes/preview' && call.body.options?.accent === '#0a5c36'
      ? new Promise((resolve) => {
          fail = () => resolve(Response.json({ detail: 'the preview is busy; try again shortly' }, { status: 503 }));
        })
      : undefined,
  );
  try {
    await type(colorField(host), '#0a5c36');
    await wait(previewDelay);
    await choose(host, 'Starter');
    // Nothing is sent for a colour that is not one, so no newer answer follows.
    await type(colorField(host), 'red');
    await act(async () => fail());
    await wait(previewDelay);
    expect(host.textContent).not.toContain(failed);
    await choose(host, 'Business');
    await wait(previewDelay);
    await act(async () => fail());
    await wait(10);
    expect(host.textContent).toContain(failed);
  } finally {
    await unmount();
  }
});

test('a late refusal of a save says nothing about the colour typed since', async () => {
  const message = 'This colour is hard to read.';
  let refuse = () => {};
  const { host, unmount } = await mount(settings({ key: 'business', options: {} }), (call) =>
    call.path === '/themes/preview'
      ? undefined
      : new Promise((resolve) => {
          refuse = () => resolve(Response.json({ detail: message, errors: [{ field: 'theme.options.business.accent', message }] }, { status: 422 }));
        }),
  );
  try {
    await type(colorField(host), '#ffdd00');
    await act(async () => button(host, 'Save')?.click());
    await wait(10);
    await type(colorField(host), '#0a5c36');
    await act(async () => refuse());
    await wait(10);
    expect(host.textContent).not.toContain(message);
    await act(async () => button(host, 'Save')?.click());
    await wait(10);
    await act(async () => refuse());
    await wait(10);
    expect(host.textContent).toContain(message);
  } finally {
    await unmount();
  }
});

test('a late preview of one theme is not drawn once another is chosen', async () => {
  const late: Array<() => void> = [];
  const { host, unmount } = await mount(settings({ key: 'business', options: {} }), (call) =>
    call.path === '/themes/preview' && call.body.options?.accent === '#0a5c36'
      ? new Promise((resolve) => late.push(() => resolve(Response.json({ data: { token: 'lp_x', url: previewURL, expires_at: '2026-12-26T10:30:00Z' } }))))
      : undefined,
  );
  try {
    await wait(previewDelay);
    const frame = host.querySelector('iframe');
    expect(frame?.title).toBe('Your site in the theme Business');
    await type(colorField(host), '#0a5c36');
    await wait(previewDelay);
    await choose(host, 'Starter');
    // Nothing is sent for a colour that is not one, so no newer answer follows.
    await type(colorField(host), 'red');
    await act(async () => late.forEach((answer) => answer()));
    await wait(previewDelay);
    expect(late).toHaveLength(1);
    expect(host.querySelector('iframe') === frame).toBe(true);
    expect(frame?.title).toBe('Your site in the theme Business');
  } finally {
    await unmount();
  }
});

test('a chosen theme that left the code is named, with the theme visitors see instead', async () => {
  const { host, previews, unmount } = await mount(settings({ key: 'gone', options: { starter: { accent: '#0057b8' } } }));
  try {
    expect(host.querySelector('[role="alert"]')?.textContent).toContain('“gone” is not in this version of the site, so visitors see Starter.');
    expect(card(host, 'Starter')?.textContent).toContain('In use');
    await wait(previewDelay);
    expect(previews().at(-1)?.body).toEqual({ key: 'starter', options: { accent: '#0057b8' } });
  } finally {
    await unmount();
  }
});

test('a static site says that it has no preview and asks for none', async () => {
  const { host, previews, unmount } = await mount(settings({ key: 'plain', options: {} }, { effective_render_mode: 'static' }));
  try {
    await wait(previewDelay);
    expect(host.textContent).toContain('This theme has no options.');
    expect(host.textContent).toContain('static build, which has no previews');
    expect(previews()).toEqual([]);
  } finally {
    await unmount();
  }
});

import { expect, test } from 'bun:test';
import { ApiError } from './api';
import type { SiteSettings } from './settings';
import { optionErrors, sendThemePreview, SERVER_CHOICE, siteTheme, type Theme, themeFormSchema, themeFormValues, themeInput } from './themes';

const accent = { key: 'accent', type: 'color', label: 'Accent colour', description: '', default: '#0057b8' } as const;
const logo = { key: 'logo', type: 'image', label: 'Logo', description: '' } as const;
const hours = { key: 'opening_hours', type: 'text', label: 'Opening hours', description: '', max_length: 10 } as const;
const themes: Theme[] = [
  { key: 'starter', name: 'Starter', description: '', options: [accent, logo] },
  { key: 'business', name: 'Business', description: '', options: [accent, logo, hours] },
];

function settings(theme: SiteSettings['theme']): SiteSettings {
  return {
    theme,
    seo_templates: {},
    default_language: 'en',
    google_site_verification: 'token',
    bing_site_verification: '',
    timezone: 'Europe/Berlin',
    site_url: '',
    maintenance_mode: false,
    robots_txt: '',
    scheduled_publishing: true,
    require_approval: false,
    writing_brief: '',
    cache_lifetime_seconds: {},
    cache_lifetime_default_seconds: {},
    render_mode: null,
    effective_render_mode: 'live',
    language_fallback: { post: 'hide', page: 'hide' },
    agent_settings: {},
    ai_policy_default: { search: true, ai_input: true, ai_train: false },
    languages: {},
    updated_at: '2026-12-26T10:00:00Z',
  };
}

test('the form holds every theme, so options of a theme that is not chosen are kept', () => {
  const saved = settings({ key: 'starter', options: { business: { accent: '#9b1c1c', opening_hours: 'Mon' } } });
  const values = themeFormValues(themes, saved.theme);
  expect(values).toEqual({
    key: 'starter',
    options: { starter: { accent: '', logo: '' }, business: { accent: '#9b1c1c', logo: '', opening_hours: 'Mon' } },
  });
  // Switching sends the choice and no options: the server keeps them all.
  expect(themeInput(saved, themes, { ...values, key: 'business' }).theme).toEqual({ key: 'business', options: {} });
  expect(themeInput(saved, themes, { ...values, key: SERVER_CHOICE }).theme).toEqual({ key: null, options: {} });
  // A changed theme goes with all of its values, since they replace what is stored.
  values.options.business = { accent: '', logo: 'id', opening_hours: 'Mon' };
  expect(themeInput(saved, themes, values).theme).toEqual({ key: 'starter', options: { business: { accent: '', logo: 'id', opening_hours: 'Mon' } } });
});

test('a theme save sends the other settings as they are', () => {
  const languages = {
    en: { site_name: 'Example', tagline: 'Tag', description: 'About us', home_entry_id: '01a2afe5-0000-7000-8000-000000000001' },
    de: { site_name: 'Beispiel', tagline: '', description: '', home_entry_id: null },
  };
  const saved: SiteSettings = { ...settings({ key: null, options: {} }), languages, render_mode: 'static', robots_txt: 'User-agent: *', cache_lifetime_seconds: { home: 60 }, seo_templates: { title: '{title}' } };
  const { theme, ...rest } = themeInput(saved, themes, themeFormValues(themes, saved.theme));
  expect(theme).toEqual({ key: null, options: {} });
  expect(rest).toMatchObject({
    updated_at: '2026-12-26T10:00:00Z',
    google_site_verification: 'token',
    timezone: 'Europe/Berlin',
    scheduled_publishing: true,
    robots_txt: 'User-agent: *',
    render_mode: 'static',
    language_fallback: { post: 'hide', page: 'hide' },
    cache_lifetime_seconds: { home: 60 },
    seo_templates: { title: '{title}' },
    languages,
  });
});

test('siteTheme follows the choice, then SITE_THEME, and falls back to starter for a theme that left the code', () => {
  const [starter, business] = themes;
  expect(siteTheme(themes, 'business', 'starter')).toEqual({ theme: business, missing: false });
  expect(siteTheme(themes, SERVER_CHOICE, 'business')).toEqual({ theme: business, missing: false });
  expect(siteTheme(themes, SERVER_CHOICE, undefined)).toEqual({ theme: undefined, missing: false });
  expect(siteTheme(themes, 'gone', 'business')).toEqual({ theme: starter, missing: true });
});

test('the schema takes what the server takes and names what it would refuse', () => {
  const schema = themeFormSchema(themes);
  const values = themeFormValues(themes, { key: 'business', options: {} });
  const messages = (options: Record<string, string>) =>
    schema.safeParse({ ...values, options: { ...values.options, business: { ...values.options.business, ...options } } }).error?.issues.map((issue) => [issue.path.join('.'), issue.message]) ?? [];
  expect(messages({})).toEqual([]);
  expect(messages({ accent: ' #0057B8 ', opening_hours: 'ממש פתוח ' })).toEqual([]);
  expect(messages({ accent: 'red' })).toEqual([['options.business.accent', 'Use a hex colour such as #0057b8.']]);
  expect(messages({ opening_hours: 'x'.repeat(11) })).toEqual([['options.business.opening_hours', 'Use at most 10 characters.']]);
});

test('only the options on screen can fail the form', () => {
  const schema = themeFormSchema(themes);
  const values = themeFormValues(themes, { key: null, options: { business: { accent: 'red' } } });
  const valid = (key: string) => schema.safeParse({ ...values, key }).success;
  expect(valid('business')).toBe(false);
  expect(valid('starter')).toBe(true);
  expect(valid(SERVER_CHOICE)).toBe(true);
  // A theme that left the code shows the options of starter.
  expect(schema.safeParse({ key: 'gone', options: { ...values.options, starter: { accent: 'red', logo: '' } } }).success).toBe(false);
});

test('optionErrors keeps the messages of one theme', () => {
  const error = new ApiError(422, 'invalid', undefined, [
    { field: 'theme.options.business.accent', message: 'too light' },
    { field: 'theme.options.starter.accent', message: 'other theme' },
    { field: 'theme.key', message: 'no such theme' },
  ]);
  expect(optionErrors(error, 'business')).toEqual({ accent: 'too light' });
  expect(optionErrors(new Error('offline'), 'business')).toEqual({});
});

test('a preview is sent with its revision and saves nothing', async () => {
  const calls: { url: string; init: RequestInit | undefined }[] = [];
  const fetcher = async (url: RequestInfo | URL, init?: RequestInit) => {
    calls.push({ url: String(url), init });
    return Response.json({ data: { token: 'lp_x', url: 'https://example.org/preview/lp_x/site/', expires_at: '2026-12-26T10:30:00Z' } });
  };
  const sent = await sendThemePreview({ key: 'business', options: { accent: '#0057b8' } }, 7, fetcher);
  expect(sent.url).toBe('https://example.org/preview/lp_x/site/');
  expect(calls).toHaveLength(1);
  expect(calls[0]?.url).toEndWith('/themes/preview');
  expect(calls[0]?.init?.method).toBe('PUT');
  expect(new Headers(calls[0]?.init?.headers).get('X-Live-Preview-Revision')).toBe('7');
});

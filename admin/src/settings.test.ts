/// <reference types="bun" />
import { describe, expect, test } from 'bun:test';
import { createFormControl, type UseFormSetError } from 'react-hook-form';
import { ApiError } from './api';
import { applyServerErrors } from './form-errors';
import { cacheKinds, lifetimeHelp, SettingsFormSchema, type SettingsFormValues, type SiteSettings, settingsFormValues, settingsChanged, settingsInput, settingsSavedMessage, settingsServerFields } from './settings';

function settings(extra: Partial<SiteSettings> = {}): SiteSettings {
  return {
    seo_templates: {},
    default_language: 'en',
    google_site_verification: '',
    bing_site_verification: '',
    timezone: 'UTC',
    theme: { key: null, options: {} },
    site_url: '',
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
    agent_settings: { ai_policy: {}, ai_crawlers: {}, surfaces: {}, json_ld: {} },
    ai_policy_default: { search: true, ai_input: true, ai_train: false },
    languages: {},
    ...extra,
  };
}

describe('settingsFormValues', () => {
  test('opens active languages with empty values and keeps stored inactive languages', () => {
    const form = settingsFormValues(
      settings({
        render_mode: 'static',
        languages: {
          en: { site_name: 'English site', tagline: 'News', description: 'English description', home_entry_id: null },
          fr: { site_name: 'Site français', tagline: '', description: '', home_entry_id: '11111111-1111-1111-1111-111111111111' },
        },
      }),
      ['en', 'ar'],
    );

    expect(form.languages.en?.site_name).toBe('English site');
    expect(form.languages.ar).toEqual({ site_name: '', tagline: '', description: '', home_entry_id: '' });
    expect(form.languages.fr?.site_name).toBe('Site français');
    expect(form.languages.fr?.home_entry_id).toBe('11111111-1111-1111-1111-111111111111');
    expect(form.render_mode).toBe('static');
  });

  test('keeps inactive language values in a submit when only active languages are rendered', async () => {
    const form = settingsFormValues(
      settings({
        languages: {
          en: { site_name: 'English site', tagline: '', description: '', home_entry_id: null },
          fr: { site_name: 'Site français', tagline: 'Archives', description: '', home_entry_id: null },
        },
      }),
      ['en'],
    );
    const formControl = createFormControl<SettingsFormValues>({ defaultValues: form });
    formControl.register('languages.en.site_name');
    let submitted: SettingsFormValues | undefined;
    await formControl.handleSubmit((values) => {
      submitted = values;
    })();
    if (!submitted) throw new Error('the form did not submit');

    expect(settingsInput(submitted, undefined).languages?.fr).toEqual({
      site_name: 'Site français',
      tagline: 'Archives',
      description: '',
      home_entry_id: null,
    });
  });

  test('fills missing SEO template values without inventing text', () => {
    const form = settingsFormValues(settings({ seo_templates: { post: { title: '%title% | %site%' } } }), []);
    expect(form.seo_templates.post).toEqual({ title: '%title% | %site%', description: '', noindex: false });
    expect(form.seo_templates.page).toEqual({ title: '', description: '', noindex: false });
  });
});

describe('settingsInput', () => {
  test('sends the whole replace body with the read updated_at', () => {
    const form = settingsFormValues(
      settings({
        site_url: 'https://example.org',
        google_site_verification: 'google-token-1234567890',
        bing_site_verification: '0123456789abcdef0123456789ABCDEF',
        timezone: 'Europe/Berlin',
        robots_txt: 'User-agent: *\nDisallow:',
        scheduled_publishing: false,
        require_approval: true,
        writing_brief: 'Say we.\nNo jargon.',
        cache_lifetime_seconds: { entries: 7200, feeds: 0 },
        maintenance_mode: true,
        render_mode: 'live',
        language_fallback: { post: 'default', page: 'hide' },
        languages: { en: { site_name: 'Example', tagline: 'Tag', description: 'Desc', home_entry_id: null } },
        seo_templates: { title: '%title%', description: '%description%', post: { noindex: true } },
      }),
      ['en'],
    );
    const input = settingsInput(form, '2026-01-02T03:04:05Z');

    expect(input).toEqual({
      updated_at: '2026-01-02T03:04:05Z',
      default_share_image_id: null,
      site_icon_id: null,
      google_site_verification: 'google-token-1234567890',
      bing_site_verification: '0123456789abcdef0123456789ABCDEF',
      timezone: 'Europe/Berlin',
      site_url: 'https://example.org',
      maintenance_mode: true,
      robots_txt: 'User-agent: *\nDisallow:',
      scheduled_publishing: false,
      require_approval: true,
      writing_brief: 'Say we.\nNo jargon.',
      comments: { enabled: false, types: [], blocked_words: [] },
      cache_lifetime_seconds: {
        home: null, entries: 7200, archives: null, search: null, feeds: 0, sitemaps: null, public_api: null, robots: null, redirects: null,
      },
      render_mode: 'live',
      language_fallback: { post: 'default', page: 'hide' },
      languages: { en: { site_name: 'Example', tagline: 'Tag', description: 'Desc', home_entry_id: null } },
      seo_templates: {
        title: '%title%',
        description: '%description%',
        category: { title: '', description: '', noindex: false },
        tag: { title: '', description: '', noindex: false },
        post: { title: '', description: '', noindex: true },
        page: { title: '', description: '', noindex: false },
      },
    });
  });

  test('maps the follow-server render choice and empty ids to null', () => {
    const form = settingsFormValues(settings(), []);
    const input = settingsInput(form, undefined);
    expect(input.updated_at).toBe('0001-01-01T00:00:00Z');
    expect(input.render_mode).toBeNull();
    expect(input.default_share_image_id).toBeNull();
    expect(input.site_icon_id).toBeNull();
  });
});

test('a server error for a language home page lands on that language field', () => {
  const calls: string[] = [];
  const setError: UseFormSetError<SettingsFormValues> = (name) => {
    calls.push(name);
  };
  const err = new ApiError(422, 'Fix the highlighted fields.', 'languages.fr.home_entry_id', [
    { field: 'languages.fr.home_entry_id', message: 'home_entry_id must be an entry in the same language' },
  ]);
  const placed = applyServerErrors(err, setError, settingsServerFields(['en', 'fr']));
  expect(placed).toBe(true);
  expect(calls).toEqual(['languages.fr.home_entry_id']);
});

test('a save names each redirect that hides a chosen homepage once', () => {
  expect(settingsSavedMessage([])).toBe('Settings saved.');
  expect(settingsSavedMessage([{ lang: 'de', source_path: '/*' }, { lang: 'en', source_path: '/*' }])).toBe(
    'Settings saved. Visitors don’t see the homepage you chose, because the redirect from /* comes first. Change or delete it under Redirects.',
  );
  expect(settingsSavedMessage([{ lang: 'de', source_path: '/de/' }, { lang: 'en', source_path: '/' }])).toContain('the redirects from /de/, / come first');
});

test('only a save against older settings asks for a reload, not one the busy server refused', () => {
  expect(settingsChanged(new ApiError(409, 'changed', undefined, [], { code: 'conflict' }))).toBe(true);
  expect(settingsChanged(new ApiError(409, 'busy', undefined, [], { code: 'busy' }))).toBe(false);
  expect(settingsChanged(new ApiError(422, 'invalid'))).toBe(false);
});

test('the writing brief takes 2,000 characters, counted as the server counts them', () => {
  const form = settingsFormValues(settings(), []);
  expect(SettingsFormSchema.safeParse({ ...form, writing_brief: `${'🍞'.repeat(2000)}\n` }).success).toBe(true);
  expect(SettingsFormSchema.safeParse({ ...form, writing_brief: 'a'.repeat(2001) }).success).toBe(false);
});

test('a cache lifetime takes 0 to 86400 whole seconds, or nothing for the default', () => {
  const form = settingsFormValues(settings(), []);
  const accepts = (entries: string) =>
    SettingsFormSchema.safeParse({ ...form, cache_lifetime_seconds: { ...form.cache_lifetime_seconds, entries } }).success;
  for (const typed of ['', ' ', '0', '90', ' 86400 ']) expect(accepts(typed)).toBe(true);
  for (const typed of ['86401', '-1', '1.5', '1e3', 'one hour']) expect(accepts(typed)).toBe(false);
  const spaced = { ...form, cache_lifetime_seconds: { ...form.cache_lifetime_seconds, entries: ' 60 ', feeds: ' ' } };
  expect(settingsInput(spaced, undefined).cache_lifetime_seconds).toMatchObject({ entries: 60, feeds: null });
});

test('the help under a cache lifetime says the seconds in words', () => {
  expect(lifetimeHelp('Feeds.', '', 300)).toBe('Feeds. Default: 5 minutes.');
  expect(lifetimeHelp('Feeds.', '3600', 300)).toBe('Feeds. Now 1 hour. Default: 5 minutes.');
  expect(lifetimeHelp('Feeds.', '90', 300)).toBe('Feeds. Now 90 seconds. Default: 5 minutes.');
  expect(lifetimeHelp('Feeds.', '0', 300)).toBe('Feeds. Rendered for every request. Default: 5 minutes.');
  expect(lifetimeHelp('Feeds.', 'soon', 300)).toBe('Feeds. Default: 5 minutes.');
});

test('a server error for a cache lifetime lands on its field', () => {
  const fields = settingsServerFields([]);
  for (const { kind } of cacheKinds) expect(fields).toContain(`cache_lifetime_seconds.${kind}`);
});

test('comments open as lines and save as one trimmed word per line', () => {
  const form = settingsFormValues(settings({ comments: { enabled: true, types: ['post'], blocked_words: ['spam', 'scam'] } }), []);
  expect(form.comments).toEqual({ enabled: true, types: ['post'], blocked_words: 'spam\nscam' });
  form.comments.blocked_words = '  spam\n\nscam  \n';
  expect(settingsInput(form, undefined).comments).toEqual({ enabled: true, types: ['post'], blocked_words: ['spam', 'scam'] });
  expect(SettingsFormSchema.safeParse({ ...form, comments: { ...form.comments, blocked_words: `${'a'.repeat(80)}\n` } }).success).toBe(true);
  expect(SettingsFormSchema.safeParse({ ...form, comments: { ...form.comments, blocked_words: `${'a'.repeat(81)}\n` } }).success).toBe(false);
});

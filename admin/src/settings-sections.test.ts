import { expect, test } from 'bun:test';
import { createFormControl } from 'react-hook-form';
import { type SettingsFormValues, settingsFormValues, settingsInput } from './settings';
import { settingDestination, settingSection } from './settings-sections';

test('search and server field errors target the section that owns the setting', () => {
  expect(settingDestination('timezone')).toBe('/settings');
  expect(settingDestination('default_language')).toBe('/settings/languages');
  expect(settingDestination('theme')).toBe('/settings/theme');
  expect(settingDestination('robots_txt')).toBe('/settings/seo');
  expect(settingDestination('site_icon_id')).toBe('/settings/seo');
  expect(settingDestination('seo_templates.post.title')).toBe('/settings/seo');
  expect(settingDestination('require_approval')).toBe('/settings/editorial');
  expect(settingDestination('writing_brief')).toBe('/settings/editorial');
  expect(settingDestination('comments.enabled')).toBe('/settings/editorial');
  expect(settingDestination('comments.types')).toBe('/settings/editorial');
  expect(settingDestination('comments.blocked_words')).toBe('/settings/editorial');
  expect(settingDestination('scheduled_publishing')).toBe('/settings/publishing');
  expect(settingDestination('cache_lifetime_seconds.entries')).toBe('/settings/cache');
  expect(settingSection('languages.ar.description')).toBe('seo');
  expect(settingSection('languages.ar.site_name')).toBe('general');
  expect(settingSection('languages.ar.home_entry_id')).toBe('general');
  expect(settingSection('language_fallback.post')).toBe('publishing');
});

test('a section-only form retains other sections and inactive language values in the replacement payload', async () => {
  const defaults = settingsFormValues({
    default_language: 'en', site_url: 'https://example.org', timezone: 'Europe/Berlin', theme: { key: null, options: {} },
    maintenance_mode: false, scheduled_publishing: false, require_approval: true, writing_brief: 'Say we.',
    comments: { enabled: false, types: [], blocked_words: [] },
    cache_lifetime_seconds: { entries: 7200, feeds: 0 }, cache_lifetime_default_seconds: { entries: 3600 },
    render_mode: null, effective_render_mode: 'live', robots_txt: 'User-agent: *\nDisallow: /private',
    google_site_verification: '', bing_site_verification: '',
    language_fallback: { post: 'default', page: 'hide' },
    agent_settings: { ai_policy: {}, ai_crawlers: {}, surfaces: {}, json_ld: {} },
    ai_policy_default: { search: true, ai_input: true, ai_train: false },
    languages: {
      en: { site_name: 'Example', tagline: 'News', description: 'English summary', home_entry_id: null },
      fr: { site_name: 'Archives', tagline: '', description: 'Résumé', home_entry_id: null },
    },
    seo_templates: { post: { title: '%title% | %site%', noindex: true } },
  }, ['en']);
  const form = createFormControl<SettingsFormValues>({ defaultValues: defaults });
  form.register('robots_txt');
  form.setValue('robots_txt', 'User-agent: *\nDisallow: /preview');
  let saved: SettingsFormValues | undefined;
  await form.handleSubmit((values) => { saved = values; })();
  if (!saved) throw new Error('No settings were submitted');
  const payload = settingsInput(saved, '2026-12-15T10:00:00Z');
  expect(payload.robots_txt).toBe('User-agent: *\nDisallow: /preview');
  expect(payload.timezone).toBe('Europe/Berlin');
  expect(payload.require_approval).toBe(true);
  expect(payload.writing_brief).toBe('Say we.');
  expect(payload.comments).toEqual({ enabled: false, types: [], blocked_words: [] });
  expect(payload.scheduled_publishing).toBe(false);
  expect(payload.cache_lifetime_seconds).toMatchObject({ entries: 7200, feeds: 0, home: null });
  expect(payload.languages?.fr?.description).toBe('Résumé');
  expect(payload.seo_templates?.post?.noindex).toBe(true);
  expect(payload.updated_at).toBe('2026-12-15T10:00:00Z');
});

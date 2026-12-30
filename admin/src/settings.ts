import { queryOptions } from '@tanstack/react-query';
import type { Path } from 'react-hook-form';
import { z } from 'zod';
import type { components } from '../../web/src/lib/api/admin-schema';
import { api, ApiError } from './api';

export type SiteSettings = components['schemas']['SiteSettings'];
export type SiteSettingsInput = components['schemas']['SiteSettingsInput'];
export type HomeRedirect = components['schemas']['HomeRedirect'];
type SeoTypeTemplates = components['schemas']['SeoTypeTemplates'];

const PublicCommentsAnswer = z.object({
  data: z.object({
    comments: z.object({ enabled: z.boolean(), types: z.array(z.string()) }),
  }),
});
export type PublicCommentsSettings = z.infer<typeof PublicCommentsAnswer>['data']['comments'];

// Public because editors without settings:manage still need to know whether
// their entry's type takes comments. The answer never holds the blocked words.
export const publicCommentsQuery = queryOptions({
  queryKey: ['public-settings', 'comments'],
  queryFn: async ({ signal }) => {
    const res = await fetch('/api/public/v1/settings', { signal, credentials: 'same-origin' });
    if (!res.ok) throw new ApiError(res.status, 'Could not load settings.');
    return PublicCommentsAnswer.parse(await res.json()).data.comments;
  },
  staleTime: 5 * 60_000,
});

export const settingsQuery = queryOptions({
  queryKey: ['settings'],
  queryFn: async ({ signal }) => (await api<{ data: SiteSettings }>('/settings', { signal })).data,
  staleTime: 5 * 60_000,
  // Only roles with settings.manage may read it; the others fall back to the
  // languages seen on entries.
  retry: false,
});

export function saveSettings(input: SiteSettingsInput) {
  return api<{ data: SiteSettings; home_redirects: HomeRedirect[] }>('/settings', { method: 'PUT', body: JSON.stringify(input) });
}

// Whether a save failed because the settings changed since the form read them,
// so it has to read them again. A busy server answers 409 too, but there the
// same save can be sent again.
export function settingsChanged(err: unknown): boolean {
  return err instanceof ApiError && err.status === 409 && err.problem.code !== 'busy';
}

export function settingsSavedMessage(homeRedirects: readonly HomeRedirect[]): string {
  const sources = [...new Set(homeRedirects.map((r) => r.source_path))];
  if (sources.length === 0) return 'Settings saved.';
  return sources.length === 1
    ? `Settings saved. Visitors don’t see the homepage you chose, because the redirect from ${sources[0]} comes first. Change or delete it under Redirects.`
    : `Settings saved. Visitors don’t see the homepages you chose, because the redirects from ${sources.join(', ')} come first. Change or delete them under Redirects.`;
}

const uuidOrEmpty = z.string().uuid('Choose an entry from the list.').or(z.literal(''));
const seoTypeSchema = z.object({
  title: z.string().max(500, 'Use at most 500 characters.'),
  description: z.string().max(500, 'Use at most 500 characters.'),
  noindex: z.boolean(),
});

export const WRITING_BRIEF_MAX = 2000;
export const CACHE_LIFETIME_MAX = 86400;

export type CacheKind = keyof components['schemas']['CacheLifetimes'];

export const cacheKinds: readonly { kind: CacheKind; label: string; help: string }[] = [
  { kind: 'home', label: 'Home pages', help: 'The first page of each language.' },
  { kind: 'entries', label: 'Entry pages', help: 'Posts, pages and other entries, with their Markdown copies.' },
  { kind: 'archives', label: 'Lists', help: 'Lists of entries, category and tag pages, and their numbered pages.' },
  { kind: 'search', label: 'Search results', help: 'Browsers and CDNs never keep the search page.' },
  { kind: 'feeds', label: 'Feeds', help: 'RSS feeds.' },
  { kind: 'sitemaps', label: 'Sitemaps and agent files', help: 'Sitemaps, llms.txt and AGENTS.md.' },
  { kind: 'public_api', label: 'Public API', help: 'Browsers keep an answer for 1 minute at most.' },
  { kind: 'robots', label: 'robots.txt', help: 'What crawlers may read.' },
  { kind: 'redirects', label: 'Redirects', help: 'How long a CDN in front keeps one.' },
];

// A lifetime as an administrator types it; empty stands for the default.
const lifetimeSchema = z
  .string()
  .trim()
  .refine((v) => v === '' || (/^\d+$/.test(v) && Number(v) <= CACHE_LIFETIME_MAX), `Use a whole number from 0 to ${CACHE_LIFETIME_MAX}.`);

export function lifetimeText(seconds: number): string {
  const [size, unit] = seconds > 0 && seconds % 3600 === 0 ? [3600, 'hour'] : seconds > 0 && seconds % 60 === 0 ? [60, 'minute'] : [1, 'second'];
  const count = seconds / size;
  return `${count} ${unit}${count === 1 ? '' : 's'}`;
}

// The help under a lifetime: what it covers, and the typed seconds in words.
export function lifetimeHelp(help: string, typed: string, defaultSeconds: number | undefined): string {
  const fallback = defaultSeconds === undefined ? '' : ` Default: ${lifetimeText(defaultSeconds)}.`;
  const parsed = lifetimeSchema.safeParse(typed);
  if (!parsed.success || parsed.data === '') return help + fallback;
  const seconds = Number(parsed.data);
  return `${help} ${seconds === 0 ? 'Rendered for every request.' : `Now ${lifetimeText(seconds)}.`}${fallback}`;
}

export const SettingsFormSchema = z.object({
  site_url: z.string().trim().max(2048, 'Use at most 2048 characters.'),
  default_share_image_id: uuidOrEmpty,
  site_icon_id: uuidOrEmpty,
  google_site_verification: z
    .string()
    .trim()
    .regex(/^([A-Za-z0-9_-]{20,100})?$/, 'Use the content value of the Google meta tag.'),
  bing_site_verification: z
    .string()
    .trim()
    .regex(/^([0-9A-Fa-f]{32})?$/, 'Use the 32-character msvalidate.01 value.'),
  timezone: z.string().trim().max(64, 'Use at most 64 characters.'),
  robots_txt: z.string().max(10000, 'Use at most 10000 characters.'),
  scheduled_publishing: z.boolean(),
  maintenance_mode: z.boolean(),
  require_approval: z.boolean(),
  writing_brief: z.string().refine((v) => [...v.trim()].length <= WRITING_BRIEF_MAX, `Use at most ${WRITING_BRIEF_MAX} characters.`),
  cache_lifetime_seconds: z.object({
    home: lifetimeSchema,
    entries: lifetimeSchema,
    archives: lifetimeSchema,
    search: lifetimeSchema,
    feeds: lifetimeSchema,
    sitemaps: lifetimeSchema,
    public_api: lifetimeSchema,
    robots: lifetimeSchema,
    redirects: lifetimeSchema,
  }),
  render_mode: z.enum(['follow', 'live', 'static']),
  language_fallback: z.object({
    post: z.enum(['hide', 'default']),
    page: z.enum(['hide', 'default']),
  }),
  languages: z.record(
    z.string(),
    z.object({
      site_name: z.string().trim().max(200, 'Use at most 200 characters.'),
      tagline: z.string().trim().max(300, 'Use at most 300 characters.'),
      description: z.string().trim().max(300, 'Use at most 300 characters.'),
      home_entry_id: uuidOrEmpty,
    }),
  ),
  comments: z.object({
    enabled: z.boolean(),
    types: z.array(z.string()),
    blocked_words: z
      .string()
      .max(81000, 'Use at most 1000 lines of 80 characters.')
      .refine((v) => {
        const lines = v.split('\n').map((line) => line.trim()).filter(Boolean);
        return lines.length <= 1000 && lines.every((line) => [...line].length <= 80);
      }, 'Use at most 1000 lines of 80 characters.'),
  }),
  seo_templates: z.object({
    title: z.string().max(500, 'Use at most 500 characters.'),
    description: z.string().max(500, 'Use at most 500 characters.'),
    category: seoTypeSchema,
    tag: seoTypeSchema,
    post: seoTypeSchema,
    page: seoTypeSchema,
  }),
});
export type SettingsFormValues = z.infer<typeof SettingsFormSchema>;

function seoTypeValues(t: SeoTypeTemplates | undefined): SettingsFormValues['seo_templates']['post'] {
  return { title: t?.title ?? '', description: t?.description ?? '', noindex: t?.noindex ?? false };
}

function mapKinds<T>(value: (kind: CacheKind) => T): Record<CacheKind, T> {
  return {
    home: value('home'),
    entries: value('entries'),
    archives: value('archives'),
    search: value('search'),
    feeds: value('feeds'),
    sitemaps: value('sitemaps'),
    public_api: value('public_api'),
    robots: value('robots'),
    redirects: value('redirects'),
  };
}

// The form edits every active language and keeps values stored for a language
// that is no longer active, since the API replaces the whole map.
export function settingsFormValues(settings: SiteSettings, activeLanguages: readonly string[]): SettingsFormValues {
  const codes = [...new Set([...activeLanguages, ...Object.keys(settings.languages)])];
  const languages: SettingsFormValues['languages'] = {};
  for (const code of codes) {
    const stored = settings.languages[code];
    languages[code] = {
      site_name: stored?.site_name ?? '',
      tagline: stored?.tagline ?? '',
      description: stored?.description ?? '',
      home_entry_id: stored?.home_entry_id ?? '',
    };
  }
  return {
    site_url: settings.site_url,
    default_share_image_id: settings.default_share_image_id ?? '',
    site_icon_id: settings.site_icon_id ?? '',
    google_site_verification: settings.google_site_verification,
    bing_site_verification: settings.bing_site_verification,
    timezone: settings.timezone,
    robots_txt: settings.robots_txt,
    scheduled_publishing: settings.scheduled_publishing,
    maintenance_mode: settings.maintenance_mode,
    require_approval: settings.require_approval,
    writing_brief: settings.writing_brief,
    cache_lifetime_seconds: mapKinds((kind) => settings.cache_lifetime_seconds[kind]?.toString() ?? ''),
    render_mode: settings.render_mode ?? 'follow',
    language_fallback: { post: settings.language_fallback.post, page: settings.language_fallback.page },
    languages,
    comments: {
      enabled: settings.comments.enabled,
      types: settings.comments.types,
      blocked_words: settings.comments.blocked_words.join('\n'),
    },
    seo_templates: {
      title: settings.seo_templates.title ?? '',
      description: settings.seo_templates.description ?? '',
      category: seoTypeValues(settings.seo_templates.category),
      tag: seoTypeValues(settings.seo_templates.tag),
      post: seoTypeValues(settings.seo_templates.post),
      page: seoTypeValues(settings.seo_templates.page),
    },
  };
}

const settingsServerKeys = [
  'site_url',
  'default_share_image_id',
  'site_icon_id',
  'google_site_verification',
  'bing_site_verification',
  'timezone',
  'robots_txt',
  'scheduled_publishing',
  'maintenance_mode',
  'require_approval',
  'writing_brief',
  'comments.enabled',
  'comments.types',
  'comments.blocked_words',
  'render_mode',
  'language_fallback.post',
  'language_fallback.page',
  'seo_templates.title',
  'seo_templates.description',
  'seo_templates.category.title',
  'seo_templates.category.description',
  'seo_templates.tag.title',
  'seo_templates.tag.description',
  'seo_templates.post.title',
  'seo_templates.post.description',
  'seo_templates.page.title',
  'seo_templates.page.description',
] as const;

// The API names a home-page validation error languages.<code>.home_entry_id.
export function settingsServerFields(codes: readonly string[]): Path<SettingsFormValues>[] {
  return [
    ...settingsServerKeys,
    ...cacheKinds.map(({ kind }): Path<SettingsFormValues> => `cache_lifetime_seconds.${kind}`),
    ...codes.map((code): Path<SettingsFormValues> => `languages.${code}.home_entry_id`),
  ];
}

// Go's zero time: the settings had never been saved when they were read, so a
// save must find them that way.
const NEVER_SAVED = '0001-01-01T00:00:00Z';

export function settingsInput(values: SettingsFormValues, updatedAt: string | undefined): SiteSettingsInput {
  const languages: NonNullable<SiteSettingsInput['languages']> = {};
  for (const [code, language] of Object.entries(values.languages)) {
    languages[code] = {
      site_name: language.site_name,
      tagline: language.tagline,
      description: language.description,
      home_entry_id: language.home_entry_id || null,
    };
  }
  return {
    updated_at: updatedAt ?? NEVER_SAVED,
    default_share_image_id: values.default_share_image_id || null,
    site_icon_id: values.site_icon_id || null,
    google_site_verification: values.google_site_verification,
    bing_site_verification: values.bing_site_verification,
    timezone: values.timezone,
    site_url: values.site_url,
    maintenance_mode: values.maintenance_mode,
    robots_txt: values.robots_txt,
    scheduled_publishing: values.scheduled_publishing,
    require_approval: values.require_approval,
    writing_brief: values.writing_brief,
    comments: {
      enabled: values.comments.enabled,
      types: values.comments.types,
      blocked_words: values.comments.blocked_words.split('\n').map((line) => line.trim()).filter(Boolean),
    },
    cache_lifetime_seconds: mapKinds((kind) => {
      const typed = values.cache_lifetime_seconds[kind].trim();
      return typed === '' ? null : Number(typed);
    }),
    render_mode: values.render_mode === 'follow' ? null : values.render_mode,
    language_fallback: values.language_fallback,
    languages,
    seo_templates: values.seo_templates,
  };
}

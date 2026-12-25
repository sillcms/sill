import { queryOptions } from '@tanstack/react-query';
import { z } from 'zod';
import type { components } from '../../web/src/lib/api/admin-schema';
import { api, ApiError, type Fetcher } from './api';
import type { LivePreview } from './preview';
import { settingsFormValues, settingsInput, type SiteSettings, type SiteSettingsInput } from './settings';

export type Theme = components['schemas']['Theme'];
export type ThemeOption = components['schemas']['ThemeOption'];

export const themesQuery = queryOptions({
  queryKey: ['themes'] as const,
  queryFn: async ({ signal }) => (await api<{ data: Theme[] }>('/themes', { signal })).data,
  // Themes are code, so the list changes only with a new version of the site.
  staleTime: 5 * 60_000,
  retry: false,
});

// The radio value for no choice; a theme's key is never empty.
export const SERVER_CHOICE = '';
// What the site falls back to for a chosen theme that left its code (themes.Fallback in the API).
const FALLBACK = 'starter';

export type ThemeFormValues = { key: string; options: Record<string, Record<string, string>> };

// Every option of every theme has a value, so the form's fields are controlled
// and a theme that is not chosen keeps what it has.
export function themeFormValues(themes: readonly Theme[], saved: SiteSettings['theme']): ThemeFormValues {
  const options: ThemeFormValues['options'] = {};
  for (const theme of themes) {
    options[theme.key] = Object.fromEntries(theme.options.map(({ key }) => [key, saved.options[theme.key]?.[key] ?? '']));
  }
  return { key: saved.key ?? SERVER_CHOICE, options };
}

const hexColor = /^#[0-9a-f]{6}$/i;

// The checks the browser can make; whether a colour can be read on the theme's
// background is the server's answer, which the preview brings while typing.
export function themeFormSchema(themes: readonly Theme[]) {
  const shape: Record<string, z.ZodType<Record<string, string>, Record<string, string>>> = {};
  for (const theme of themes) {
    const fields: Record<string, z.ZodType<string, string>> = {};
    for (const option of theme.options) {
      const text = z.string();
      const max = option.max_length ?? 0;
      fields[option.key] =
        option.type === 'color'
          ? text.refine((value) => value.trim() === '' || hexColor.test(value.trim()), 'Use a hex colour such as #0057b8.')
          : option.type === 'text'
            ? text.refine((value) => [...value.trim()].length <= max, `Use at most ${max} characters.`)
            : text;
    }
    shape[theme.key] = z.object(fields);
  }
  return z.object({ key: z.string(), options: z.object(shape) });
}

// The theme the site has for a choice. missing is a chosen key that is not in
// this version of the site; theme is undefined while the renderer has not said
// what SITE_THEME gives.
export function siteTheme(themes: readonly Theme[], key: string, serverTheme: string | undefined): { theme: Theme | undefined; missing: boolean } {
  if (key === SERVER_CHOICE) return { theme: themes.find((theme) => theme.key === serverTheme), missing: false };
  const chosen = themes.find((theme) => theme.key === key);
  return { theme: chosen ?? themes.find((theme) => theme.key === FALLBACK), missing: !chosen };
}

// Saves the choice, and the options of only the themes whose options changed:
// a file another theme named can be gone by now, and its field is not on screen.
export function themeInput(settings: SiteSettings, themes: readonly Theme[], values: ThemeFormValues): SiteSettingsInput {
  const stored = themeFormValues(themes, settings.theme).options;
  const changed = Object.entries(values.options).filter(([theme, options]) => Object.entries(options).some(([key, value]) => value !== stored[theme]?.[key]));
  return {
    ...settingsInput(settingsFormValues(settings, []), settings.updated_at),
    theme: { key: values.key === SERVER_CHOICE ? null : values.key, options: Object.fromEntries(changed) },
  };
}

export type ThemePreviewInput = { key: string; options: Record<string, string> };

// Draws the site in the theme under one address per session; nothing is saved.
export function sendThemePreview(input: ThemePreviewInput, revision: number, fetcher?: Fetcher) {
  return api<{ data: LivePreview }>(
    '/themes/preview',
    { method: 'PUT', body: JSON.stringify(input), headers: { 'X-Live-Preview-Revision': String(revision) } },
    fetcher,
  ).then((r) => r.data);
}

// The option errors of a refused save or preview, by option key.
export function optionErrors(error: unknown, theme: string): Record<string, string> {
  if (!(error instanceof ApiError)) return {};
  const prefix = `theme.options.${theme}.`;
  return Object.fromEntries(error.errors.flatMap(({ field, message }) => (field?.startsWith(prefix) ? [[field.slice(prefix.length), message]] : [])));
}

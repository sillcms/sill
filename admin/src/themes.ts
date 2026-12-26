import { queryOptions } from '@tanstack/react-query';
import { z } from 'zod';
import type { components } from '../../web/src/lib/api/admin-schema';
import { api, ApiError, type Fetcher } from './api';
import type { LivePreview } from './preview';
import { saveSettings, settingsFormValues, settingsInput, type SiteSettings, type SiteSettingsInput } from './settings';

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
function optionIssues(theme: Theme, values: ThemeFormValues): { key: string; message: string }[] {
  return theme.options.flatMap(({ key, type, max_length: max = 0 }) => {
    const value = (values.options[theme.key]?.[key] ?? '').trim();
    if (type === 'color' && value !== '' && !hexColor.test(value)) return [{ key, message: 'Use a hex colour such as #0057b8.' }];
    if (type === 'text' && [...value].length > max) return [{ key, message: `Use at most ${max} characters.` }];
    return [];
  });
}

// Only the options on screen can fail the form; saveTheme deals with those of the other themes.
export function themeFormSchema(themes: readonly Theme[]) {
  return z.object({ key: z.string(), options: z.record(z.string(), z.record(z.string(), z.string())) }).superRefine((values, ctx) => {
    const shown = siteTheme(themes, values.key, undefined).theme;
    if (!shown) return;
    for (const { key, message } of optionIssues(shown, values)) ctx.addIssue({ code: 'custom', message, path: ['options', shown.key, key] });
  });
}

// The theme the site has for a choice. missing is a chosen key that is not in
// this version of the site; theme is undefined while the renderer has not said
// what SITE_THEME gives.
export function siteTheme(themes: readonly Theme[], key: string, serverTheme: string | undefined): { theme: Theme | undefined; missing: boolean } {
  if (key === SERVER_CHOICE) return { theme: themes.find((theme) => theme.key === serverTheme), missing: false };
  const chosen = themes.find((theme) => theme.key === key);
  return { theme: chosen ?? themes.find((theme) => theme.key === FALLBACK), missing: !chosen };
}

function changedThemes(settings: SiteSettings, themes: readonly Theme[], values: ThemeFormValues): Theme[] {
  const stored = themeFormValues(themes, settings.theme).options;
  return themes.filter((theme) => theme.options.some(({ key }) => values.options[theme.key]?.[key] !== stored[theme.key]?.[key]));
}

// Saves the choice, and the options of only the themes whose options changed:
// a file another theme named can be gone by now, and its field is not on screen.
export function themeInput(settings: SiteSettings, themes: readonly Theme[], values: ThemeFormValues): SiteSettingsInput {
  return {
    ...settingsInput(settingsFormValues(settings, []), settings.updated_at),
    theme: {
      key: values.key === SERVER_CHOICE ? null : values.key,
      options: Object.fromEntries(changedThemes(settings, themes, values).map(({ key }) => [key, values.options[key] ?? {}])),
    },
  };
}

// A theme whose fields are not on screen must not stop a save, because nobody
// would see what to correct. While one of its new options is not valid, it keeps
// its stored ones and is in leftOut.
export async function saveTheme(settings: SiteSettings, themes: readonly Theme[], values: ThemeFormValues): Promise<{ saved: SiteSettings; leftOut: Theme[] }> {
  const shown = siteTheme(themes, values.key, undefined).theme;
  const hidden = changedThemes(settings, themes, values).filter((theme) => theme !== shown);
  const leftOut = hidden.filter((theme) => optionIssues(theme, values).length > 0);
  for (;;) {
    try {
      const { data: saved } = await saveSettings(themeInput(settings, themes.filter((theme) => !leftOut.includes(theme)), values));
      return { saved, leftOut };
    } catch (err) {
      // The server stops at the first option it refuses, so the next try can name another theme.
      const refused = hidden.find((theme) => !leftOut.includes(theme) && Object.keys(optionErrors(err, theme.key)).length > 0);
      if (!refused) throw err;
      leftOut.push(refused);
    }
  }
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

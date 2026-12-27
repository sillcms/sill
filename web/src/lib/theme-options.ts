// What a theme lets an administrator set in the admin, and the values the site
// was given. The API checks a save against themes.json, which is made from
// these declarations (src/themes/catalog.ts).
import type { SiteSettings, ThemeImage } from "./cms";
import type { ThemeTokens } from "./theme";

type OptionText = { label: string; description: string };
export type ThemeOption =
  /** Replaces the theme's accent colour; lib/theme.ts makes the dark-mode shade from it. */
  | (OptionText & { key: "accent"; type: "color" })
  | (OptionText & { key: string; type: "image" })
  | (OptionText & { key: string; type: "text"; maxLength: number });

/** One theme as the API and the admin know it. */
export type CatalogTheme = {
  key: string;
  name: string;
  description: string;
  colors: { background: string; surface: string; on_accent: string };
  options: { key: string; type: ThemeOption["type"]; label: string; description: string; default?: string; max_length?: number }[];
};

export function catalogTheme(theme: { meta: { key: string; name: string; description: string }; tokens: ThemeTokens; options?: readonly ThemeOption[] }): CatalogTheme {
  const { key, name, description } = theme.meta;
  const { bg, surface, accent, onAccent } = theme.tokens.light;
  return {
    key,
    name,
    description,
    colors: { background: bg, surface, on_accent: onAccent },
    options: (theme.options ?? []).map((option) => ({
      key: option.key,
      type: option.type,
      label: option.label,
      description: option.description,
      ...(option.type === "color" ? { default: accent } : {}),
      ...(option.type === "text" ? { max_length: option.maxLength } : {}),
    })),
  };
}

function value(settings: SiteSettings, theme: string, key: string): string | ThemeImage | undefined {
  return settings.theme?.key === theme ? settings.theme.options[key] : undefined;
}

/** The text an administrator gave one of this theme's options, or "". */
export function textOption(settings: SiteSettings, theme: string, key: string): string {
  const found = value(settings, theme, key);
  return typeof found === "string" ? found : "";
}

/** The image an administrator chose for one of this theme's options. */
export function imageOption(settings: SiteSettings, theme: string, key: string): ThemeImage | undefined {
  const found = value(settings, theme, key);
  return typeof found === "object" ? found : undefined;
}

/** The address of a theme's stylesheet. A chosen accent is part of it, so a page and its colours never come from different saves. */
export function themeStylesheet(settings: SiteSettings, theme: string): string {
  return `/theme/${stylesheetName(theme, textOption(settings, theme, "accent"))}.css`;
}

export function stylesheetName(theme: string, accent: string): string {
  return /^#[0-9a-f]{6}$/i.test(accent) ? `${theme}.${accent.slice(1).toLowerCase()}` : theme;
}

/** Reads a name stylesheetName wrote; undefined for any other spelling. */
export function readStylesheetName(name: string): { theme: string; accent?: string } | undefined {
  const match = /^([^.]+)(?:\.([0-9a-f]{6}))?$/.exec(name);
  if (!match?.[1]) return undefined;
  return match[2] ? { theme: match[1], accent: `#${match[2]}` } : { theme: match[1] };
}

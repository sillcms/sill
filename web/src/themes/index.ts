import type { ContentModel, ContentType, Entry, Language, PublicCommentList, SearchResult, SiteSettings } from "../lib/cms";
import type { LanguageLink } from "../lib/language-links";
import type { SectionStyles } from "../lib/sections";
import type { ThemeTokens } from "../lib/theme";
import type { ThemeOption } from "../lib/theme-options";
import * as businessTheme from "./business";
import * as starterTheme from "./starter";
import * as twentyTwentyFiveTheme from "./twentytwentyfive";

export type ThemeMeta = { key: string; name: string; description: string };
export type ThemeComponent<Props> = (props: Props) => unknown;
export type LayoutProps = {
  lang: string;
  langs: Language[];
  settings: SiteSettings;
  languageLinks?: LanguageLink[];
};
export type EntryProps = { entry: Entry; langs: Language[]; settings: SiteSettings; model: ContentModel; typeDef?: ContentType | undefined; comments?: PublicCommentList | null | undefined };
export type ListProps = {
  posts: Entry[];
  langs: Language[];
  model: ContentModel;
  // The type a type's own list shows; a term archive mixes types and has none.
  typeDef?: ContentType | undefined;
  settings: SiteSettings;
  lang: string;
  eyebrow?: string;
  title?: string;
  description?: string;
  empty?: string;
  prev?: string | undefined;
  next?: string | undefined;
};
export type SearchProps = { lang: string; langs: Language[]; settings: SiteSettings; model: ContentModel; query: string; result?: SearchResult | undefined };
export type NotFoundProps = { langs: Language[]; settings: SiteSettings };

export interface Theme {
  meta: ThemeMeta;
  tokens: ThemeTokens;
  Layout: ThemeComponent<LayoutProps>;
  Entry: ThemeComponent<EntryProps>;
  List: ThemeComponent<ListProps>;
  Search: ThemeComponent<SearchProps>;
  NotFound: ThemeComponent<NotFoundProps>;
  /** Looks the theme offers per section type, picked per section in the admin. */
  sectionStyles?: SectionStyles;
  /** What an administrator can set for the theme in the admin. */
  options?: readonly ThemeOption[];
}

const starter: Theme = starterTheme;
const business: Theme = businessTheme;
const twentytwentyfive: Theme = twentyTwentyFiveTheme;

export const themes: Record<string, Theme> & { starter: Theme; business: Theme; twentytwentyfive: Theme } = {
  starter,
  business,
  twentytwentyfive,
};

export function getThemeKey(configured = process.env.SITE_THEME ?? import.meta.env?.SITE_THEME): string {
  return configured && Object.hasOwn(themes, configured) ? configured : "starter";
}

export function getTheme(key = getThemeKey()): Theme {
  if (!Object.hasOwn(themes, key)) return starter;
  return themes[key] ?? starter;
}

/** The theme chosen in the admin, or the one SITE_THEME names while none is. */
export function activeTheme(settings: Pick<SiteSettings, "theme">): Theme {
  return getTheme(settings.theme?.key ?? getThemeKey());
}

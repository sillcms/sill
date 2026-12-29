import type { Entry } from "./cms";
import { absoluteMediaHref } from "./media";

export interface SocialTag {
  attr: "property" | "name";
  key: string;
  content: string;
}

export interface SocialInput {
  entry: Entry;
  site: URL;
  siteName: string;
  title: string;
  canonical: string;
  translationLangs: string[];
  twitterHandle?: string | undefined;
}

// Languages are stored as bare BCP 47 codes ("en", "pt-BR") with no region, so a bare code borrows
// the territory where the language is mostly spoken.
const defaultTerritory: Record<string, string> = {
  cs: "CZ",
  da: "DK",
  de: "DE",
  el: "GR",
  en: "US",
  es: "ES",
  fi: "FI",
  fr: "FR",
  he: "IL",
  hu: "HU",
  it: "IT",
  ja: "JP",
  ko: "KR",
  nb: "NO",
  nl: "NL",
  pl: "PL",
  pt: "PT",
  ro: "RO",
  ru: "RU",
  sv: "SE",
  tr: "TR",
  uk: "UA",
  zh: "CN",
};

// Open Graph accepts only language_TERRITORY; undefined means no valid value, so the tag is left out.
export function ogLocale(lang: string): string | undefined {
  const m = /^([a-z]{2,3})(?:[-_]([a-z]{2}))?$/i.exec(lang.trim());
  if (!m) return undefined;
  const language = m[1]?.toLowerCase();
  if (!language) return undefined;
  const territory = m[2]?.toUpperCase() ?? defaultTerritory[language];
  return territory ? `${language}_${territory}` : undefined;
}

export function socialTags({ entry, site, siteName, title, canonical, translationLangs, twitterHandle }: SocialInput): SocialTag[] {
  const og = (key: string, content: string): SocialTag => ({ attr: "property", key, content });
  const tw = (key: string, content: string): SocialTag => ({ attr: "name", key, content });
  const description = entry.seo.description;
  const raw = entry.seo.og_image;
  const image = raw && URL.canParse(raw, site) ? new URL(absoluteMediaHref(raw, site), site).href : undefined;
  const handle = twitterHandle?.trim().replace(/^@?/, "@");

  const locale = ogLocale(entry.lang);
  const alternates = new Set(translationLangs.map(ogLocale).filter((l): l is string => !!l && l !== locale));
  const tags: SocialTag[] = [
    og("og:title", title),
    og("og:url", canonical),
    og("og:type", entry.type === "post" ? "article" : "website"),
    og("og:site_name", siteName),
  ];
  if (locale) tags.push(og("og:locale", locale));
  for (const l of alternates) tags.push(og("og:locale:alternate", l));
  if (description) tags.push(og("og:description", description));
  if (image) tags.push(og("og:image", image));
  tags.push(tw("twitter:card", image ? "summary_large_image" : "summary"), tw("twitter:title", title));
  if (description) tags.push(tw("twitter:description", description));
  if (image) tags.push(tw("twitter:image", image));
  if (handle && handle !== "@") tags.push(tw("twitter:site", handle));
  return tags;
}

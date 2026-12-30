import type { ContentType } from '../content-model';

// The address the type's URL pattern gives the saved slug, with the language
// prefix. The whole origin is shown because the slug alone is not what a
// visitor types or copies.
export function publicAddress(
  site: { site_url: string; languages: readonly { code: string; url_prefix: string; is_default: boolean; home?: { type: string; slug: string } }[] } | undefined,
  type: ContentType | undefined,
  entryType: string,
  lang: string,
  slug: string,
): string {
  if (!site?.site_url || !type?.url_pattern || !slug) return '';
  const language = site.languages.find((l) => l.code === lang);
  const prefix = language && !language.is_default ? `${language.url_prefix.replace(/^\/+|\/+$/g, '')}/` : '';
  const chosenHome = language?.home?.type === entryType && language.home.slug === slug;
  const implicitHome = !language?.home && entryType === 'page' && slug === 'home';
  const path = chosenHome || implicitHome ? `/${prefix}` : `/${prefix}${type.url_pattern.replace(/^\/+/, '').replaceAll('{slug}', slug)}/`;
  return `${site.site_url.replace(/\/+$/, '')}${path}`;
}

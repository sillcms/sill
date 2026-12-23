// Entry SEO with the site's per-type defaults applied, shared by the page head
// and the sitemap so both agree on what is noindex. Kept free of Astro APIs so
// Bun tests can exercise it directly.
import type { Entry, Seo, SeoTypeDefaults, SiteSettings } from "./cms";
import { firstText, renderTermTemplate } from "./terms";

// An entry's own robots value wins, even one without noindex; only an empty
// value falls back to its type's default.
function entrySeoType(settings: SiteSettings | undefined, key: string): SeoTypeDefaults | undefined {
  const value = settings?.seo_templates?.[key];
  return typeof value === "object" ? value : undefined;
}

export function entryRobots(entry: Pick<Entry, "type" | "seo">, settings: SiteSettings | undefined): string {
  if (entry.seo.robots?.trim()) return entry.seo.robots;
  return entrySeoType(settings, entry.type)?.noindex ? "noindex" : "";
}

// Templates take %title% (the entry title), %description% (its own SEO
// description, else its excerpt) and %site%. A page with no description of its
// own or from its type's template uses its excerpt, then the language's default
// description. The share image falls back to the cover before the site default.
export function resolveEntrySeo(
  entry: Pick<Entry, "type" | "lang" | "title" | "seo" | "excerpt" | "cover">,
  settings: SiteSettings | undefined,
  siteName: string,
): Seo {
  const type = entrySeoType(settings, entry.type);
  const vars = { name: entry.title, description: firstText([entry.seo.description, entry.excerpt]) };
  const render = (template: string | undefined) => (template ? renderTermTemplate(template, vars, siteName) : "");
  return {
    ...entry.seo,
    title: firstText([entry.seo.title, render(type?.title), entry.title]),
    description: firstText([entry.seo.description, render(type?.description), entry.excerpt, settings?.languages[entry.lang]?.description]),
    robots: entryRobots(entry, settings),
    og_image: firstText([entry.seo.og_image, entry.cover?.url, settings?.default_share_image]),
  };
}

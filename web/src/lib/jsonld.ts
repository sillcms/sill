import { jsonLdOn } from "./agentswitches";
import type { ContentModel, Entry, Language, SiteSettings } from "./cms";
import { entryListPath, entryPath, homePath } from "./paths";
import { absoluteMediaHref } from "./media";
import { faqPageJsonLd } from "./sections";

export type JsonLdOptions = {
  entry: Entry;
  langs: Language[];
  settings?: SiteSettings;
  model?: ContentModel | undefined;
  site: string | URL;
  canonical: string;
  siteName: string;
  logoUrl?: string | undefined;
};

export function jsonLdGraph({ entry, langs, settings, model, site, canonical, siteName, logoUrl }: JsonLdOptions) {
  const withOrganization = jsonLdOn(settings, "organization");
  const home = new URL(homePath(entry.lang, langs), site).href;
  const organization = {
    "@type": "Organization",
    "@id": new URL("#organization", site).href,
    name: siteName,
    url: new URL("/", site).href,
    ...(logoUrl && URL.canParse(logoUrl, site) ? { logo: new URL(absoluteMediaHref(logoUrl, site), site).href } : {}),
  };
  const website = {
    "@type": "WebSite",
    "@id": new URL("#website", site).href,
    name: siteName,
    url: new URL("/", site).href,
    inLanguage: entry.lang,
    ...(withOrganization ? { publisher: { "@id": organization["@id"] } } : {}),
  };
  const page = {
    "@type": entry.type === "post" ? "BlogPosting" : "WebPage",
    "@id": `${canonical}#article`,
    headline: entry.seo.title || entry.title,
    url: canonical,
    inLanguage: entry.lang,
    ...(withOrganization ? { author: { "@type": "Organization", name: siteName }, publisher: { "@id": organization["@id"] } } : {}),
    mainEntityOfPage: { "@id": canonical },
    // Editors type this URL by hand; a typo must not break the page or the static build.
    ...(entry.seo.og_image && URL.canParse(entry.seo.og_image, site) ? { image: new URL(absoluteMediaHref(entry.seo.og_image, site), site).href } : {}),
    ...(entry.published_at ? { datePublished: entry.published_at } : {}),
    ...(entry.updated_at ? { dateModified: entry.updated_at } : {}),
  };
  const typeDef = model?.types.find((type) => type.key === entry.type);
  const listPath = entryListPath(entry.type, entry.lang, langs, model);
  const trail = [{ name: "Home", item: home }];
  if (entryPath(entry, langs, settings, model) !== homePath(entry.lang, langs)) {
    if (listPath) trail.push({ name: entry.type === "post" ? "Blog" : typeDef?.label ?? entry.type, item: new URL(listPath, site).href });
    trail.push({ name: entry.title, item: canonical });
  }
  const breadcrumbs = {
    "@type": "BreadcrumbList",
    "@id": `${canonical}#breadcrumb`,
    itemListElement: trail.map((item, index) => ({ "@type": "ListItem", position: index + 1, ...item })),
  };

  const faq = faqPageJsonLd(entry.body, `${canonical}#faq`);
  const graph = [
    ...(jsonLdOn(settings, "website") ? [website] : []),
    ...(withOrganization ? [organization] : []),
    ...(jsonLdOn(settings, "article") ? [page] : []),
    ...(jsonLdOn(settings, "breadcrumbs") ? [breadcrumbs] : []),
    ...(jsonLdOn(settings, "article") && faq ? [faq] : []),
  ];
  return { "@context": "https://schema.org", "@graph": graph };
}

export function jsonLdHtml(value: unknown): string {
  return JSON.stringify(value).replace(/</g, "\\u003c");
}

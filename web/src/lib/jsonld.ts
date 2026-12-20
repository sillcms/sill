import { jsonLdOn } from "./agentswitches";
import type { Entry, Language, SiteSettings } from "./cms";
import { blogPath, entryPath, homePath } from "./paths";
import { faqPageJsonLd } from "./sections";

export type JsonLdOptions = {
  entry: Entry;
  langs: Language[];
  settings?: SiteSettings;
  site: string | URL;
  canonical: string;
  siteName: string;
  logoUrl?: string | undefined;
};

export function jsonLdGraph({ entry, langs, settings, site, canonical, siteName, logoUrl }: JsonLdOptions) {
  const withOrganization = jsonLdOn(settings, "organization");
  const home = new URL(homePath(entry.lang, langs), site).href;
  const organization = {
    "@type": "Organization",
    "@id": new URL("#organization", site).href,
    name: siteName,
    url: new URL("/", site).href,
    ...(logoUrl && URL.canParse(logoUrl, site) ? { logo: new URL(logoUrl, site).href } : {}),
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
    ...(entry.seo.og_image && URL.canParse(entry.seo.og_image, site) ? { image: new URL(entry.seo.og_image, site).href } : {}),
    ...(entry.published_at ? { datePublished: entry.published_at } : {}),
    ...(entry.updated_at ? { dateModified: entry.updated_at } : {}),
  };
  const trail = entry.type === "post"
    ? [
        { name: "Home", item: home },
        { name: "Blog", item: new URL(blogPath(entry.lang, langs), site).href },
        { name: entry.title, item: canonical },
      ]
    : [
        { name: "Home", item: home },
        ...(entryPath(entry, langs, settings) === homePath(entry.lang, langs) ? [] : [{ name: entry.title, item: canonical }]),
      ];
  const breadcrumbs = {
    "@type": "BreadcrumbList",
    "@id": `${canonical}#breadcrumb`,
    itemListElement: trail.map((item, index) => ({ "@type": "ListItem", position: index + 1, ...item })),
  };

  // The visible questions of the page's FAQ sections, as one FAQPage node.
  const faq = faqPageJsonLd(entry.body, `${canonical}#faq`);
  const graph = [
    ...(jsonLdOn(settings, "website") ? [website] : []),
    ...(withOrganization ? [organization] : []),
    ...(jsonLdOn(settings, "article") ? [page] : []),
    ...(jsonLdOn(settings, "breadcrumbs") ? [breadcrumbs] : []),
    ...(faq ? [faq] : []),
  ];
  return { "@context": "https://schema.org", "@graph": graph };
}

export function jsonLdHtml(value: unknown): string {
  return JSON.stringify(value).replace(/</g, "\\u003c");
}

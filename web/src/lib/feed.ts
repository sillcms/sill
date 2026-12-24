// RSS 2.0 feed per language. Kept free of Astro APIs so Bun tests can exercise it directly.
import { builtinContentModel, type ContentModel, type Entry, type Language, type SiteSettings } from "./cms";
import { blogPath, entryPath } from "./paths";
import { escapeXml, hasNoindex } from "./sitemap";

export const feedItemLimit = 20;

export function feedPath(lang: string): string {
  return `/rss-${lang}.xml`;
}

// The types a feed lists: every one with pages but the page type itself.
export function feedTypes(model: ContentModel = builtinContentModel): string[] {
  return model.types.filter((type) => type.key !== "page" && type.url_pattern !== "").map((type) => type.key);
}

// Publishing, unpublishing or retitling a feed entry purges its type list.
export function feedCacheTags(lang: string, model?: ContentModel): string[] {
  return [...feedTypes(model).map((type) => `list:${type}:${lang}`), `lang:${lang}`, "site"];
}

function rfc822(value: string): string {
  return new Date(value).toUTCString();
}

export function feedPosts(entries: Entry[], lang: string, settings?: SiteSettings): Entry[] {
  return entries
    .filter((entry) => entry.type !== "page" && entry.lang === lang && entry.published_at && !hasNoindex(entry, settings))
    .sort((a, b) => Date.parse(b.published_at!) - Date.parse(a.published_at!) || b.id.localeCompare(a.id))
    .slice(0, feedItemLimit);
}

export type FeedChannel = { title: string; description: string };

export function rssXml(entries: Entry[], langs: Language[], site: string | URL, lang: string, channel: FeedChannel, settings?: SiteSettings, model?: ContentModel): string {
  const posts = feedPosts(entries.filter((entry) => entryPath(entry, langs, settings, model) !== ""), lang, settings);
  const self = new URL(feedPath(lang), site).href;
  const link = new URL(blogPath(lang, langs, model), site).href;
  const lastBuild = posts.map((post) => post.updated_at).sort().at(-1);
  const items = posts
    .map((post) => {
      const url = new URL(entryPath(post, langs, settings, model), site).href;
      const description = post.seo.description ? `      <description>${escapeXml(post.seo.description)}</description>\n` : "";
      return `    <item>\n      <title>${escapeXml(post.title)}</title>\n      <link>${escapeXml(url)}</link>\n      <guid isPermaLink="true">${escapeXml(url)}</guid>\n      <pubDate>${rfc822(post.published_at!)}</pubDate>\n${description}    </item>`;
    })
    .join("\n");
  return `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0" xmlns:atom="http://www.w3.org/2005/Atom">
  <channel>
    <title>${escapeXml(channel.title)}</title>
    <link>${escapeXml(link)}</link>
    <description>${escapeXml(channel.description || channel.title)}</description>
    <language>${escapeXml(lang)}</language>
    <atom:link href="${escapeXml(self)}" rel="self" type="application/rss+xml" />
${lastBuild ? `    <lastBuildDate>${rfc822(lastBuild)}</lastBuildDate>\n` : ""}${items}${items ? "\n" : ""}  </channel>
</rss>
`;
}

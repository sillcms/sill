import { queryOptions } from '@tanstack/react-query';
import type { operations } from '../../web/src/lib/api/admin-schema';
import { type AgentSettings, switchDefaults } from './agents';
import { api } from './api';
import type { Entry } from './entries';
import type { AdminLanguage } from './languages';
import type { SiteSettings } from './settings';

type PreviewOp = operations['getAgentPreview'];
export type PreviewKind = PreviewOp['parameters']['query']['kind'];
export type AgentPreview = PreviewOp['responses'][200]['content']['application/json']['data'];

export const previewKeys = {
  all: ['agent-preview'] as const,
  one: (kind: PreviewKind, target: string) => [...previewKeys.all, kind, target] as const,
};

// target is the entry id for jsonld and markdown, the language code for llms.
export const agentPreviewQuery = (kind: PreviewKind, target: string) =>
  queryOptions({
    queryKey: previewKeys.one(kind, target),
    queryFn: async ({ signal }) => {
      const q = new URLSearchParams({ kind, [kind === 'llms' ? 'lang' : 'entry']: target });
      return (await api<{ data: AgentPreview }>(`/agents/preview?${q}`, { signal })).data;
    },
    retry: false,
  });

// The stored switch that turns a previewed file off. JSON-LD has one switch per
// type, so it has none here; a type switched off is simply absent.
export function previewSwitchedOff(kind: PreviewKind, settings: AgentSettings): boolean {
  if (kind === 'markdown') return !(settings.surfaces?.markdown_copies ?? switchDefaults.surfaces.markdown_copies);
  if (kind === 'llms') return !(settings.surfaces?.llms_txt ?? switchDefaults.surfaces.llms_txt);
  return false;
}

export type PreviewState =
  | { state: 'off'; status: number }
  | { state: 'unreachable'; message: string }
  | { state: 'failed'; message: string }
  | { state: 'ok' };

export function previewState(kind: PreviewKind, preview: AgentPreview, settings: AgentSettings): PreviewState {
  if (previewSwitchedOff(kind, settings)) return { state: 'off', status: preview.status };
  if (preview.error === 'not_reachable') return { state: 'unreachable', message: 'Not reachable: the public site did not answer.' };
  if (preview.error) return { state: 'unreachable', message: 'Not reachable: the request to the public site failed or timed out.' };
  if (preview.status < 200 || preview.status > 299) return { state: 'failed', message: `The site answered ${preview.status}.` };
  return { state: 'ok' };
}

// The @type names in JSON-LD blocks, top level and inside @graph, in page order.
export function jsonLdTypes(blocks: readonly unknown[]): string[] {
  const types: string[] = [];
  const add = (node: unknown) => {
    if (typeof node !== 'object' || node === null || Array.isArray(node)) return;
    const type: unknown = Reflect.get(node, '@type');
    for (const t of Array.isArray(type) ? type : [type]) {
      if (typeof t === 'string' && !types.includes(t)) types.push(t);
    }
    const graph: unknown = Reflect.get(node, '@graph');
    if (Array.isArray(graph)) graph.forEach(add);
  };
  for (const block of blocks) {
    if (Array.isArray(block)) block.forEach(add);
    else add(block);
  }
  return types;
}

export type SocialCard = { title: string; description: string; image: string };

// What the SEO tab shows for an entry: the search title or the entry title,
// the description or the language's tagline, and the share image.
export function socialCard(entry: Entry, settings: Pick<SiteSettings, 'languages'>): SocialCard {
  return {
    title: entry.seo.title || entry.title || 'Untitled',
    description: entry.seo.description || settings.languages[entry.lang]?.tagline || '',
    image: entry.seo.og_image ?? '',
  };
}

// The path the public site serves an entry at, as web/src/lib/cms.ts entryPath
// and the API's redirects.EntryPath build it: language prefix (not for the
// default language), "blog/" for a post, a trailing slash, "/" for the home page.
// homepage is true for the entry the settings choose as its language's homepage.
export function entryPublicPath(entry: Pick<Entry, 'type' | 'slug' | 'lang'>, languages: readonly AdminLanguage[], homepage = false): string {
  const lang = languages.find((l) => l.code === entry.lang);
  const prefix = lang && !lang.is_default && lang.url_prefix ? `${lang.url_prefix}/` : '';
  if (homepage || (entry.type === 'page' && entry.slug === 'home')) return `/${prefix}`;
  if (entry.type === 'post') return `/${prefix}blog/${entry.slug}/`;
  return `/${prefix}${entry.slug}/`;
}

// "example.org › blog › hello": the host and the public path, as a search result
// shows them.
export function searchResultPath(siteUrl: string | undefined, publicPath: string): string {
  let host = 'your-site';
  if (siteUrl) {
    try {
      host = new URL(siteUrl).host || host;
    } catch {
      // A site URL that does not parse still leaves a readable preview.
    }
  }
  return [host, ...publicPath.split('/').filter(Boolean)].join(' › ');
}

// A relative share image is served by the public site, not the admin.
// Undefined when it cannot be placed because the site address is not set.
export function shareImageUrl(image: string, siteUrl: string | undefined): string | undefined {
  if (image === '' || URL.canParse(image)) return image;
  return siteUrl && URL.canParse(image, siteUrl) ? new URL(image, siteUrl).href : undefined;
}

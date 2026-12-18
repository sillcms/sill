import type { Entry } from './entries';
import { bodyLines, diffBodies, diffWords, type BodyDiffLine, type DiffPart } from './pt/diff';

export type ReviewContent = Pick<Entry, 'title' | 'slug' | 'excerpt' | 'seo' | 'body' | 'cover_media_id'> & {
  live?: Entry['live'];
};

export type ScalarComparison = {
  id: string;
  label: string;
  before: string;
  after: string;
  changed: boolean;
  parts: DiffPart[];
};

const SEO_FIELDS = [
  ['title', 'SEO title'],
  ['description', 'SEO description'],
  ['canonical', 'Canonical URL'],
  ['robots', 'Robots'],
  ['og_image', 'Social image'],
] as const;

function comparison(id: string, label: string, before: string, after: string, comparable: boolean): ScalarComparison {
  return {
    id,
    label,
    before,
    after,
    changed: comparable && before !== after,
    parts: comparable ? diffWords(before, after) : [{ op: 'same', text: after }],
  };
}

export function scalarComparisons(entry: ReviewContent): ScalarComparison[] {
  const live = entry.live;
  const comparable = live !== undefined;
  return [
    comparison('title', 'Title', live?.title ?? entry.title, entry.title, comparable),
    comparison('slug', 'Slug', live?.slug ?? entry.slug, entry.slug, comparable),
    comparison('excerpt', 'Excerpt', live?.excerpt ?? entry.excerpt, entry.excerpt, comparable),
    ...SEO_FIELDS.map(([key, label]) =>
      comparison(`seo-${key}`, label, live?.seo[key] ?? '', entry.seo[key] ?? '', comparable),
    ),
  ];
}

export function bodyComparison(entry: ReviewContent): BodyDiffLine[] {
  if (!entry.live) {
    const rows: BodyDiffLine[] = bodyLines(entry.body).map((text) => ({ op: 'same', text }));
    return rows;
  }
  return diffBodies(entry.live.body, entry.body);
}

export function coverChanged(entry: ReviewContent): boolean {
  return entry.live !== undefined && (entry.live.cover_media_id ?? null) !== (entry.cover_media_id ?? null);
}

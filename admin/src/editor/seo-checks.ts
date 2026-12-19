import type { PTObject } from '../pt/convert';
import { hiddenFromSearch } from './view';

export const SEO_LIMITS = { title: 60, description: 160 } as const;

// The field a fix hint focuses, by element id in the SEO tab.
export type SeoField = 'seo-title-input' | 'seo-description' | 'seo-share-image' | 'seo-hide';
export type SeoProblem = { id: string; message: string; hint: string; field?: SeoField };

export type SeoCheckInput = {
  seoTitle: string;
  description: string;
  excerpt: string;
  ogImage: string;
  robots: string;
  // Images in the body without alt text, counted when the body changes (see countMissingAlt).
  bodyMissingAlt: number;
  hasCover: boolean;
  // The cover as the editor loaded it, null for none or one picked since; its alt text lives on the media item.
  cover: { alt: string } | null;
  // The site's default share image; undefined when this session cannot read settings.
  siteShareImage: boolean | undefined;
  // Whether the entry's content type is noindex by default; undefined when this session cannot read settings.
  typeNoindex: boolean | undefined;
};

// Search engines count characters as people do, so an emoji is one, not two UTF-16 units.
export function charCount(text: string): number {
  let n = 0;
  for (const _ of text) n++;
  return n;
}

export function countMissingAlt(body: readonly PTObject[]): number {
  let n = 0;
  for (const b of body) {
    if (b._type === 'image' && b.decorative !== true && (typeof b.alt !== 'string' || b.alt.trim() === '')) n++;
  }
  return n;
}

export function seoProblems(input: SeoCheckInput): SeoProblem[] {
  const out: SeoProblem[] = [];
  const title = charCount(input.seoTitle);
  if (input.seoTitle.trim() === '') {
    out.push({ id: 'title-empty', message: 'Search title is empty', hint: 'Write the title people see in search results.', field: 'seo-title-input' });
  } else if (title > SEO_LIMITS.title) {
    out.push({
      id: 'title-long',
      message: `Search title is ${title} of ${SEO_LIMITS.title} characters`,
      hint: 'Shorten it, or search engines cut it off.',
      field: 'seo-title-input',
    });
  }
  const description = charCount(input.description);
  if (input.description.trim() === '') {
    out.push({ id: 'description-empty', message: 'Description is empty', hint: 'Sum up the entry in a sentence or two.', field: 'seo-description' });
  } else if (description > SEO_LIMITS.description) {
    out.push({
      id: 'description-long',
      message: `Description is ${description} of ${SEO_LIMITS.description} characters`,
      hint: 'Shorten it, or search engines cut it off.',
      field: 'seo-description',
    });
  }
  if (input.excerpt.trim() === '') {
    out.push({ id: 'excerpt', message: 'No excerpt', hint: 'Add one with Quick edit in the entries list; lists and AI answers use it.' });
  }
  if (input.ogImage.trim() === '' && !input.hasCover && input.siteShareImage !== true) {
    if (input.siteShareImage === undefined) {
      out.push({
        id: 'share-image',
        message: 'Share image not confirmed',
        hint: 'The site default image could not be confirmed. Choose one here, or add a cover image.',
        field: 'seo-share-image',
      });
    } else {
      out.push({ id: 'share-image', message: 'No share image', hint: 'Choose one, or add a cover image.', field: 'seo-share-image' });
    }
  }
  if (input.cover && input.cover.alt.trim() === '') {
    out.push({
      id: 'cover-alt',
      message: 'Cover image has no alt text',
      hint: 'Describe it in Media, then reload this entry.',
    });
  }
  const missingAlt = input.bodyMissingAlt;
  if (missingAlt > 0) {
    out.push({
      id: 'body-alt',
      message: missingAlt === 1 ? '1 image in the text has no alt text' : `${missingAlt} images in the text have no alt text`,
      hint: 'Select each image and describe it, or mark it decorative.',
    });
  }
  if (input.robots.trim() === '' && input.typeNoindex === true) {
    out.push({
      id: 'noindex',
      message: 'This entry is hidden from search engines',
      hint: 'Its content type is set to noindex in Settings. Give this entry its own robots value to override that.',
    });
  } else if (input.robots.trim() === '' && input.typeNoindex === undefined) {
    out.push({
      id: 'noindex',
      message: 'Search visibility not confirmed',
      hint: "This entry follows its content type's search setting, which could not be checked. Give it its own robots value to be sure.",
    });
  } else if (hiddenFromSearch(input.robots)) {
    out.push({
      id: 'noindex',
      message: 'This entry is hidden from search engines',
      hint: 'Switch off "Hide from search engines" if it should show up.',
      field: 'seo-hide',
    });
  }
  return out;
}

export function seoSummary(count: number): string {
  if (count === 0) return 'Nothing to fix';
  return `${count} ${count === 1 ? 'thing' : 'things'} to fix before this ranks well.`;
}

type CoverRef = { id: string; alt: string };

// The cover whose alt text the checks read: one picked since the entry loaded, else the loaded one, if it is still chosen.
export function currentCover(coverId: string | null, picked: CoverRef | null | undefined, loaded: CoverRef | undefined): CoverRef | null {
  if (picked && picked.id === coverId) return picked;
  return loaded && loaded.id === coverId ? loaded : null;
}

// Whether the site settings make this content type noindex by default.
export function typeIsNoindex(templates: object, type: string): boolean {
  const own = Object.entries(templates).find(([key]) => key === type)?.[1];
  return typeof own === 'object' && own !== null && 'noindex' in own && own.noindex === true;
}

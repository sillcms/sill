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
  body: readonly PTObject[];
  hasCover: boolean;
  // The cover as the editor loaded it, null for none or one picked since; its alt text lives on the media item.
  cover: { alt: string } | null;
  // The site's default share image; undefined when this session cannot read settings.
  siteShareImage: boolean | undefined;
};

export function seoProblems(input: SeoCheckInput): SeoProblem[] {
  const out: SeoProblem[] = [];
  const title = input.seoTitle.length;
  if (title === 0) {
    out.push({ id: 'title-empty', message: 'Search title is empty', hint: 'Write the title people see in search results.', field: 'seo-title-input' });
  } else if (title > SEO_LIMITS.title) {
    out.push({
      id: 'title-long',
      message: `Search title is ${title} of ${SEO_LIMITS.title} characters`,
      hint: 'Shorten it, or search engines cut it off.',
      field: 'seo-title-input',
    });
  }
  const description = input.description.length;
  if (description === 0) {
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
  if (input.ogImage === '' && !input.hasCover && input.siteShareImage === false) {
    out.push({ id: 'share-image', message: 'No share image', hint: 'Choose one, or add a cover image.', field: 'seo-share-image' });
  }
  if (input.cover && input.cover.alt.trim() === '') {
    out.push({
      id: 'cover-alt',
      message: 'Cover image has no alt text',
      hint: 'Describe it in Media, then reload this entry.',
    });
  }
  const missingAlt = input.body.filter(
    (b) => b._type === 'image' && b.decorative !== true && (typeof b.alt !== 'string' || b.alt.trim() === ''),
  ).length;
  if (missingAlt > 0) {
    out.push({
      id: 'body-alt',
      message: missingAlt === 1 ? '1 image in the text has no alt text' : `${missingAlt} images in the text have no alt text`,
      hint: 'Select each image and describe it, or mark it decorative.',
    });
  }
  if (hiddenFromSearch(input.robots)) {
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

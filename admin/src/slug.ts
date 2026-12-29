import { ApiError } from './api';
import { randomEnding } from './entry-list';

// The server's rule: lowercase ASCII letters and digits in parts joined by
// single dashes, at most 200 bytes. Accents are dropped ("Café" -> "cafe");
// a title with no Latin letters gives "", and the slug then stays as it was.
export function slugify(title: string): string {
  return title
    .normalize('NFKD')
    .replace(/[̀-ͯ]/g, '')
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, '-')
    .replace(/^-+|-+$/g, '')
    .slice(0, 200)
    .replace(/-+$/, '');
}

const ENDING = /-([a-z][0-9]){3}$/;
// The placeholder drafts got before endings had that shape.
const OLD_PLACEHOLDER = /^untitled-(?=[a-z]*[0-9])(?=[0-9]*[a-z])[0-9a-z]{6}$/;
// A slug is at most 200 characters, and a cut may not end in a dash.
const beforeEnding = (slug: string) => slug.slice(0, 190).replace(/-+$/, '');

// Whether a slug still follows the title: nobody chose it, it came from the
// title, with an ending when that was taken, or it is a new entry's placeholder.
export function followsTitle(slug: string, title: string): boolean {
  const own = slugify(title);
  if (own === 'untitled' && OLD_PLACEHOLDER.test(slug)) return true;
  return slug === own || (ENDING.test(slug) && slug.replace(ENDING, '') === (beforeEnding(own) || 'untitled'));
}

// Two entries of a type and language cannot share a slug, but they may share a
// title, as a monthly meetup does. The second one gets a random ending.
export const slugTaken = (err: unknown) => err instanceof ApiError && err.status === 409 && err.problem.code !== 'user_changed';
export const withRandomEnding = (slug: string) => `${beforeEnding(slug)}-${randomEnding()}`;

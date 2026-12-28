import { ApiError } from './api';
import { untitledSlug } from './entry-list';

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

// Whether a slug still follows the title: nobody chose it, it came from the
// title or is the placeholder of a new entry.
export function followsTitle(slug: string, title: string): boolean {
  return slug === slugify(title) || /^untitled-[0-9a-z]{6}$/.test(slug);
}

// Two entries of a type and language cannot share a slug, but they may share a
// title, as a monthly meetup does. The second one gets a random ending.
export const slugTaken = (err: unknown) => err instanceof ApiError && err.status === 409 && err.problem.code !== 'user_changed';
export const withRandomEnding = (slug: string) => `${slug.slice(0, 180)}-${untitledSlug().slice('untitled-'.length)}`;

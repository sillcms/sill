import { z } from 'zod';
import type { Profile } from './api';
import { can } from './capabilities';
import type { Entry, EntryInput } from './entries';

export const byteLength = (s: string) => new TextEncoder().encode(s).length;

export const QuickEditSchema = z.object({
  title: z
    .string()
    .refine((v) => v.trim() !== '', 'Enter a title.')
    .refine((v) => byteLength(v) <= 500, 'Titles are at most 500 bytes.'),
  slug: z
    .string()
    .regex(/^[a-z0-9]+(-[a-z0-9]+)*$/, 'Use lowercase letters, digits and single dashes.')
    .max(200, 'Slugs are at most 200 characters.'),
  excerpt: z.string().max(1000, 'Excerpts are at most 1,000 characters.'),
  author_id: z.string().optional(),
});
export type QuickEditValues = z.infer<typeof QuickEditSchema>;

export type QuickEditEntry = Pick<
  Entry,
  'type' | 'slug' | 'lang' | 'translation_group' | 'title' | 'body' | 'seo' | 'excerpt' | 'author'
>;

export function quickEditValues(entry: QuickEditEntry): QuickEditValues {
  return {
    title: entry.title,
    slug: entry.slug,
    excerpt: entry.excerpt,
    author_id: entry.author?.id,
  };
}

// Sends the parts the list view edits and keeps the fields it cannot show.
export function quickEditInput(entry: QuickEditEntry, values: QuickEditValues): EntryInput {
  return {
    type: entry.type,
    slug: values.slug,
    lang: entry.lang,
    translation_group: entry.translation_group,
    title: values.title,
    body: entry.body,
    seo: entry.seo,
    excerpt: values.excerpt,
    ...(values.author_id && values.author_id !== entry.author?.id ? { author_id: values.author_id } : {}),
  };
}

export function canQuickEdit(
  entry: Pick<Entry, 'status' | 'author'>,
  profile: Pick<Profile, 'id' | 'role'> | undefined,
): boolean {
  if (!profile || entry.status === 'trash') return false;
  if (can(profile.role, 'entries:edit_any')) return true;
  // Contributors edit only their own drafts, as auth.CanEditEntry does.
  return entry.author?.id === profile.id && (profile.role !== 'contributor' || entry.status === 'draft');
}

export function sameIds(a: readonly string[], b: readonly string[]): boolean {
  return a.length === b.length && [...a].sort().join('\n') === [...b].sort().join('\n');
}

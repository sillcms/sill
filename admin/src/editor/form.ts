import { z } from 'zod';
import type { Entry, EntryInput } from '../entries';
import type { PTObject } from '../pt/convert';

const bytes = (s: string) => new TextEncoder().encode(s).length;
// The server's checks for canonical and og_image: a site path or an absolute http(s) URL.
const siteUrl = (v: string) => v === '' || /^\/(?!\/)/.test(v) || /^https?:\/\/[^/]/i.test(v);

// No transforms: autosave compares what it sent with what is in the form, so
// the values must stay exactly as typed.
export const EntryFormSchema = z.object({
  title: z
    .string()
    .refine((v) => v.trim() !== '', 'Enter a title.')
    .refine((v) => bytes(v) <= 500, 'Titles are at most 500 bytes.'),
  slug: z
    .string()
    .regex(/^[a-z0-9]+(-[a-z0-9]+)*$/, 'Use lowercase letters, digits and single dashes.')
    .max(200, 'Slugs are at most 200 characters.'),
  body: z.array(z.custom<PTObject>()),
  seo: z.object({
    title: z.string(),
    description: z.string(),
    canonical: z.string().refine(siteUrl, 'Use a site path or an absolute http(s) address.'),
    robots: z.string(),
    og_image: z.string().refine(siteUrl, 'Use a site path or an absolute http(s) address.'),
  }),
  // Empty keeps the stored state. Only a status the editor picks is sent,
  // because sending "done" clears source_changed on the server.
  translation_status: z.enum(['', 'in_progress', 'needs_review', 'done']),
  // Null has no cover; sending null clears a stored one.
  cover_media_id: z.string().nullable(),
});
export type EntryFormValues = z.infer<typeof EntryFormSchema>;
export const entryFields = ['title', 'slug', 'body', 'seo', 'translation_status', 'cover_media_id'] as const;

const SEO_KEYS = ['title', 'description', 'canonical', 'robots', 'og_image'] as const;

export function formValues(entry: Entry): EntryFormValues {
  const seo = entry.seo as Record<string, unknown>;
  const text = (k: string) => (typeof seo[k] === 'string' ? (seo[k] as string) : '');
  return {
    title: entry.title,
    slug: entry.slug,
    body: entry.body as PTObject[],
    seo: { title: text('title'), description: text('description'), canonical: text('canonical'), robots: text('robots'), og_image: text('og_image') },
    translation_status: '',
    cover_media_id: entry.cover_media_id ?? null,
  };
}

// Keeps SEO keys the form does not show; an emptied field is left out.
export function toInput(entry: Entry, values: EntryFormValues): EntryInput {
  const seo: Record<string, unknown> = { ...(entry.seo as Record<string, unknown>) };
  for (const key of SEO_KEYS) {
    if (values.seo[key] === '') delete seo[key];
    else seo[key] = values.seo[key];
  }
  return {
    type: entry.type,
    lang: entry.lang,
    translation_group: entry.translation_group,
    slug: values.slug,
    title: values.title,
    body: values.body,
    seo,
    cover_media_id: values.cover_media_id,
    ...(values.translation_status && { translation_status: values.translation_status }),
  };
}

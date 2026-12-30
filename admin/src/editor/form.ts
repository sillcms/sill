import { z } from 'zod';
import type { Entry, EntryInput } from '../entries';
import { canonicalSlug } from '../slug';
import type { PTObject } from '../pt/convert';
import type { FieldValue } from './custom-fields';

const bytes = (s: string) => new TextEncoder().encode(s).length;
// The server's checks for canonical and og_image: a site path or an absolute http(s) URL.
const siteUrl = (v: string) => v === '' || /^\/(?!\/)/.test(v) || /^https?:\/\/[^/]/i.test(v);

export const AI_USES = ['search', 'ai_input', 'ai_train'] as const;
export type AIUse = (typeof AI_USES)[number];
// "follow" leaves the use out of seo.ai_usage, so the page takes the site value.
const aiChoice = z.enum(['follow', 'allow', 'block']);
export type AIChoice = z.infer<typeof aiChoice>;

function aiChoiceOf(v: boolean | undefined): AIChoice {
  if (v === true) return 'allow';
  if (v === false) return 'block';
  return 'follow';
}

// No transforms: autosave compares what it sent with what is in the form, so
// the values must stay exactly as typed.
export const EntryFormSchema = z.object({
  title: z
    .string()
    .refine((v) => v.trim() !== '', 'Enter a title.')
    .refine((v) => bytes(v) <= 500, 'Titles are at most 500 bytes.'),
  slug: z
    .string()
    .refine((v) => canonicalSlug(v) !== null, 'Use lowercase letters and digits in any script, joined by single dashes, at most 200 bytes.'),
  body: z.array(z.custom<PTObject>()),
  seo: z.object({
    title: z.string(),
    description: z.string(),
    canonical: z.string().refine(siteUrl, 'Use a site path or an absolute http(s) address.'),
    robots: z.string(),
    og_image: z.string().refine(siteUrl, 'Use a site path or an absolute http(s) address.'),
    ai_usage: z.object({ search: aiChoice, ai_input: aiChoice, ai_train: aiChoice }),
  }),
  // Empty keeps the stored state. Only a status the editor picks is sent,
  // because sending "done" clears source_changed on the server.
  translation_status: z.enum(['', 'in_progress', 'needs_review', 'done']),
  // Null has no cover; sending null clears a stored one.
  cover_media_id: z.string().nullable(),
  comments_closed: z.boolean(),
  excerpt: z.string().refine((v) => [...v].length <= 1000, 'Excerpts are at most 1,000 characters.'),
  focus_keyword: z.string().refine((v) => [...v.trim()].length <= 100, 'Focus keywords are at most 100 characters.'),
  // Custom fields by key; entry-form.ts adds the rules of the entry's type.
  fields: z.record(z.string(), z.custom<FieldValue>()),
});
export type EntryFormValues = z.infer<typeof EntryFormSchema>;
export const entryFields = ['title', 'slug', 'body', 'seo', 'translation_status', 'cover_media_id', 'focus_keyword', 'excerpt'] as const;

const SEO_KEYS = ['title', 'description', 'canonical', 'robots', 'og_image'] as const;
type SeoInput = NonNullable<EntryInput['seo']>;
type StoredAIUsage = NonNullable<SeoInput['ai_usage']>;

export function formValues(entry: Entry): EntryFormValues {
  const stored = entry.seo.ai_usage;
  const use = (k: AIUse) => aiChoiceOf(stored?.[k]);
  const ai_usage = { search: use('search'), ai_input: use('ai_input'), ai_train: use('ai_train') };
  return {
    title: entry.title,
    slug: entry.slug,
    body: entry.body as PTObject[],
    seo: {
      title: entry.seo.title ?? '',
      description: entry.seo.description ?? '',
      canonical: entry.seo.canonical ?? '',
      robots: entry.seo.robots ?? '',
      og_image: entry.seo.og_image ?? '',
      ai_usage,
    },
    translation_status: '',
    cover_media_id: entry.cover_media_id ?? null,
    comments_closed: entry.comments_closed,
    excerpt: entry.excerpt,
    focus_keyword: entry.focus_keyword ?? '',
    fields: {},
  };
}

// Keeps SEO keys the form does not show; an emptied field is left out, and
// ai_usage is dropped when every use follows the site.
export function toInput(entry: Entry, values: EntryFormValues): EntryInput {
  const seo: SeoInput = { ...entry.seo };
  for (const key of SEO_KEYS) {
    if (values.seo[key] === '') delete seo[key];
    else seo[key] = values.seo[key];
  }
  const ai_usage: StoredAIUsage = {};
  for (const use of AI_USES) {
    const choice = values.seo.ai_usage[use];
    if (choice !== 'follow') ai_usage[use] = choice === 'allow';
  }
  if (Object.keys(ai_usage).length > 0) seo.ai_usage = ai_usage;
  else delete seo.ai_usage;
  return {
    type: entry.type,
    lang: entry.lang,
    translation_group: entry.translation_group,
    slug: values.slug,
    title: values.title,
    body: values.body,
    seo,
    cover_media_id: values.cover_media_id,
    comments_closed: values.comments_closed,
    excerpt: values.excerpt,
    focus_keyword: values.focus_keyword,
    ...(values.translation_status && { translation_status: values.translation_status }),
  };
}

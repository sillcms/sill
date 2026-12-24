import type { ContentField, ContentModel, ContentType } from './content-model';

// Test fixtures only: a model such as GET /admin/content-model returns, with
// one field of every kind on the "event" type.
export function field(key: string, kind: ContentField['kind'], options: Partial<ContentField> = {}): ContentField {
  return {
    key,
    kind,
    label: key.charAt(0).toUpperCase() + key.slice(1).replaceAll('_', ' '),
    required: false,
    translatable: true,
    searchable: false,
    unique: false,
    admin_only: false,
    sortable: false,
    ...options,
  };
}

const BUILT_IN_COLUMNS = ['title', 'stage', 'author', 'note', 'by', 'updated'];

const type = (key: string, label: string, icon: string, fields: ContentField[] = [], list_columns = BUILT_IN_COLUMNS): ContentType => ({
  key,
  label,
  singular: key,
  plural: `${key}s`,
  icon,
  drafts: true,
  revisions: true,
  preview: true,
  search: true,
  seo: true,
  url_pattern: `/${key}s/{slug}`,
  list_columns,
  fields,
});

export const EVENT_FIELDS: ContentField[] = [
  field('venue', 'text', { required: true, max_length: 120, help: 'The name on the door.' }),
  field('directions', 'textarea'),
  field('seats', 'number', { min: 1, max: 500 }),
  field('free', 'boolean'),
  field('starts_on', 'date', { translatable: false, sortable: true }),
  field('doors_open', 'datetime'),
  field('level', 'select', { options: [{ value: 'intro', label: 'Introduction' }, { value: 'expert', label: 'Expert' }] }),
  field('topics', 'multiselect', {
    min_items: 1,
    max_items: 2,
    options: [{ value: 'go', label: 'Go' }, { value: 'web', label: 'Web' }, { value: 'ops', label: 'Operations' }],
  }),
  field('tickets', 'url'),
  field('contact', 'email'),
  field('poster', 'media', { allowed_mime_types: ['image/*'] }),
  field('host', 'reference', { target_type: 'person' }),
  field('speakers', 'reference', { target_type: 'person', multiple: true, max_items: 3 }),
  field('budget_note', 'text', { admin_only: true }),
];

export const POST_TYPE = type('post', 'Posts', 'newspaper');
export const PAGE_TYPE = type('page', 'Pages', 'file-text');
export const EVENT_TYPE = type('event', 'Events', 'calendar-days', EVENT_FIELDS, ['title', 'venue', 'starts_on']);
export const PERSON_TYPE = type('person', 'People', 'user-round');

export const BUILT_IN_MODEL: ContentModel = { model_hash: 'a', types: [POST_TYPE, PAGE_TYPE] };
export const EVENT_MODEL: ContentModel = { model_hash: 'b', types: [POST_TYPE, PAGE_TYPE, EVENT_TYPE, PERSON_TYPE] };

// A nested taxonomy of posts and events with archives, and a flat one of posts without.
export const TAXONOMY_MODEL: ContentModel = {
  ...EVENT_MODEL,
  model_hash: 'c',
  taxonomies: [
    { key: 'topic', label: 'Topics', singular: 'topic', plural: 'topics', nested: true, types: ['post', 'event'], url_pattern: '/topics/{slug}' },
    { key: 'area', label: 'Areas', singular: 'area', plural: 'areas', nested: false, types: ['post'], url_pattern: '' },
  ],
};

import { queryOptions } from '@tanstack/react-query';
import type { components } from '../../web/src/lib/api/admin-schema';
import { api, type Profile } from './api';
import { can } from './capabilities';

export type ContentModel = components['schemas']['ContentModel'];
export type ContentType = components['schemas']['ContentType'];
export type ContentField = components['schemas']['ContentField'];

// The types and fields declared in the server's code. The response's ETag is
// its model_hash and the browser sends it back, so asking again for a model
// that did not change costs a 304.
export const contentModelQuery = queryOptions({
  queryKey: ['content-model'] as const,
  queryFn: async ({ signal }) => (await api<{ data: ContentModel }>('/content-model', { signal })).data,
  staleTime: 5 * 60_000,
});

export function contentType(model: ContentModel | undefined, key: string | undefined): ContentType | undefined {
  return model?.types.find((t) => t.key === key);
}

// The fields of the type this user gets to see. The API answers a caller
// without entries:read with no admin-only field.
export function visibleFields(type: ContentType | undefined, who: Pick<Profile, 'capabilities'> | undefined): ContentField[] {
  return (type?.fields ?? []).filter((f) => !f.admin_only || can(who, 'entries:read'));
}

// The word for one entry of a type, as a label: "Event". Until the model is in,
// and for a type the code no longer declares, it is made from the key.
export function typeLabel(model: ContentModel | undefined, key: string): string {
  const word = contentType(model, key)?.singular ?? key.replaceAll('_', ' ');
  return word.charAt(0).toUpperCase() + word.slice(1);
}

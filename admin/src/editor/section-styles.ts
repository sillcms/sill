// The active theme's section styles for a section's Style dropdown. Themes
// are site code, so the API reads them from the renderer; see "Section styles"
// in docs/guides/page-sections.md.

import { queryOptions } from '@tanstack/react-query';
import type { operations } from '../../../web/src/lib/api/admin-schema';
import { api } from '../api';

export type SectionStyles = operations['getSectionStyles']['responses'][200]['content']['application/json']['data'];
// description is shown under the dropdown for the chosen style: the
// settings panel is too narrow for it beside each option.
export type SectionStyleOption = { value: string; label: string; description: string };

// The Select value for "no style": a key can't hold an underscore, so no
// theme style collides with it.
export const DEFAULT_STYLE = '_default';

export const sectionStylesQuery = queryOptions({
  queryKey: ['section-styles'] as const,
  queryFn: async ({ signal }) => (await api<{ data: SectionStyles }>('/section-styles', { signal })).data,
  // A save under Settings → Theme changes the answer, and the API keeps one this long.
  staleTime: 15_000,
  retry: false,
});

// Default, the theme's styles for this type, and a saved style the theme no
// longer offers, which the site draws with the default look. Without the
// theme's list (loading or unreachable) a saved style shows by its key.
export function styleOptions(type: string, saved: string, styles: SectionStyles | undefined): SectionStyleOption[] {
  const offered = styles?.styles[type] ?? [];
  const options: SectionStyleOption[] = [
    { value: DEFAULT_STYLE, label: 'Default', description: '' },
    ...offered.map((s) => ({ value: s.key, label: s.label, description: s.description })),
  ];
  if (saved && !offered.some((s) => s.key === saved)) {
    options.push(
      styles
        ? { value: saved, label: 'Not in this theme', description: `“${saved}” is not a style of this theme; the site shows the default look.` }
        : { value: saved, label: saved, description: '' },
    );
  }
  return options;
}

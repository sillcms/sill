import { createFileRoute, notFound } from '@tanstack/react-router';
import { lazy } from 'react';
import { z } from 'zod';

// Development only: the build folds the condition to false and drops the kit chunk.
const KitPage = import.meta.env.DEV ? lazy(() => import('../ui/kit/KitPage')) : null;

const KitSearch = z.object({
  sheet: z.enum(['foundations', 'forms', 'data', 'overlays']).optional().catch(undefined),
  theme: z.enum(['light', 'dark']).default('light').catch('light'),
});

export const Route = createFileRoute('/_kit')({
  validateSearch: KitSearch,
  beforeLoad: () => {
    if (!import.meta.env.DEV) throw notFound();
  },
  component: KitRoute,
});

function KitRoute() {
  const { sheet, theme } = Route.useSearch();
  return KitPage && <KitPage sheet={sheet} theme={theme} />;
}

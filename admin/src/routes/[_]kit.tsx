import { createFileRoute, notFound } from '@tanstack/react-router';
import { lazy } from 'react';

// Development only: the build folds the condition to false and drops the kit chunk.
const KitPage = import.meta.env.DEV ? lazy(() => import('../ui/kit/KitPage')) : () => null;

export const Route = createFileRoute('/_kit')({
  beforeLoad: () => {
    if (!import.meta.env.DEV) throw notFound();
  },
  component: KitPage,
});

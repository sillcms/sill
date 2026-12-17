import { createFileRoute, redirect } from '@tanstack/react-router';

// The cache screen became part of Publishing (#379); old links and bookmarks land there.
export const Route = createFileRoute('/_app/cache')({
  beforeLoad: () => {
    throw redirect({ to: '/publishing', search: { page: 1 } });
  },
});

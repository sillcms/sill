import { useSuspenseQuery } from '@tanstack/react-query';
import { createFileRoute, Outlet, redirect } from '@tanstack/react-router';
import { ApiError, sessionQuery } from '../api';
import { Shell } from '../shell/Shell';

export const Route = createFileRoute('/_app')({
  beforeLoad: async ({ context }) => {
    try {
      await context.queryClient.ensureQueryData(sessionQuery);
    } catch (err) {
      if (err instanceof ApiError && err.status === 401) throw redirect({ to: '/login' });
      throw err;
    }
  },
  component: AppShell,
});

function AppShell() {
  const { data: user } = useSuspenseQuery(sessionQuery);
  return (
    <Shell user={user}>
      <Outlet />
    </Shell>
  );
}

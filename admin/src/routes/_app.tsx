import { useSuspenseQuery } from '@tanstack/react-query';
import { createFileRoute, Outlet, redirect } from '@tanstack/react-router';
import { useEffect } from 'react';
import { ApiError, sessionQuery } from '../api';
import { dismissPasswordReminder, passwordReminder, passwordReminderId } from '../password-reminder';
import { Shell } from '../shell/Shell';
import { closeToast, showToast } from '../toast';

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
  // A reminder only: closing the toast or choosing Later hides it until the
  // browser session ends. There is no change-password or profile screen yet,
  // so the toast offers no Change action.
  useEffect(() => {
    const message = passwordReminder(user, sessionStorage);
    if (message === null) return;
    showToast(
      message,
      { label: 'Later', onClick: () => closeToast(passwordReminderId) },
      { id: passwordReminderId, onClose: () => dismissPasswordReminder(user.id, sessionStorage) },
    );
  }, [user]);
  return (
    <Shell user={user}>
      <Outlet />
    </Shell>
  );
}

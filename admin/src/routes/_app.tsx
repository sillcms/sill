import { useSuspenseQuery } from '@tanstack/react-query';
import { createFileRoute, Outlet } from '@tanstack/react-router';
import { useEffect } from 'react';
import { sessionQuery } from '../api';
import { requireSession } from '../auth';
import { browserStorage, pruneDrafts } from '../editor/draft-store';
import { mountPasswordReminder, passwordReminderId } from '../password-reminder';
import { SecondStepProofGate } from '../second-step-proof';
import { SessionWatch, useSessionState } from '../SessionDialogs';
import { Shell } from '../shell/Shell';
import { closeToast, showToast } from '../toast';

export const Route = createFileRoute('/_app')({
  beforeLoad: ({ context, location }) => requireSession(context.queryClient, location.href),
  component: AppShell,
});

function AppShell() {
  const { data: user } = useSuspenseQuery(sessionQuery);
  const { page } = useSessionState();
  useEffect(() => pruneDrafts(browserStorage(), user), [user]);
  // A reminder only: closing the toast or choosing Later hides it until the
  // browser session ends; signing out closes it without that. There is no change-password or profile screen yet,
  // so the toast offers no Change action.
  useEffect(
    () =>
      mountPasswordReminder(user, sessionStorage, {
        show: (message, onLater, onClose) =>
          showToast(message, { label: 'Later', onClick: onLater }, { id: passwordReminderId, onClose }),
        close: closeToast,
      }),
    [user],
  );
  return (
    <>
      <Shell key={page} user={user}>
        <Outlet />
      </Shell>
      <SessionWatch />
      <SecondStepProofGate />
    </>
  );
}

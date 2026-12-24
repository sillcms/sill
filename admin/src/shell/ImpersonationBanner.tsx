import { useMutation, useQueryClient } from '@tanstack/react-query';
import { useNavigate } from '@tanstack/react-router';
import { type Impersonation, endImpersonation } from '../impersonation';
import { pageOwner } from '../session-expiry';
import { Button } from '../ui/Button';
import './impersonation.css';

// Shown on every screen while an administrator views the admin as another
// user. Exit returns the same browser session to the administrator.
export function ImpersonationBanner({ impersonation }: { impersonation: Impersonation }) {
  const queryClient = useQueryClient();
  const navigate = useNavigate();
  const exit = useMutation({
    mutationFn: endImpersonation,
    meta: { errorMessage: 'Could not exit. Try again, or sign out.' },
    onSuccess: async () => {
      // Every cached answer was made with the other user's permissions.
      queryClient.clear();
      // So a write before SessionWatch notices the change is not named as the old user's.
      pageOwner.leave();
      await navigate({ to: '/users' });
    },
  });
  const text = `Viewing as ${impersonation.target_name} (${impersonation.reason}).`;
  return (
    <div className="shell-viewas" role="region" aria-label="Viewing as another user">
      <span className="shell-viewas-text" title={text}>
        {text}
      </span>
      <Button size="sm" disabled={exit.isPending} onClick={() => exit.mutate()}>
        {exit.isPending ? 'Exiting…' : 'Exit'}
      </Button>
    </div>
  );
}

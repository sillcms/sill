import { useMutation, useQueryClient, useSuspenseQuery } from '@tanstack/react-query';
import { createFileRoute, Link, Outlet, redirect, useNavigate } from '@tanstack/react-router';
import { ApiError, logout, sessionQuery } from '../api';
import { canManageRedirects } from '../redirects';
import { canManageUsers } from '../users';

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
  const queryClient = useQueryClient();
  const navigate = useNavigate();
  const signOut = useMutation({
    mutationFn: logout,
    onSettled: () => {
      queryClient.clear();
      void navigate({ to: '/login' });
    },
  });

  return (
    <div className="shell">
      <header className="shell-header">
        <span className="brand">Sill</span>
        <nav aria-label="Main" className="shell-nav">
          <Link to="/entries">Entries</Link>
          <Link to="/translations">Translations</Link>
          <Link to="/media">Media</Link> {canManageRedirects(user.role) && <Link to="/redirects">Redirects</Link>}
          <Link to="/menus">Menus</Link>
          <Link to="/terms">Categories and tags</Link>
          {canManageUsers(user.role) && <Link to="/users">Users</Link>}
          <Link to="/tokens">API tokens</Link>
        </nav>
        <div className="shell-user">
          <span>
            {user.name} <span className="role">({user.role})</span>
          </span>
          <button type="button" onClick={() => signOut.mutate()} disabled={signOut.isPending}>
            Log out
          </button>
        </div>
      </header>
      <main className="shell-main">
        <Outlet />
      </main>
    </div>
  );
}

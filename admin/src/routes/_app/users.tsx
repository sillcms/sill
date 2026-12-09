import { keepPreviousData, noop, useMutation, useQuery, useQueryClient, useSuspenseQuery } from '@tanstack/react-query';
import { createFileRoute, Link } from '@tanstack/react-router';
import { useState } from 'react';
import { z } from 'zod';
import { sessionQuery } from '../../api';
import { Dialog } from '../../editor/Dialog';
import { showToast } from '../../toast';
import {
  canManageUsers,
  ROLE_NAMES,
  ROLES,
  type Role,
  roleChangeSummary,
  setUserRole,
  type UserRow,
  userKeys,
  USERS_PAGE_SIZE,
  usersQuery,
} from '../../users';

export const Route = createFileRoute('/_app/users')({
  validateSearch: z.object({ page: z.number().int().positive().default(1).catch(1) }),
  loaderDeps: ({ search }) => search,
  loader: ({ context, deps }) => {
    const me = context.queryClient.getQueryData(sessionQuery.queryKey);
    if (me && canManageUsers(me.role)) void context.queryClient.query(usersQuery(deps.page)).catch(noop);
  },
  component: UsersPage,
});

function UsersPage() {
  const { data: me } = useSuspenseQuery(sessionQuery);
  const { page } = Route.useSearch();
  const queryClient = useQueryClient();
  const allowed = canManageUsers(me.role);
  const { data, isPending, isError, isPlaceholderData } = useQuery({
    ...usersQuery(page),
    placeholderData: keepPreviousData,
    enabled: allowed,
  });
  const [pending, setPending] = useState<{ user: UserRow; role: Role } | null>(null);
  const roleChange = useMutation({
    mutationFn: ({ id, role }: { id: string; role: Role }) => setUserRole(id, role),
    onSuccess: (user) => {
      showToast(`${user.name} is now ${ROLES[user.role].label.toLowerCase()}.`);
      void queryClient.invalidateQueries({ queryKey: userKeys.lists() });
    },
    onSettled: () => setPending(null),
  });

  if (!allowed) {
    return (
      <section className="entries">
        <h1>Users</h1>
        <p role="alert">Only administrators can manage users.</p>
      </section>
    );
  }

  const rows = data ?? [];
  return (
    <section className="entries">
      <h1>Users</h1>
      <p className="hint">Changing a role signs that user out of the admin.</p>
      {isPending ? (
        <p>Loading…</p>
      ) : isError ? (
        <p role="alert">Could not load users.</p>
      ) : (
        <table aria-busy={isPlaceholderData}>
          <thead>
            <tr>
              <th scope="col">Name</th>
              <th scope="col">Email</th>
              <th scope="col">Role</th>
              <th scope="col">Since</th>
            </tr>
          </thead>
          <tbody>
            {rows.length === 0 && (
              <tr>
                <td colSpan={4}>No users on this page.</td>
              </tr>
            )}
            {rows.map((user) => (
              <tr key={user.id}>
                <td>{user.name}</td>
                <td>{user.email}</td>
                <td>
                  {user.id === me.id ? (
                    <>
                      {ROLES[user.role].label} (you)
                      <div className="hint">Another administrator can change your role.</div>
                    </>
                  ) : (
                    <select
                      aria-label={`Role of ${user.name}`}
                      value={user.role}
                      disabled={roleChange.isPending}
                      onChange={(e) => {
                        const role = ROLE_NAMES.find((r) => r === e.target.value);
                        if (role && role !== user.role) setPending({ user, role });
                      }}
                    >
                      {ROLE_NAMES.map((r) => (
                        <option key={r} value={r} title={ROLES[r].description}>
                          {ROLES[r].label}
                        </option>
                      ))}
                    </select>
                  )}
                </td>
                <td>{new Date(user.created_at).toLocaleDateString()}</td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
      <dl className="hint">
        {ROLE_NAMES.map((r) => (
          <div key={r}>
            <dt>{ROLES[r].label}</dt>
            <dd>{ROLES[r].description}</dd>
          </div>
        ))}
      </dl>
      <Dialog open={pending !== null} title="Change this role?" role="alertdialog" onClose={() => setPending(null)}>
        <p>{pending && roleChangeSummary(pending.user.name, pending.user.role, pending.role)}</p>
        <div className="row-actions">
          <button
            type="button"
            disabled={roleChange.isPending}
            onClick={() => pending && roleChange.mutate({ id: pending.user.id, role: pending.role })}
          >
            Change role
          </button>
          <button type="button" onClick={() => setPending(null)}>
            Cancel
          </button>
        </div>
      </Dialog>
      <nav className="pager" aria-label="Pages">
        <Link from={Route.fullPath} to="." search={(prev) => ({ ...prev, page: prev.page - 1 })} disabled={page === 1}>
          Previous
        </Link>
        <span>Page {page}</span>
        <Link
          from={Route.fullPath}
          to="."
          search={(prev) => ({ ...prev, page: prev.page + 1 })}
          disabled={isPlaceholderData || !data || data.length < USERS_PAGE_SIZE}
        >
          Next
        </Link>
      </nav>
    </section>
  );
}

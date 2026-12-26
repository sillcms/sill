import { can } from '../../capabilities';
import { keepPreviousData, noop, useMutation, useQuery, useQueryClient, useSuspenseQuery } from '@tanstack/react-query';
import { createFileRoute, Link } from '@tanstack/react-router';
import { MoreHorizontal } from 'lucide-react';
import { useState } from 'react';
import { z } from 'zod';
import { securityErrorText, twoFactorStatusQuery } from '../../account-security';
import { ApiError, errorText, sessionQuery } from '../../api';
import { MARK_REASON } from '../../email';
import { formatDate, formatDateTime } from '../../format';
import { canViewAs, IMPERSONATIONS_PAGE_SIZE, impersonationsQuery } from '../../impersonation';
import { InviteButton, invitedBy, InvitesTable } from '../../invites-ui';
import { publishingIsWithdrawable, type Role, roleChangeSummary, roleKeys, roleLabel, roleOptions, rolesQuery } from '../../roles';
import { NewRoleButton, RolesPanel } from '../../roles-ui';
import { showToast } from '../../toast';
import { Avatar } from '../../ui/Avatar';
import { Badge } from '../../ui/Badge';
import { Button, IconButton } from '../../ui/Button';
import { Menu, MenuItem } from '../../ui/Menu';
import { Field, Input } from '../../ui/Field';
import { Dialog, DialogClose } from '../../ui/Overlay';
import { EmptyState, LoadError, Page, PageHeader, PrevNext, SearchBox, SkeletonRows, Toolbar } from '../../ui/Page';
import { Select } from '../../ui/Select';
import { Table } from '../../ui/Table';
import { TabPanel, Tabs } from '../../ui/Tabs';
import {
  deactivateUser,
  deleteUser,
  type DirectoryUser,
  directoryQuery,
  expiresIn,
  INVITES_PAGE_SIZE,
  invitesQuery,
  INVITE_STATUS,
  keepInvitesWithinStatus,
  pendingInvitesQuery,
  reactivateUser,
  resetTwoFactor,
  sendPasswordReset,
  sendTwoFactorReminder,
  setUserRole,
  updateUser,
  userKeys,
  USERS_PAGE_SIZE,
} from '../../users';
import { ImpersonationsTable, ViewAsDialog } from '../../view-as-ui';
import '../../screens.css';

export const Route = createFileRoute('/_app/users')({
  validateSearch: z.object({
    tab: z.enum(['people', 'invites', 'roles', 'view-as']).default('people').catch('people'),
    page: z.number().int().positive().default(1).catch(1),
    q: z.string().max(200).optional().catch(undefined),
    role: z.string().min(1).max(60).optional().catch(undefined),
    status: z.enum(['active', 'deactivated']).optional().catch(undefined),
    secondStep: z.enum(['missing']).optional().catch(undefined),
    inviteStatus: z.enum(['pending', 'expired', 'used', 'revoked']).optional().catch(undefined),
  }),
  loaderDeps: ({ search }) => search,
  loader: ({ context, deps }) => {
    const me = context.queryClient.getQueryData(sessionQuery.queryKey);
    if (!me || !can(me, 'users:manage')) return;
    void context.queryClient.query(rolesQuery).catch(noop);
    if (deps.tab === 'people') {
      void context.queryClient.query(directoryQuery(deps.page, { q: deps.q, role: deps.role, status: deps.status, secondStep: deps.secondStep })).catch(noop);
      void context.queryClient.query(pendingInvitesQuery).catch(noop);
    }
    if (deps.tab === 'invites') void context.queryClient.query(invitesQuery(deps.page, deps.inviteStatus)).catch(noop);
    if (deps.tab === 'view-as') void context.queryClient.query(impersonationsQuery(deps.page)).catch(noop);
  },
  component: UsersPage,
});

type UserActionKind = 'deactivate' | 'reactivate' | 'delete' | 'unpublish' | 'reset-two-factor';

function UsersPage() {
  const { data: me } = useSuspenseQuery(sessionQuery);
  const { tab, page, q, role, status, secondStep, inviteStatus } = Route.useSearch();
  const navigate = Route.useNavigate();
  const queryClient = useQueryClient();
  const allowed = can(me, 'users:manage');
  const { data: directory, isPending, isError, isPlaceholderData, refetch } = useQuery({
    ...directoryQuery(page, { q, role, status, secondStep }),
    placeholderData: keepPreviousData,
    enabled: allowed && tab === 'people',
  });
  const data = directory?.data;
  const roles = useQuery({ ...rolesQuery, enabled: allowed }).data?.data;
  const roleOf = (key: Role) => roles?.find((r) => r.key === key);
  // The filtered response carries the tab counts, so People never reads the unfiltered invite list.
  const pendingQuery = useQuery({ ...pendingInvitesQuery, enabled: allowed && tab === 'people' });
  const twoFactor = useQuery({ ...twoFactorStatusQuery, enabled: allowed && tab === 'people' });
  const twoFactorOff = twoFactor.error instanceof ApiError && twoFactor.error.status === 404;
  const invites = useQuery({
    ...invitesQuery(tab === 'invites' ? page : 1, inviteStatus),
    placeholderData: keepInvitesWithinStatus(inviteStatus),
    enabled: allowed && tab === 'invites',
  });
  const viewAsLog = useQuery({
    ...impersonationsQuery(tab === 'view-as' ? page : 1),
    placeholderData: keepPreviousData,
    enabled: allowed && tab === 'view-as',
  });
  const [viewAs, setViewAs] = useState<DirectoryUser | null>(null);
  const [pending, setPending] = useState<{ user: DirectoryUser; role: Role } | null>(null);
  const [confirm, setConfirm] = useState<{ kind: UserActionKind; user: DirectoryUser } | null>(null);
  const [proofPassword, setProofPassword] = useState('');
  const [proofError, setProofError] = useState<string>();
  const refresh = () => {
    void queryClient.invalidateQueries({ queryKey: userKeys.lists() });
    void queryClient.invalidateQueries({ queryKey: roleKeys.all });
  };
  const roleChange = useMutation({
    mutationFn: ({ id, role }: { id: string; role: Role }) => setUserRole(id, role),
    onSuccess: (user) => {
      showToast(`${user.name} now has the role ${roleLabel(roles, user.role)}.`);
      refresh();
    },
    onSettled: () => setPending(null),
  });
  const closeConfirm = () => {
    setConfirm(null);
    setProofPassword('');
    setProofError(undefined);
  };
  // gcTime 0 and reset() keep the password out of the mutation cache.
  const userAction = useMutation({
    mutationFn: async ({ kind, user, password }: { kind: UserActionKind; user: DirectoryUser; password: string }) => {
      if (kind === 'deactivate') await deactivateUser(user.id);
      else if (kind === 'reactivate') await reactivateUser(user.id);
      else if (kind === 'unpublish') await updateUser(user.id, { can_publish: false });
      else if (kind === 'reset-two-factor') await resetTwoFactor(user.id, password);
      else await deleteUser(user.id);
    },
    gcTime: 0,
    onSuccess: (_r, { kind, user }) => {
      showToast(
        kind === 'deactivate' ? `${user.name} can no longer sign in.`
          : kind === 'reactivate' ? `${user.name} can sign in again.`
          : kind === 'unpublish' ? `${user.name} can no longer publish.`
          : kind === 'reset-two-factor' ? `Two-step verification was reset for ${user.name}.`
          : `${user.name} was removed.`,
      );
      refresh();
    },
    onError: (err, action) => {
      if (action.kind === 'reset-two-factor') setProofError(securityErrorText(err));
    },
    onSettled: (_result, err, action) => {
      userAction.reset();
      if (err && action.kind === 'reset-two-factor') return;
      closeConfirm();
    },
  });
  const publishOn = useMutation({
    mutationFn: (user: DirectoryUser) => updateUser(user.id, { can_publish: true }),
    onSuccess: (user) => {
      showToast(`${user.name} can publish again.`);
      refresh();
    },
  });
  const resetLink = useMutation({
    mutationFn: (user: DirectoryUser) => sendPasswordReset(user.id),
    onSuccess: (_r, user) => showToast(`A password reset email to ${user.email} is queued.`),
    meta: { errorMessage: 'Could not send the password reset email.' },
  });
  const reminder = useMutation({
    mutationFn: (user: DirectoryUser) => sendTwoFactorReminder(user.id),
    onSuccess: (_r, user) => showToast(`A reminder to ${user.email} is queued.`),
    meta: {
      errorMessage: (err) =>
        err instanceof ApiError && err.status === 429 ? 'This person already got a reminder in the last 24 hours.' : errorText(err),
    },
  });

  if (!allowed) {
    return (
      <Page>
        <PageHeader title="Users" />
        <p className="pg-alert" role="alert">
          Only administrators can manage users.
        </p>
      </Page>
    );
  }

  const rows = data ?? [];
  const needsPassword = confirm?.kind === 'reset-two-factor';
  const runConfirmedAction = () => {
    if (confirm && !userAction.isPending) userAction.mutate({ ...confirm, password: proofPassword });
  };
  const activeCounts = tab === 'people' ? pendingQuery.data?.counts : invites.data?.counts;
  const inactiveCounts = tab === 'people' ? invites.data?.counts : pendingQuery.data?.counts;
  const counts = activeCounts ?? inactiveCounts;
  const pendingInvites = page === 1 ? (pendingQuery.data?.data ?? []) : [];
  const pendingTotal = pendingQuery.data?.counts.invites ?? 0;
  const now = new Date();
  return (
    <Page>
      {tab === 'roles' ? (
        <PageHeader
          title="Users"
          sub="Built-in roles can be copied, but not changed or deleted. Everyone can read their own entries."
          actions={<NewRoleButton />}
        />
      ) : (
        <PageHeader title="Users" sub="Changing a role signs that user out of the admin." actions={<InviteButton />} />
      )}
      <Tabs
        label="Users"
        tabs={[
          { value: 'people', label: 'People', ...(counts && { count: counts.people }) },
          { value: 'invites', label: 'Invites', ...(counts && { count: counts.invites }) },
          { value: 'roles', label: 'Roles' },
          { value: 'view-as', label: 'View as log' },
        ]}
        value={tab}
        onValueChange={(next) => {
          if (next === 'people' || next === 'invites' || next === 'roles' || next === 'view-as') void navigate({ search: { tab: next, page: 1 } });
        }}
      >
        <TabPanel value="people">
          <Toolbar>
            <SearchBox label="Search people" value={q} placeholder="Name or email" maxLength={200}
              onCommit={(next) => void navigate({ search: (prev) => ({ ...prev, q: next, page: 1 }) })} />
            <Select
              hideLabel
              label="Filter by role"
              options={[{ value: '', label: 'All roles' }, ...roleOptions(roles, role)]}
              value={role ?? ''}
              onValueChange={(value) => void navigate({ search: (prev) => ({ ...prev, role: value || undefined, page: 1 }) })}
            />
            <Select
              hideLabel
              label="Filter by status"
              options={[
                { value: '', label: 'Active and deactivated' },
                { value: 'active', label: 'Active' },
                { value: 'deactivated', label: 'Deactivated' },
              ]}
              value={status ?? ''}
              onValueChange={(value) => void navigate({ search: (prev) => ({ ...prev, status: value === 'active' || value === 'deactivated' ? value : undefined, page: 1 }) })}
            />
            <Select
              hideLabel
              label="Filter by second step"
              options={[
                { value: '', label: 'With or without a second step' },
                { value: 'missing', label: 'Without a second step' },
              ]}
              value={secondStep ?? ''}
              onValueChange={(value) => void navigate({ search: (prev) => ({ ...prev, secondStep: value === 'missing' ? value : undefined, page: 1 }) })}
            />
          </Toolbar>
          {page === 1 && pendingTotal > pendingInvites.length && (
            <p className="ui-help">
              Showing {pendingInvites.length} of {pendingTotal} pending invites.{' '}
              <Link to="/users" search={{ tab: 'invites', page: 1, inviteStatus: 'pending' }}>
                Open the filtered Invites tab
              </Link>
            </p>
          )}
          {isError && !data ? (
            <div className="ui-tbl-wrap">
              <LoadError what="users" onRetry={() => void refetch()} />
            </div>
          ) : (
            <div className="pg-tbl pg-wide pg-stack">
              <Table label="Users">
                <thead>
                  <tr>
                    <th scope="col">Name</th>
                    <th scope="col">Role</th>
                    <th scope="col">Status</th>
                    <th scope="col">Last active</th>
                    <th scope="col" className="ui-num">Since</th>
                    <th scope="col"><span className="ui-sr">Actions</span></th>
                  </tr>
                </thead>
                <tbody aria-busy={isPlaceholderData}>
                  {isPending && <SkeletonRows cols={6} />}
                  {pendingInvites.map((invite) => (
                    <tr key={invite.id}>
                      <td>
                        <div className="pg-person">
                          <Avatar name={invite.email} />
                          <div className="pg-person-text">
                            <span>{invite.email}</span>
                            <span className="pg-sub">
                              Invited by {invitedBy(invite, me.id)}, expires {expiresIn(invite.expires_at, now)}
                            </span>
                          </div>
                        </div>
                      </td>
                      <td className="pg-role" data-label="Role">
                        {roleLabel(roles, invite.role)} <Badge tone="info">Invited</Badge>
                      </td>
                      <td data-label="Status" className="pg-mut">Not joined yet</td>
                      <td data-label="Last active" className="pg-mut">—</td>
                      <td className="ui-num pg-mut" data-label="Since">
                        {formatDate(invite.created_at)}
                      </td>
                      <td className="ui-num" />
                    </tr>
                  ))}
                  {rows.map((user) => (
                    <tr key={user.id}>
                      <td>
                        <div className="pg-person">
                          <Avatar name={user.name} />
                          <div className="pg-person-text">
                            <span>
                              {user.name}
                              {user.id === me.id && <span className="pg-mut"> (you)</span>}
                            </span>
                            <span className="pg-sub">{user.email}</span>
                          </div>
                        </div>
                      </td>
                      <td className="pg-role" data-label="Role">
                        {user.id === me.id ? (
                          <>
                            {roleLabel(roles, user.role)}
                            <span className="pg-sub">Another administrator can change your role.</span>
                          </>
                        ) : (
                          <Select
                            hideLabel
                            label={`Role of ${user.name}`}
                            options={roleOptions(roles, user.role)}
                            value={user.role}
                            disabled={roleChange.isPending || user.deactivated_at !== null}
                            onValueChange={(next) => {
                              if (next !== user.role) setPending({ user, role: next });
                            }}
                          />
                        )}
                        {publishingIsWithdrawable(roleOf(user.role)) && !user.can_publish && (
                          <span className="pg-sub">Cannot publish</span>
                        )}
                      </td>
                      <td data-label="Status">
                        {user.deactivated_at ? <Badge tone="err">Deactivated</Badge> : <Badge tone="ok">Active</Badge>}
                        {user.two_factor_unreadable && <span className="pg-sub">Two-step codes stopped working</span>}
                        {user.email_mark && (
                          <span className="pg-sub">{MARK_REASON[user.email_mark]}, <Link to="/integrations/email" search={{ view: 'failures', address: user.email }}>no notifications sent</Link></span>
                        )}
                      </td>
                      <td data-label="Last active" className="pg-mut">
                        {user.last_active_at ? formatDateTime(user.last_active_at) : 'Never'}
                      </td>
                      <td className="ui-num pg-mut" data-label="Since">{formatDate(user.created_at)}</td>
                      <td className="ui-num">
                        {(user.id !== me.id || user.two_factor_unreadable) && (
                          <Menu
                            label={`Actions for ${user.name}`}
                            trigger={
                              <IconButton label={`Actions for ${user.name}`} busy={userAction.isPending || resetLink.isPending || publishOn.isPending}>
                                <MoreHorizontal size={16} className="ui-icon" aria-hidden />
                              </IconButton>
                            }
                          >
                            {(user.two_factor_unreadable || (user.has_second_step && user.id !== me.id)) && (
                              <MenuItem
                                onClick={() => {
                                  setProofPassword('');
                                  setProofError(undefined);
                                  setConfirm({ kind: 'reset-two-factor', user });
                                }}
                              >
                                Reset two-step verification…
                              </MenuItem>
                            )}
                            {user.id !== me.id && (
                              <>
                                {canViewAs(me, user) && <MenuItem onClick={() => setViewAs(user)}>View as…</MenuItem>}
                                {publishingIsWithdrawable(roleOf(user.role)) && !user.deactivated_at && (
                                  user.can_publish ? (
                                    <MenuItem onClick={() => setConfirm({ kind: 'unpublish', user })}>Withdraw publishing…</MenuItem>
                                  ) : (
                                    <MenuItem onClick={() => publishOn.mutate(user)}>Restore publishing</MenuItem>
                                  )
                                )}
                                {!user.deactivated_at && <MenuItem onClick={() => resetLink.mutate(user)}>Send password reset</MenuItem>}
                                {!user.deactivated_at && !user.has_second_step && !twoFactorOff && (
                                  <MenuItem disabled={reminder.isPending} onClick={() => reminder.mutate(user)}>Send two-step reminder</MenuItem>
                                )}
                                {user.deactivated_at ? (
                                  <MenuItem onClick={() => setConfirm({ kind: 'reactivate', user })}>Reactivate…</MenuItem>
                                ) : (
                                  <MenuItem danger onClick={() => setConfirm({ kind: 'deactivate', user })}>Deactivate…</MenuItem>
                                )}
                                <MenuItem danger onClick={() => setConfirm({ kind: 'delete', user })}>Delete user…</MenuItem>
                              </>
                            )}
                          </Menu>
                        )}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </Table>
              {!isPending && rows.length === 0 && pendingInvites.length === 0 && (
                <EmptyState title={q || role || status || secondStep ? 'Nobody matches this filter.' : 'No users on this page.'} />
              )}
            </div>
          )}
          <PrevNext
            label={`Page ${page}`}
            prevDisabled={page === 1}
            busy={isPlaceholderData}
            nextDisabled={!directory || page * USERS_PAGE_SIZE >= directory.total}
            onPrev={() => void navigate({ search: (prev) => ({ ...prev, page: prev.page - 1 }) })}
            onNext={() => void navigate({ search: (prev) => ({ ...prev, page: prev.page + 1 }) })}
          />
        </TabPanel>
        <TabPanel value="invites">
          <Toolbar>
            <Select
              hideLabel
              label="Filter invites by status"
              options={[
                { value: '', label: 'Every status' },
                { value: 'pending', label: 'Pending' },
                { value: 'expired', label: 'Expired' },
                { value: 'used', label: 'Used' },
                { value: 'revoked', label: 'Revoked' },
              ]}
              value={inviteStatus ?? ''}
              onValueChange={(value) =>
                void navigate({
                  search: (prev) => ({
                    ...prev,
                    inviteStatus: value === 'pending' || value === 'expired' || value === 'used' || value === 'revoked' ? value : undefined,
                    page: 1,
                  }),
                })
              }
            />
          </Toolbar>
          {invites.isError && !invites.data ? (
            <div className="ui-tbl-wrap">
              <LoadError what="invites" onRetry={() => void invites.refetch()} />
            </div>
          ) : (
            <div className="pg-tbl pg-wide pg-stack">
              <InvitesTable
                invites={invites.data?.data ?? []}
                meId={me.id}
                loading={invites.isPending}
                busy={invites.isPlaceholderData}
              />
              {!invites.isPending && invites.data?.data.length === 0 &&
                (inviteStatus ? (
                  <EmptyState title={`No ${INVITE_STATUS[inviteStatus].label.toLowerCase()} invites.`} />
                ) : (
                  <EmptyState title="No invites yet.">Invite people with the button above.</EmptyState>
                ))}
            </div>
          )}
          <PrevNext
            label={`Page ${page}`}
            prevDisabled={page === 1}
            busy={invites.isPlaceholderData}
            nextDisabled={!invites.data || page * INVITES_PAGE_SIZE >= invites.data.total}
            onPrev={() => void navigate({ search: (prev) => ({ ...prev, page: prev.page - 1 }) })}
            onNext={() => void navigate({ search: (prev) => ({ ...prev, page: prev.page + 1 }) })}
          />
        </TabPanel>
        <TabPanel value="roles">
          <RolesPanel />
        </TabPanel>
        <TabPanel value="view-as">
          {viewAsLog.isError && !viewAsLog.data ? (
            <div className="ui-tbl-wrap">
              <LoadError what="the view as log" onRetry={() => void viewAsLog.refetch()} />
            </div>
          ) : (
            <div className="pg-tbl pg-wide pg-stack">
              <ImpersonationsTable
                rows={viewAsLog.data ?? []}
                loading={viewAsLog.isPending}
                busy={viewAsLog.isPlaceholderData}
              />
              {!viewAsLog.isPending && viewAsLog.data?.length === 0 && (
                <EmptyState title="Nobody has viewed the admin as another user yet." />
              )}
            </div>
          )}
          <PrevNext
            label={`Page ${page}`}
            prevDisabled={page === 1}
            busy={viewAsLog.isPlaceholderData}
            nextDisabled={!viewAsLog.data || viewAsLog.data.length < IMPERSONATIONS_PAGE_SIZE}
            onPrev={() => void navigate({ search: (prev) => ({ ...prev, page: prev.page - 1 }) })}
            onNext={() => void navigate({ search: (prev) => ({ ...prev, page: prev.page + 1 }) })}
          />
        </TabPanel>
      </Tabs>
      {viewAs && <ViewAsDialog user={viewAs} onDone={() => setViewAs(null)} />}
      <Dialog
        open={pending !== null}
        onOpenChange={(open) => !open && setPending(null)}
        size="sm"
        title="Change this role?"
        description={pending && roleChangeSummary(pending.user.name, roleLabel(roles, pending.user.role), roleLabel(roles, pending.role))}
        footer={
          <>
            <DialogClose>
              <Button>Cancel</Button>
            </DialogClose>
            <Button
              variant="primary"
              busy={roleChange.isPending}
              onClick={() => pending && roleChange.mutate({ id: pending.user.id, role: pending.role })}
            >
              Change role
            </Button>
          </>
        }
      />
      <Dialog
        open={confirm !== null}
        onOpenChange={(open) => !open && closeConfirm()}
        size="sm"
        role="alertdialog"
        title={
          confirm?.kind === 'deactivate' ? `Deactivate ${confirm.user.name}?`
            : confirm?.kind === 'reactivate' ? `Reactivate ${confirm.user.name}?`
            : confirm?.kind === 'unpublish' ? `Withdraw publishing from ${confirm.user.name}?`
            : confirm?.kind === 'reset-two-factor' && confirm.user.id === me.id ? 'Reset your two-step verification?'
            : confirm?.kind === 'reset-two-factor' ? `Reset two-step verification for ${confirm.user.name}?`
            : `Delete ${confirm?.user.name ?? 'this user'}?`
        }
        description={
          confirm?.kind === 'deactivate'
            ? 'They are signed out everywhere and cannot sign in again until reactivated. Their entries stay.'
            : confirm?.kind === 'reactivate'
              ? 'They can sign in again. Their old sessions stay signed out.'
              : confirm?.kind === 'unpublish'
                ? 'Their scheduled entries move back to draft. The role itself does not change.'
                : confirm?.kind === 'reset-two-factor' && confirm.user.id === me.id
                  ? 'Your authenticator app and recovery codes are removed, so your next sign-in needs only your password. If your role requires two-step verification, you must set it up again before you get in.'
                  : confirm?.kind === 'reset-two-factor'
                    ? 'Their authenticator app, recovery codes and passkeys are removed, and they are signed out everywhere. Their password stays. If their role requires two-step verification, sign-in asks them to set it up again. They get an email about it when email is on. Make sure first that the request is really theirs.'
                : 'This removes the user. Their entries stay but lose the author link. This cannot be undone.'
        }
        footer={
          <>
            <Button onClick={closeConfirm}>Cancel</Button>
            <Button
              variant={confirm?.kind === 'reactivate' ? 'primary' : 'danger'}
              busy={userAction.isPending}
              type={needsPassword ? 'submit' : 'button'}
              form={needsPassword ? 'reset-two-factor' : undefined}
              onClick={needsPassword ? undefined : runConfirmedAction}
            >
              {userAction.isPending ? 'Working…'
                : confirm?.kind === 'deactivate' ? 'Deactivate'
                : confirm?.kind === 'reactivate' ? 'Reactivate'
                : confirm?.kind === 'unpublish' ? 'Withdraw publishing'
                : confirm?.kind === 'reset-two-factor' ? 'Reset'
                : 'Delete user'}
            </Button>
          </>
        }
      >
        {needsPassword && (
          <form
            id="reset-two-factor"
            onSubmit={(event) => {
              event.preventDefault();
              runConfirmedAction();
            }}
          >
            <Field label="Your password" error={proofError}>
              <Input
                type="password"
                autoComplete="current-password"
                required
                value={proofPassword}
                readOnly={userAction.isPending}
                onChange={(event) => {
                  setProofPassword(event.target.value);
                  setProofError(undefined);
                }}
              />
            </Field>
          </form>
        )}
      </Dialog>
    </Page>
  );
}

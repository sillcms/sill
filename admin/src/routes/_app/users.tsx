import { keepPreviousData, noop, useMutation, useQuery, useQueryClient, useSuspenseQuery } from '@tanstack/react-query';
import { createFileRoute } from '@tanstack/react-router';
import { useState } from 'react';
import { z } from 'zod';
import { sessionQuery } from '../../api';
import { formatDate } from '../../format';
import { InviteButton, invitedBy, InvitesTable } from '../../invites-ui';
import { showToast } from '../../toast';
import { Avatar } from '../../ui/Avatar';
import { Badge } from '../../ui/Badge';
import { Button } from '../../ui/Button';
import { Dialog, DialogClose } from '../../ui/Overlay';
import { Card, EmptyState, LoadError, Page, PageHeader, PrevNext, SkeletonRows } from '../../ui/Page';
import { Select } from '../../ui/Select';
import { Table } from '../../ui/Table';
import { TabPanel, Tabs } from '../../ui/Tabs';
import {
  canManageUsers,
  expiresIn,
  INVITES_PAGE_SIZE,
  invitesQuery,
  pendingInvitesQuery,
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
import '../../screens.css';

export const Route = createFileRoute('/_app/users')({
  validateSearch: z.object({
    tab: z.enum(['people', 'invites']).default('people').catch('people'),
    page: z.number().int().positive().default(1).catch(1),
  }),
  loaderDeps: ({ search }) => search,
  loader: ({ context, deps }) => {
    const me = context.queryClient.getQueryData(sessionQuery.queryKey);
    if (!me || !canManageUsers(me.role)) return;
    if (deps.tab === 'people') void context.queryClient.query(usersQuery(deps.page)).catch(noop);
    if (deps.tab === 'people') void context.queryClient.query(pendingInvitesQuery).catch(noop);
    if (deps.tab === 'invites') void context.queryClient.query(invitesQuery(deps.page)).catch(noop);
  },
  component: UsersPage,
});

const ROLE_OPTIONS = ROLE_NAMES.map((r) => ({ value: r, label: ROLES[r].label }));

function UsersPage() {
  const { data: me } = useSuspenseQuery(sessionQuery);
  const { tab, page } = Route.useSearch();
  const navigate = Route.useNavigate();
  const queryClient = useQueryClient();
  const allowed = canManageUsers(me.role);
  const { data, isPending, isError, isPlaceholderData, refetch } = useQuery({
    ...usersQuery(page),
    placeholderData: keepPreviousData,
    enabled: allowed && tab === 'people',
  });
  // The filtered response carries the tab counts, so People never reads the unfiltered invite list.
  const pendingQuery = useQuery({ ...pendingInvitesQuery, enabled: allowed && tab === 'people' });
  const invites = useQuery({
    ...invitesQuery(tab === 'invites' ? page : 1),
    placeholderData: keepPreviousData,
    enabled: allowed && tab === 'invites',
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
      <Page>
        <PageHeader title="Users" />
        <p className="pg-alert" role="alert">
          Only administrators can manage users.
        </p>
      </Page>
    );
  }

  const rows = data ?? [];
  const activeCounts = tab === 'people' ? pendingQuery.data?.counts : invites.data?.counts;
  const inactiveCounts = tab === 'people' ? invites.data?.counts : pendingQuery.data?.counts;
  const counts = activeCounts ?? inactiveCounts;
  const pendingInvites = page === 1 ? (pendingQuery.data?.data ?? []) : [];
  const now = new Date();
  return (
    <Page>
      <PageHeader title="Users" sub="Changing a role signs that user out of the admin." actions={<InviteButton />} />
      <Tabs
        label="Users"
        tabs={[
          { value: 'people', label: 'People', ...(counts && { count: counts.people }) },
          { value: 'invites', label: 'Invites', ...(counts && { count: counts.invites }) },
        ]}
        value={tab}
        onValueChange={(next) => {
          if (next === 'people' || next === 'invites') void navigate({ search: { tab: next, page: 1 } });
        }}
      >
        <TabPanel value="people">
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
                    <th scope="col" className="ui-num">
                      Since
                    </th>
                  </tr>
                </thead>
                <tbody aria-busy={isPlaceholderData}>
                  {isPending && <SkeletonRows cols={3} />}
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
                      <td className="pg-role">
                        {ROLES[invite.role].label} <Badge tone="info">Invited</Badge>
                      </td>
                      <td className="ui-num pg-mut" data-label="Since">
                        {formatDate(invite.created_at)}
                      </td>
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
                      <td className="pg-role">
                        {user.id === me.id ? (
                          <>
                            {ROLES[user.role].label}
                            <span className="pg-sub">Another administrator can change your role.</span>
                          </>
                        ) : (
                          <Select
                            hideLabel
                            label={`Role of ${user.name}`}
                            options={ROLE_OPTIONS}
                            value={user.role}
                            disabled={roleChange.isPending}
                            onValueChange={(value) => {
                              const role = ROLE_NAMES.find((r) => r === value);
                              if (role && role !== user.role) setPending({ user, role });
                            }}
                          />
                        )}
                      </td>
                      <td className="ui-num pg-mut" data-label="Since">{formatDate(user.created_at)}</td>
                    </tr>
                  ))}
                </tbody>
              </Table>
              {!isPending && rows.length === 0 && <EmptyState title="No users on this page." />}
            </div>
          )}
          <PrevNext
            label={`Page ${page}`}
            prevDisabled={page === 1}
            nextDisabled={isPlaceholderData || !data || data.length < USERS_PAGE_SIZE}
            onPrev={() => void navigate({ search: (prev) => ({ ...prev, page: prev.page - 1 }) })}
            onNext={() => void navigate({ search: (prev) => ({ ...prev, page: prev.page + 1 }) })}
          />
        </TabPanel>
        <TabPanel value="invites">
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
              {!invites.isPending && invites.data?.data.length === 0 && (
                <EmptyState title="No invites yet.">Invite people with the button above.</EmptyState>
              )}
            </div>
          )}
          <PrevNext
            label={`Page ${page}`}
            prevDisabled={page === 1}
            nextDisabled={invites.isPlaceholderData || !invites.data || page * INVITES_PAGE_SIZE >= invites.data.total}
            onPrev={() => void navigate({ search: (prev) => ({ ...prev, page: prev.page - 1 }) })}
            onNext={() => void navigate({ search: (prev) => ({ ...prev, page: prev.page + 1 }) })}
          />
        </TabPanel>
      </Tabs>
      <Card title="Roles">
        <dl className="pg-dl">
          {ROLE_NAMES.map((r) => (
            <div key={r} className="pg-dl-row">
              <dt>{ROLES[r].label}</dt>
              <dd>{ROLES[r].description}</dd>
            </div>
          ))}
        </dl>
      </Card>
      <Dialog
        open={pending !== null}
        onOpenChange={(open) => !open && setPending(null)}
        size="sm"
        title="Change this role?"
        description={pending && roleChangeSummary(pending.user.name, pending.user.role, pending.role)}
        footer={
          <>
            <DialogClose>
              <Button>Cancel</Button>
            </DialogClose>
            <Button
              variant="primary"
              disabled={roleChange.isPending}
              onClick={() => pending && roleChange.mutate({ id: pending.user.id, role: pending.role })}
            >
              Change role
            </Button>
          </>
        }
      />
    </Page>
  );
}

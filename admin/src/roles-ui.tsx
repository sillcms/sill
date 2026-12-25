import { zodResolver } from '@hookform/resolvers/zod';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Link } from '@tanstack/react-router';
import { MoreHorizontal } from 'lucide-react';
import { useState } from 'react';
import { Controller, useForm } from 'react-hook-form';
import { ApiError } from './api';
import { applyServerErrors } from './form-errors';
import {
  copyOfRole,
  createRole,
  deleteRole,
  type RoleCapability,
  roleAreas,
  roleChoices,
  type RoleDetails,
  roleFields,
  roleKeys,
  RoleSchema,
  rolesQuery,
  type RoleValues,
  switchCapability,
  updateRole,
} from './roles';
import { policyKeys, twoFactorPolicyQuery } from './security-policies';
import { showToast } from './toast';
import { Badge } from './ui/Badge';
import { Button, IconButton } from './ui/Button';
import { Checkbox } from './ui/Choice';
import { Field, FormAlert, Input, Textarea } from './ui/Field';
import { Menu, MenuItem } from './ui/Menu';
import { Dialog } from './ui/Overlay';
import { LoadError, SkeletonRows } from './ui/Page';
import { Table } from './ui/Table';
import { inviteKeys, userKeys } from './users';

// What the form opens with: an existing role to edit, or the values of a new
// one and the role that they were copied from.
type Editing = { role?: RoleDetails; copied?: RoleDetails; values: RoleValues };

const EMPTY: RoleValues = { label: '', description: '', capabilities: [] };

export function NewRoleButton() {
  const [open, setOpen] = useState(false);
  const { data } = useQuery(rolesQuery);
  return (
    <>
      <Button variant="primary" disabled={!data} onClick={() => setOpen(true)}>
        New role
      </Button>
      {open && data && <RoleForm editing={{ values: EMPTY }} assignable={data.assignable} onDone={() => setOpen(false)} />}
    </>
  );
}

export function RolesPanel() {
  const roles = useQuery(rolesQuery);
  const [editing, setEditing] = useState<Editing | null>(null);
  const [deleting, setDeleting] = useState<RoleDetails | null>(null);
  if (roles.isError && !roles.data) {
    return (
      <div className="ui-tbl-wrap">
        <LoadError what="roles" onRetry={() => void roles.refetch()} />
      </div>
    );
  }
  const assignable = roles.data?.assignable ?? [];
  const edited = editing?.role && roles.data?.data.find((r) => r.key === editing.role?.key);
  return (
    <>
      <div className="pg-tbl pg-wide pg-stack">
        <Table label="Roles">
          <thead>
            <tr>
              <th scope="col">Role</th>
              <th scope="col">May do</th>
              <th scope="col" className="ui-num">People</th>
              <th scope="col"><span className="ui-sr">Actions</span></th>
            </tr>
          </thead>
          <tbody>
            {roles.isPending && <SkeletonRows cols={4} />}
            {roles.data?.data.map((role) => (
              <tr key={role.key}>
                <td className="rl-name">
                  {role.label} {role.built_in && <Badge>Built-in</Badge>}
                  {role.description && <span className="pg-sub">{role.description}</span>}
                </td>
                <td data-label="May do" className="rl-areas">
                  <RoleAreas capabilities={role.capabilities} />
                </td>
                <td className="ui-num" data-label="People">
                  {role.people > 0 ? (
                    <Link to="/users" search={{ tab: 'people', page: 1, role: role.key }} aria-label={`${role.people} with the role ${role.label}`}>
                      {role.people}
                    </Link>
                  ) : (
                    0
                  )}
                  {role.open_invites > 0 && <span className="pg-sub">{role.open_invites} invited</span>}
                </td>
                <td className="pg-act">
                  <Menu
                    label={`Actions for ${role.label}`}
                    trigger={
                      <IconButton label={`Actions for ${role.label}`}>
                        <MoreHorizontal size={16} className="ui-icon" aria-hidden />
                      </IconButton>
                    }
                  >
                    {!role.built_in && <MenuItem onClick={() => setEditing({ role, values: valuesOf(role) })}>Edit…</MenuItem>}
                    <MenuItem onClick={() => setEditing({ copied: role, values: copyOfRole(role, assignable) })}>Copy…</MenuItem>
                    {!role.built_in && <MenuItem danger onClick={() => setDeleting(role)}>Delete…</MenuItem>}
                  </Menu>
                </td>
              </tr>
            ))}
          </tbody>
        </Table>
      </div>
      {editing && <RoleForm editing={editing} current={edited} assignable={assignable} onDone={() => setEditing(null)} />}
      {deleting && <DeleteRole role={deleting} onDone={() => setDeleting(null)} />}
    </>
  );
}

function RoleAreas({ capabilities }: { capabilities: readonly string[] }) {
  const areas = roleAreas(capabilities);
  if (areas.length === 0) return <span className="pg-mut">Nothing more</span>;
  return areas.map(({ title, text }) => (
    <span key={title} className="rl-area">
      <strong>{title}:</strong> {text}
    </span>
  ));
}

const valuesOf = (role: RoleDetails): RoleValues => ({
  label: role.label,
  description: role.description,
  capabilities: role.capabilities,
});

function RoleForm({
  editing,
  current,
  assignable,
  onDone,
}: {
  editing: Editing;
  // The role as the list has it now, which can be newer than the one that was opened.
  current?: RoleDetails | undefined;
  assignable: readonly RoleCapability[];
  onDone: () => void;
}) {
  const queryClient = useQueryClient();
  const [opened, setOpened] = useState(editing.role);
  const {
    register,
    control,
    handleSubmit,
    reset,
    setError,
    watch,
    formState: { errors },
  } = useForm<RoleValues>({ resolver: zodResolver(RoleSchema), defaultValues: editing.values });
  const save = useMutation({
    mutationFn: (values: RoleValues) =>
      opened ? updateRole(opened.key, { ...values, updated_at: opened.updated_at }) : createRole(values),
    meta: { errorToast: false },
    onSuccess: (role) => {
      void queryClient.invalidateQueries({ queryKey: roleKeys.all });
      void queryClient.invalidateQueries({ queryKey: userKeys.lists() });
      void queryClient.invalidateQueries({ queryKey: inviteKeys.lists() });
      showToast(opened ? `Saved the role ${role.label}.` : `Created the role ${role.label}.`);
      onDone();
    },
    onError: (err) => {
      applyServerErrors(err, setError, roleFields);
      // Another administrator may have changed the role, or taken the name.
      if (err instanceof ApiError && err.status === 409) void queryClient.invalidateQueries({ queryKey: roleKeys.all });
    },
  });
  const { copied } = editing;
  const twoFactor = useQuery({ ...twoFactorPolicyQuery, enabled: copied !== undefined });
  const stale = opened !== undefined && current !== undefined && current.updated_at !== opened.updated_at;
  const capabilities = watch('capabilities');
  const losesPublishing = (capability: string) =>
    opened !== undefined && opened.people > 0 && opened.capabilities.includes(capability) && !capabilities.includes(capability);
  const formId = 'role-form';
  return (
    <Dialog
      open
      onOpenChange={(open) => !open && onDone()}
      title={opened ? `Edit ${opened.label}` : 'New role'}
      description={
        opened && opened.people > 0
          ? `${opened.people === 1 ? '1 person has' : `${opened.people} people have`} this role. A change counts from their next click, and nobody is signed out.`
          : copied && twoFactor.data?.required_roles?.includes(copied.key)
            ? `${copied.label} has to use two-step verification, but the copy doesn’t until you choose it on the Security page.`
            : undefined
      }
      footer={
        <>
          <Button onClick={onDone}>Cancel</Button>
          <Button type="submit" form={formId} variant="primary" busy={save.isPending} disabled={stale}>
            {save.isPending ? 'Saving…' : opened ? 'Save role' : 'Create role'}
          </Button>
        </>
      }
    >
      <form id={formId} className="rd-form rl-form" noValidate onSubmit={handleSubmit((values) => save.mutate(values))}>
        {stale ? (
          <div role="alert" className="pg-alert">
            <p>Someone else changed this role after you opened it. Load their version, then make your changes again.</p>
            <Button
              size="sm"
              onClick={() => {
                setOpened(current);
                reset(valuesOf(current));
              }}
            >
              Load their version
            </Button>
          </div>
        ) : (
          <FormAlert errors={errors} />
        )}
        <Field label="Name" error={errors.label?.message}>
          <Input autoComplete="off" {...register('label')} />
        </Field>
        <Field label="Description" description="What this role is for. The invite form shows it too." error={errors.description?.message}>
          <Textarea rows={2} {...register('description')} />
        </Field>
        <Controller
          control={control}
          name="capabilities"
          render={({ field }) => (
            <>
              {roleChoices(assignable).map(({ title, choices }) => (
                <fieldset key={title}>
                  <legend>{title}</legend>
                  {choices.map(({ capability, label }) => (
                    <Checkbox
                      key={capability}
                      checked={field.value.includes(capability)}
                      onCheckedChange={(on) => field.onChange(switchCapability(assignable, field.value, capability, on))}
                    >
                      {label}
                    </Checkbox>
                  ))}
                </fieldset>
              ))}
            </>
          )}
        />
        {errors.capabilities?.message && (
          <p className="ui-error" role="alert">
            {errors.capabilities.message}
          </p>
        )}
        <p className="pg-note">
          Choosing a permission also chooses what it needs. Without publishing, people edit their own entries only while they
          are drafts. Users, settings, webhooks, deploy management, backups, exports and imports stay with administrators.
        </p>
        {losesPublishing('entries:publish_own') ? (
          <p className="pg-note" role="status">
            People with this role will no longer publish. What they scheduled goes back to draft.
          </p>
        ) : (
          losesPublishing('entries:publish_any') && (
            <p className="pg-note" role="status">
              People with this role will publish only their own entries. What they scheduled for others goes back to draft.
            </p>
          )
        )}
      </form>
    </Dialog>
  );
}

function DeleteRole({ role, onDone }: { role: RoleDetails; onDone: () => void }) {
  const queryClient = useQueryClient();
  const remove = useMutation({
    mutationFn: () => deleteRole(role.key, role.updated_at),
    onSuccess: () => showToast(`Deleted the role ${role.label}.`),
    onSettled: () => {
      void queryClient.invalidateQueries({ queryKey: roleKeys.all });
      void queryClient.invalidateQueries({ queryKey: inviteKeys.lists() });
      void queryClient.invalidateQueries({ queryKey: policyKeys.twoFactor });
      onDone();
    },
  });
  const used = role.people + role.open_invites > 0;
  return (
    <Dialog
      open
      onOpenChange={(open) => !open && onDone()}
      size="sm"
      role="alertdialog"
      title={used ? `${role.label} is in use` : `Delete the role ${role.label}?`}
      description={used ? 'Give these people another role, or revoke the invites, then delete it.' : 'Nobody has this role. This cannot be undone.'}
      footer={
        used ? (
          <Button onClick={onDone}>Close</Button>
        ) : (
          <>
            <Button onClick={onDone}>Cancel</Button>
            <Button variant="danger" busy={remove.isPending} onClick={() => remove.mutate()}>
              {remove.isPending ? 'Deleting…' : 'Delete role'}
            </Button>
          </>
        )
      }
    >
      {used && (
        <ul className="rl-uses">
          {role.people > 0 && (
            <li>
              <Link to="/users" search={{ tab: 'people', page: 1, role: role.key }}>
                {role.people === 1 ? '1 person' : `${role.people} people`}
              </Link>
            </li>
          )}
          {role.open_invites > 0 && (
            <li>
              <Link to="/users" search={{ tab: 'invites', page: 1 }}>
                {role.open_invites === 1 ? '1 open invite' : `${role.open_invites} open invites`}
              </Link>
            </li>
          )}
        </ul>
      )}
    </Dialog>
  );
}

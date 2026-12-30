import { zodResolver } from '@hookform/resolvers/zod';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { MoreHorizontal } from 'lucide-react';
import { useState } from 'react';
import { Controller, useForm } from 'react-hook-form';
import { z } from 'zod';
import { AdminLinkWarning, linkOriginMismatch } from './admin-link';
import { applyServerErrors } from './form-errors';
import { formatDate } from './format';
import { publishingFor, publishingIsWithdrawable, roleKeys, roleLabel, roleOptions, rolesQuery } from './roles';
import { showToast } from './toast';
import { Badge } from './ui/Badge';
import { Button, IconButton } from './ui/Button';
import { Radio, RadioGroup, Switch } from './ui/Choice';
import { Field, FormAlert, Input, Textarea } from './ui/Field';
import { Menu, MenuItem } from './ui/Menu';
import { Dialog, DialogClose } from './ui/Overlay';
import { SkeletonRows } from './ui/Page';
import { Select } from './ui/Select';
import { Table } from './ui/Table';
import {
  createInvite,
  expiresIn,
  type Invite,
  INVITE_EXPIRY_DAYS,
  INVITE_STATUS,
  inviteKeys,
  newInviteLink,
  resendInvite,
  resendQueuedMessage,
  revokeInvite,
  suggestMailDomain,
} from './users';

const EXPIRY_OPTIONS = INVITE_EXPIRY_DAYS.map((d) => ({ value: String(d), label: d === 1 ? '1 day' : `${d} days` }));

export function invitedBy(invite: Invite, meId: string): string {
  if (invite.invited_by === meId) return 'you';
  return invite.invited_by_name || 'a removed user';
}

type ShownLink = { link: string; copied: boolean };

// navigator.clipboard is undefined outside a secure context, so a failed copy
// shows the link to copy by hand. A copied link on another origin stays visible
// with its warning.
function copyLink(link: string, showLink: (shown: ShownLink) => void) {
  const mismatched = linkOriginMismatch(link, window.location.origin) !== null;
  Promise.resolve()
    .then(() => navigator.clipboard.writeText(link))
    .then(
      () => {
        if (mismatched) showLink({ link, copied: true });
        else showToast('Invite link copied. Send it to the person yourself.');
      },
      () => showLink({ link, copied: false }),
    );
}

function LinkDialog({ shown, onClose }: { shown: ShownLink | null; onClose: () => void }) {
  return (
    <Dialog
      open={shown !== null}
      onOpenChange={(open) => !open && onClose()}
      title="Copy the invite link"
      description={shown?.copied ? 'The link is copied. Send it to the person yourself.' : 'The link could not be copied for you. Select it and copy it by hand.'}
      footer={
        <DialogClose>
          <Button variant="primary">Done</Button>
        </DialogClose>
      }
    >
      {shown && <AdminLinkWarning link={shown.link} />}
      <input
        className="ui-inp pg-mono"
        readOnly
        value={shown?.link ?? ''}
        aria-label="Invite link"
        onFocus={(e) => e.currentTarget.select()}
        onClick={(e) => e.currentTarget.select()}
      />
    </Dialog>
  );
}

const InviteSchema = z.object({
  email: z.string().trim().pipe(z.email('Enter an email address.')),
  role: z.string().min(1),
  can_publish: z.boolean(),
  note: z.string().max(1000, 'Enter at most 1000 characters.'),
  expires_in_days: z.number().int().min(1).max(30),
  delivery: z.enum(['email', 'link']),
});
type InviteValues = z.infer<typeof InviteSchema>;
const inviteFields = ['email', 'role', 'can_publish', 'note', 'expires_in_days'] as const;

// The header button, the invite form and the link dialog, which outlives the
// form so a link that could not be copied is still shown.
export function InviteButton() {
  const [open, setOpen] = useState(false);
  const [shownLink, setShownLink] = useState<ShownLink | null>(null);
  return (
    <>
      <Button variant="primary" onClick={() => setOpen(true)}>
        Invite people
      </Button>
      {open && <InviteForm onDone={() => setOpen(false)} onShownLink={setShownLink} />}
      <LinkDialog shown={shownLink} onClose={() => setShownLink(null)} />
    </>
  );
}

function InviteForm({ onDone, onShownLink }: { onDone: () => void; onShownLink: (shown: ShownLink) => void }) {
  const queryClient = useQueryClient();
  const {
    register,
    control,
    handleSubmit,
    setError,
    setFocus,
    setValue,
    getValues,
    watch,
    formState: { errors },
  } = useForm<InviteValues>({
    resolver: zodResolver(InviteSchema),
    defaultValues: { email: '', role: 'author', can_publish: true, note: '', expires_in_days: 7, delivery: 'email' },
  });
  const email = watch('email');
  const delivery = watch('delivery');
  const roles = useQuery(rolesQuery);
  const role = roles.data?.data.find((r) => r.key === watch('role'));
  const suggestion = suggestMailDomain(email);
  const send = useMutation({
    mutationFn: ({ delivery: how, ...values }: InviteValues) => createInvite({ ...values, send_email: how === 'email' }),
    meta: { errorToast: false },
    onSuccess: (invite) => {
      void queryClient.invalidateQueries({ queryKey: inviteKeys.lists() });
      void queryClient.invalidateQueries({ queryKey: roleKeys.all });
      if (invite.link) {
        copyLink(invite.link, onShownLink);
      } else {
        showToast(`Invite sent to ${invite.email}.`);
      }
      onDone();
    },
    onError: (err) => applyServerErrors(err, setError, inviteFields),
  });
  const formId = 'invite-form';

  return (
    <Dialog
      open
      onOpenChange={(o) => !o && onDone()}
      title="Invite people"
      footer={
        <>
          <Button onClick={onDone}>Cancel</Button>
          <Button type="submit" form={formId} variant="primary" busy={send.isPending}>
            {send.isPending ? 'Sending…' : delivery === 'email' ? 'Send invite' : 'Create and copy link'}
          </Button>
        </>
      }
    >
      <form id={formId} className="rd-form" onSubmit={handleSubmit((values) => send.mutate(values))} noValidate>
        <FormAlert errors={errors} />
        <div>
          <Field label="Email" error={errors.email?.message}>
            <Input type="email" autoComplete="off" placeholder="name@example.com" {...register('email')} />
          </Field>
          {suggestion && (
            <p className="pg-row iv-hint" role="status">
              <span>
                Did you mean <strong>{suggestion}</strong>?
              </span>
              <Button
                size="sm"
                variant="ghost"
                onClick={() => {
                  setValue('email', `${email.slice(0, email.lastIndexOf('@'))}@${suggestion}`, { shouldDirty: true });
                  setFocus('email');
                }}
              >
                Use {suggestion}
              </Button>
            </p>
          )}
        </div>
        <Controller
          control={control}
          name="role"
          render={({ field }) => (
            <Select
              label="Role"
              options={roleOptions(roles.data?.data, field.value)}
              value={field.value}
              onValueChange={(v) => {
                field.onChange(v);
                const next = roles.data?.data.find((r) => r.key === v);
                setValue('can_publish', publishingFor(next, getValues('can_publish')), { shouldValidate: true });
              }}
              description={errors.role?.message ?? role?.description}
            />
          )}
        />
        <Controller
          control={control}
          name="can_publish"
          render={({ field }) => (
            <div>
              <Switch checked={field.value} onCheckedChange={field.onChange} disabled={!publishingIsWithdrawable(role)}>
                Can publish
              </Switch>
              {errors.can_publish?.message && (
                <p className="ui-error" role="alert">
                  {errors.can_publish.message}
                </p>
              )}
            </div>
          )}
        />
        <Field label="Note" description="Added to the invitation email." error={errors.note?.message}>
          <Textarea rows={2} {...register('note')} />
        </Field>
        <Controller
          control={control}
          name="expires_in_days"
          render={({ field }) => (
            <Select
              label="Link expires after"
              options={EXPIRY_OPTIONS}
              value={String(field.value)}
              onValueChange={(v) => field.onChange(Number(v))}
              {...(errors.expires_in_days?.message && { description: errors.expires_in_days.message })}
            />
          )}
        />
        <Controller
          control={control}
          name="delivery"
          render={({ field }) => (
            <RadioGroup label="How to send it" value={field.value} onValueChange={field.onChange}>
              <Radio value="email">Email the invite</Radio>
              <Radio value="link">Copy invite link</Radio>
            </RadioGroup>
          )}
        />
      </form>
    </Dialog>
  );
}

type Pending = { kind: 'link' | 'revoke'; invite: Invite } | null;

export function InvitesTable({
  invites,
  meId,
  loading,
  busy,
}: {
  invites: Invite[];
  meId: string;
  loading: boolean;
  busy: boolean;
}) {
  const queryClient = useQueryClient();
  const [confirm, setConfirm] = useState<Pending>(null);
  const [shownLink, setShownLink] = useState<ShownLink | null>(null);
  const now = new Date();
  const roles = useQuery(rolesQuery).data?.data;
  const refresh = () => {
    void queryClient.invalidateQueries({ queryKey: inviteKeys.lists() });
    void queryClient.invalidateQueries({ queryKey: roleKeys.all });
  };
  const resend = useMutation({
    mutationFn: (invite: Invite) => resendInvite(invite.id),
    onSuccess: (invite) => {
      showToast(resendQueuedMessage(invite.email));
      refresh();
    },
  });
  const link = useMutation({
    mutationFn: (invite: Invite) => newInviteLink(invite.id),
    onSuccess: (invite) => {
      if (invite.link) copyLink(invite.link, setShownLink);
      refresh();
    },
    onSettled: () => setConfirm(null),
  });
  const revoke = useMutation({
    mutationFn: (invite: Invite) => revokeInvite(invite.id),
    onSuccess: () => {
      showToast('Invite revoked.');
      refresh();
    },
    onSettled: () => setConfirm(null),
  });
  const working = resend.isPending || link.isPending || revoke.isPending;

  return (
    <>
      <Table label="Invites">
        <thead>
          <tr>
            <th scope="col">Email</th>
            <th scope="col">Role</th>
            <th scope="col">Invited by</th>
            <th scope="col">Sent</th>
            <th scope="col">Status</th>
            <th scope="col">
              <span className="ui-sr">Actions</span>
            </th>
          </tr>
        </thead>
        <tbody aria-busy={busy}>
          {loading && <SkeletonRows cols={6} />}
          {invites.map((invite) => {
            const open = invite.status === 'pending' || invite.status === 'expired';
            return (
              <tr key={invite.id}>
                <td className="iv-email">{invite.email}</td>
                <td data-label="Role">
                  {roleLabel(roles, invite.role)}
                  {invite.can_publish && <span className="pg-sub">Can publish</span>}
                </td>
                <td data-label="Invited by">{invitedBy(invite, meId)}</td>
                <td className="pg-mut" data-label="Sent">
                  {invite.sent_at ? formatDate(invite.sent_at) : 'Link only'}
                </td>
                <td data-label="Status">
                  <Badge tone={INVITE_STATUS[invite.status].tone}>{INVITE_STATUS[invite.status].label}</Badge>
                  {invite.status === 'pending' && <span className="pg-sub">Expires {expiresIn(invite.expires_at, now)}</span>}
                  {invite.email_status === 'failed' && <span className="pg-sub iv-failed">Email could not be sent</span>}
                </td>
                <td className="ui-num">
                  {open && (
                    <Menu
                      label={`Actions for ${invite.email}`}
                      trigger={
                        <IconButton label={`Actions for ${invite.email}`} busy={working}>
                          <MoreHorizontal size={16} className="ui-icon" aria-hidden />
                        </IconButton>
                      }
                    >
                      <MenuItem onClick={() => resend.mutate(invite)}>Resend</MenuItem>
                      <MenuItem onClick={() => setConfirm({ kind: 'link', invite })}>Copy link</MenuItem>
                      {invite.status === 'pending' && (
                        <MenuItem danger onClick={() => setConfirm({ kind: 'revoke', invite })}>
                          Revoke
                        </MenuItem>
                      )}
                    </Menu>
                  )}
                </td>
              </tr>
            );
          })}
        </tbody>
      </Table>
      <Dialog
        open={confirm !== null}
        onOpenChange={(o) => !o && setConfirm(null)}
        size="sm"
        role="alertdialog"
        title={confirm?.kind === 'revoke' ? 'Revoke this invite?' : 'Copy a new invite link?'}
        description={
          confirm &&
          (confirm.kind === 'revoke'
            ? `The link sent to ${confirm.invite.email} stops working.`
            : confirm.invite.email_status === 'sent'
              ? `This replaces the emailed link: the link already sent to ${confirm.invite.email} stops working.`
              : 'This replaces the earlier link, which stops working.')
        }
        footer={
          <>
            <DialogClose>
              <Button>Cancel</Button>
            </DialogClose>
            <Button
              variant={confirm?.kind === 'revoke' ? 'danger' : 'primary'}
              busy={working}
              onClick={() => {
                if (!confirm) return;
                if (confirm.kind === 'revoke') revoke.mutate(confirm.invite);
                else link.mutate(confirm.invite);
              }}
            >
              {confirm?.kind === 'revoke' ? 'Revoke' : 'Copy new link'}
            </Button>
          </>
        }
      />
      <LinkDialog shown={shownLink} onClose={() => setShownLink(null)} />
    </>
  );
}

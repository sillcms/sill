import { zodResolver } from '@hookform/resolvers/zod';
import { useMutation, useQuery, useQueryClient, useSuspenseQuery } from '@tanstack/react-query';
import { createFileRoute, Link } from '@tanstack/react-router';
import { Blocks, Fingerprint, Lock } from 'lucide-react';
import { useState } from 'react';
import { useForm } from 'react-hook-form';
import { z } from 'zod';
import {
  accountSecurityKeys,
  changePassword,
  oauthGrantsQuery,
  revokeOAuthGrant,
  securityKeys,
  twoFactorStatusQuery,
  type OAuthClientGrant,
} from '../../../account-security';
import { AccountSecurityPage } from '../../../account-security-layout';
import { ApiError, sessionQuery } from '../../../api';
import { applyServerErrors } from '../../../form-errors';
import { showToast } from '../../../toast';
import { tokenKeys } from '../../../users';
import { Badge } from '../../../ui/Badge';
import { Button } from '../../../ui/Button';
import { Field, FormAlert, Input } from '../../../ui/Field';
import { Dialog } from '../../../ui/Overlay';
import { Card, LoadError } from '../../../ui/Page';
import '../../../account.css';

export const Route = createFileRoute('/_app/account/sign-in')({ component: SignInPage });

const PasswordSchema = z.object({
  current_password: z.string().min(1, 'Enter your current password.'),
  new_password: z.string().min(1, 'Enter a new password.'),
  confirm_password: z.string().min(1, 'Repeat the new password.'),
}).refine((v) => v.new_password === v.confirm_password, { path: ['confirm_password'], message: 'The new passwords do not match.' });
type PasswordValues = z.infer<typeof PasswordSchema>;

// Two-step verification and passkeys live on /account/security; this page
// keeps the password and connected apps and links there.
function SignInPage() {
  const { data: profile } = useSuspenseQuery(sessionQuery);
  const twoFactor = useQuery(twoFactorStatusQuery);
  const [passwordOpen, setPasswordOpen] = useState(false);
  // The status is 404 when the server has two-step verification turned off.
  const statusFailed = twoFactor.isError && !(twoFactor.error instanceof ApiError && twoFactor.error.status === 404);
  // data keeps the last good answer after a failed refresh.
  const status = twoFactor.isSuccess ? twoFactor.data : undefined;

  return (
    <AccountSecurityPage profile={profile} title="Password and sign-in" sub={`How ${profile.display_name || profile.name} proves it is you.`}>
      <Card title="Password and two-step verification">
        <div className="security-list account-security-list">
          <div className="security-row credential-row">
            <div className="security-device"><Lock size={20} aria-hidden /><div><strong>Password</strong><small>Used to sign in and confirm sensitive changes.</small></div></div>
            <div className="security-actions"><Button size="sm" onClick={() => setPasswordOpen(true)}>Change password</Button></div>
          </div>
          <div className="security-row credential-row">
            <div className="security-device"><Fingerprint size={20} aria-hidden /><div>
              <strong>Two-step verification and passkeys {status?.enabled && <Badge tone="ok">On</Badge>}</strong>
              <small role={statusFailed ? 'alert' : undefined}>{statusFailed ? 'Could not load the two-step status.' : twoFactor.isPending ? 'Checking status…' : status?.enabled ? `Authenticator app on${status.required ? ' · required for your role' : ''}` : 'Authenticator app off'}</small>
            </div></div>
            <div className="security-actions">
              {statusFailed && <Button size="sm" onClick={() => void twoFactor.refetch()} busy={twoFactor.isFetching}>Try again</Button>}
              <Link className="ui-btn ui-btn-sm" to="/account/security">Manage</Link>
            </div>
          </div>
        </div>
      </Card>
      <ConnectedAppsCard />
      <ChangePasswordDialog open={passwordOpen} onOpenChange={setPasswordOpen} />
    </AccountSecurityPage>
  );
}

function ChangePasswordDialog({ open, onOpenChange }: { open: boolean; onOpenChange: (open: boolean) => void }) {
  const { register, handleSubmit, reset, setError, formState: { errors } } = useForm<PasswordValues>({
    resolver: zodResolver(PasswordSchema),
    defaultValues: { current_password: '', new_password: '', confirm_password: '' },
  });
  const queryClient = useQueryClient();
  // gcTime 0 and reset() keep the passwords out of the mutation cache.
  const save = useMutation({
    mutationFn: (values: PasswordValues) => changePassword(values.current_password, values.new_password),
    gcTime: 0,
    onSuccess: () => {
      reset();
      save.reset();
      onOpenChange(false);
      // The change removes other sessions, passkeys, personal tokens and a
      // pending email change.
      void queryClient.invalidateQueries({ queryKey: securityKeys.sessions });
      void queryClient.invalidateQueries({ queryKey: accountSecurityKeys.passkeys() });
      void queryClient.invalidateQueries({ queryKey: securityKeys.emailChange });
      void queryClient.invalidateQueries({ queryKey: tokenKeys.all });
      showToast('Password changed. Other sessions were signed out.');
    },
    meta: { errorToast: false },
    onError: (err) => {
      applyServerErrors(err, setError, ['current_password', 'new_password']);
      save.reset();
    },
  });
  return (
    <Dialog open={open} onOpenChange={onOpenChange} title="Change password" description="Your other sessions and personal API tokens are removed, and a pending email change is cancelled. Your passkeys are removed too, unless your next sign-in asks for one. This device stays signed in."
      footer={<><Button onClick={() => onOpenChange(false)}>Cancel</Button><Button variant="primary" type="submit" form="change-password" busy={save.isPending}>{save.isPending ? 'Changing…' : 'Change password'}</Button></>}>
      <form id="change-password" className="rd-form" noValidate onSubmit={handleSubmit((values) => save.mutate(values))}>
        <FormAlert errors={errors} />
        <Field label="Current password" error={errors.current_password?.message}><Input type="password" autoComplete="current-password" {...register('current_password')} /></Field>
        <Field label="New password" error={errors.new_password?.message}><Input type="password" autoComplete="new-password" {...register('new_password')} /></Field>
        <Field label="Repeat new password" error={errors.confirm_password?.message}><Input type="password" autoComplete="new-password" {...register('confirm_password')} /></Field>
      </form>
    </Dialog>
  );
}

function ConnectedAppsCard() {
  const queryClient = useQueryClient();
  const grants = useQuery(oauthGrantsQuery);
  const [revoking, setRevoking] = useState<OAuthClientGrant | undefined>();
  const revoke = useMutation({
    mutationFn: (grant: OAuthClientGrant) => revokeOAuthGrant(grant.client_id),
    onSuccess: (_, grant) => {
      showToast(`Disconnected ${grant.name}.`);
      return queryClient.invalidateQueries({ queryKey: securityKeys.oauthGrants });
    },
    onSettled: () => setRevoking(undefined),
  });
  return (
    <Card title="Connected apps" description="Apps you signed in to with this account.">
      {grants.isError && !grants.data ? (
        <LoadError what="connected apps" onRetry={() => void grants.refetch()} />
      ) : grants.isPending ? (
        <span className="pg-skel" />
      ) : grants.data.length === 0 ? (
        <p className="pg-empty">No apps connected.</p>
      ) : (
        <div className="security-list account-security-list">
          {grants.data.map((grant) => (
            <div key={grant.client_id} className="security-row credential-row">
              <div className="security-device"><Blocks size={18} aria-hidden /><div>
                <strong>{grant.name}</strong>
                <small>{grant.scopes.length ? `Can ${grant.scopes.join(', ')}` : 'Full access as you'}</small>
              </div></div>
              <div className="security-actions"><Button size="sm" busy={revoke.isPending} onClick={() => setRevoking(grant)}>Disconnect…</Button></div>
            </div>
          ))}
        </div>
      )}
      <Dialog
        open={revoking !== undefined}
        onOpenChange={(open) => !open && setRevoking(undefined)}
        size="sm"
        role="alertdialog"
        title={`Disconnect ${revoking?.name ?? 'this app'}?`}
        description="Its access stops at once. Connect it again by signing in there."
        footer={<>
          <Button onClick={() => setRevoking(undefined)}>Keep it connected</Button>
          <Button variant="danger" busy={revoke.isPending} onClick={() => revoking && revoke.mutate(revoking)}>Disconnect</Button>
        </>}
      />
    </Card>
  );
}

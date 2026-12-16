import { zodResolver } from '@hookform/resolvers/zod';
import { useMutation, useQuery, useQueryClient, useSuspenseQuery, type UseQueryResult } from '@tanstack/react-query';
import { createFileRoute } from '@tanstack/react-router';
import { Blocks, Fingerprint, Lock } from 'lucide-react';
import { useState } from 'react';
import { useForm } from 'react-hook-form';
import { z } from 'zod';
import {
  beginPasskeyRegistration,
  changePassword,
  deletePasskey,
  disableTwoFactor,
  finishPasskeyRegistration,
  oauthGrantsQuery,
  passkeysQuery,
  regenerateRecoveryCodes,
  revokeOAuthGrant,
  renamePasskey,
  securityKeys,
  twoFactorQuery,
  verifyTwoFactor,
  type OAuthClientGrant,
  type Passkey,
  type TwoFactorEnrollment,
  type TwoFactorStatus,
} from '../../../account-security';
import { AccountSecurityPage } from '../../../account-security-layout';
import { ApiError, errorText, sessionQuery, startTwoFactorEnrollment } from '../../../api';
import { applyServerErrors } from '../../../form-errors';
import { formatDateTime, formatShortDate } from '../../../format';
import { showToast } from '../../../toast';
import { createPasskey } from '../../../webauthn';
import { Badge } from '../../../ui/Badge';
import { Button } from '../../../ui/Button';
import { Field, FormAlert, Input } from '../../../ui/Field';
import { Menu, MenuItem } from '../../../ui/Menu';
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

// The design's QR and key outlines are older lucide glyphs the installed
// lucide-react no longer ships, so their paths are inlined here.
function QrGlyph() {
  return (
    <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <rect x="3" y="3" width="7" height="7" rx="1" />
      <rect x="14" y="3" width="7" height="7" rx="1" />
      <rect x="3" y="14" width="7" height="7" rx="1" />
      <path d="M14 14h3v3h-3zM20 14v.01M14 20h.01M17 20h4v-3" />
    </svg>
  );
}

function KeyGlyph() {
  return (
    <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <circle cx="7.5" cy="15.5" r="4.5" />
      <path d="m10.7 12.3 9.8-9.8M17 6l3 3M14 9l2 2" />
    </svg>
  );
}

function SignInPage() {
  const { data: profile } = useSuspenseQuery(sessionQuery);
  const twoFactor = useQuery(twoFactorQuery);
  const passkeys = useQuery(passkeysQuery);
  const twoFactorUnavailable = twoFactor.error instanceof ApiError && twoFactor.error.status === 404;
  const [passwordOpen, setPasswordOpen] = useState(false);

  return (
    <AccountSecurityPage profile={profile} title="Sign-in and passkeys" sub={`How ${profile.display_name || profile.name} proves it is you.`}>
      <Card title="Password and two-step verification">
        <div className="security-list account-security-list">
          <div className="security-row credential-row">
            <div className="security-device"><Lock size={20} aria-hidden /><div><strong>Password</strong><small>Used to sign in and confirm sensitive changes.</small></div></div>
            <div className="security-actions"><Button size="sm" onClick={() => setPasswordOpen(true)}>Change password</Button></div>
          </div>
          <div className="security-row credential-row">
            <div className="security-device"><QrGlyph /><div>
              <strong>Authenticator app {twoFactor.data?.enabled && <Badge tone="ok">On</Badge>}</strong>
              <small>{twoFactor.isPending ? 'Checking status…' : twoFactorUnavailable ? 'Unavailable on this server' : twoFactor.data?.enabled ? `Enabled${twoFactor.data.required ? ' · required for your role' : ''}` : 'Not enabled'}</small>
            </div></div>
            <div className="security-actions"><TwoFactorControls status={twoFactor.data} loading={twoFactor.isPending} unavailable={twoFactorUnavailable || (twoFactor.isError && !twoFactor.data)} /></div>
          </div>
          <div className="security-row credential-row">
            <div className="security-device"><KeyGlyph /><div>
              <strong>Recovery codes</strong>
              <small>{twoFactor.data ? `${twoFactor.data.recovery_codes_remaining} left` : 'Shown after two-step verification is on'}</small>
            </div></div>
            <div className="security-actions"><RecoveryCodesControl enabled={twoFactor.data?.enabled ?? false} /></div>
          </div>
        </div>
      </Card>
      <PasskeysCard passkeys={passkeys} />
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
  const save = useMutation({
    mutationFn: (values: PasswordValues) => changePassword(values.current_password, values.new_password),
    onSuccess: () => {
      reset();
      onOpenChange(false);
      showToast('Password changed. Other sessions were signed out.');
    },
    onError: (err) => applyServerErrors(err, setError, ['current_password', 'new_password']),
  });
  return (
    <Dialog open={open} onOpenChange={onOpenChange} title="Change password" description="Your other sessions, passkeys and personal API tokens are removed. This device stays signed in."
      footer={<><Button onClick={() => onOpenChange(false)}>Cancel</Button><Button variant="primary" type="submit" form="change-password" disabled={save.isPending}>{save.isPending ? 'Changing…' : 'Change password'}</Button></>}>
      <form id="change-password" className="rd-form" noValidate onSubmit={handleSubmit((values) => save.mutate(values))}>
        <FormAlert errors={errors} />
        <Field label="Current password" error={errors.current_password?.message}><Input type="password" autoComplete="current-password" {...register('current_password')} /></Field>
        <Field label="New password" error={errors.new_password?.message}><Input type="password" autoComplete="new-password" {...register('new_password')} /></Field>
        <Field label="Repeat new password" error={errors.confirm_password?.message}><Input type="password" autoComplete="new-password" {...register('confirm_password')} /></Field>
      </form>
    </Dialog>
  );
}

function TwoFactorControls({ status, loading, unavailable }: { status: TwoFactorStatus | undefined; loading: boolean; unavailable: boolean }) {
  const queryClient = useQueryClient();
  const [passwordAction, setPasswordAction] = useState<'enable' | 'disable' | undefined>();
  const [enrollment, setEnrollment] = useState<TwoFactorEnrollment | undefined>();
  const start = useMutation({
    mutationFn: startTwoFactorEnrollment,
    onSuccess: (data) => { setPasswordAction(undefined); setEnrollment(data); },
    meta: { errorMessage: 'Could not start two-step verification.' },
  });
  const disable = useMutation({
    mutationFn: disableTwoFactor,
    onSuccess: () => {
      setPasswordAction(undefined);
      showToast('Two-step verification is off.');
      return queryClient.invalidateQueries({ queryKey: securityKeys.twoFactor });
    },
    meta: { errorMessage: 'Could not turn off two-step verification.' },
  });
  return (
    <>
      {status?.enabled ? (
        <Button size="sm" disabled={status.required} title={status.required ? 'Required for your role' : undefined} onClick={() => setPasswordAction('disable')}>Turn off</Button>
      ) : (
        <Button size="sm" disabled={loading || unavailable} title={unavailable ? 'Unavailable on this server' : undefined} onClick={() => setPasswordAction('enable')}>Set up</Button>
      )}
      <PasswordPrompt
        open={passwordAction !== undefined}
        title={passwordAction === 'disable' ? 'Turn off two-step verification?' : 'Set up two-step verification'}
        description="Confirm your current password to continue."
        pending={start.isPending || disable.isPending}
        onClose={() => setPasswordAction(undefined)}
        onSubmit={(password) => passwordAction === 'disable' ? disable.mutate(password) : start.mutate(password)}
      />
      <EnrollmentDialog enrollment={enrollment} onClose={() => setEnrollment(undefined)} />
    </>
  );
}

function EnrollmentDialog({ enrollment, onClose }: { enrollment: TwoFactorEnrollment | undefined; onClose: () => void }) {
  const queryClient = useQueryClient();
  const [code, setCode] = useState('');
  const verify = useMutation({
    mutationFn: verifyTwoFactor,
    onSuccess: () => {
      showToast('Two-step verification is on.');
      onClose();
      return queryClient.invalidateQueries({ queryKey: securityKeys.twoFactor });
    },
    meta: { errorMessage: 'The code did not match. Try again.' },
  });
  return (
    <Dialog open={enrollment !== undefined} onOpenChange={(open) => !open && onClose()} title="Set up your authenticator"
      description="Scan the setup URI with your authenticator app, save the recovery codes, then enter its six-digit code."
      footer={<><Button onClick={onClose}>Cancel</Button><Button variant="primary" disabled={code.trim().length !== 6 || verify.isPending} onClick={() => verify.mutate(code.trim())}>{verify.isPending ? 'Checking…' : 'Turn on'}</Button></>}>
      {enrollment && (
        <div className="rd-form">
          <Field label="Setup URI"><Input className="ui-mono" readOnly value={enrollment.uri} onFocus={(e) => e.currentTarget.select()} /></Field>
          <div><strong>Recovery codes</strong><ul className="security-codes">{enrollment.recovery_codes.map((code) => <li key={code}><code>{code}</code></li>)}</ul></div>
          <Field label="Authenticator code"><Input inputMode="numeric" autoComplete="one-time-code" maxLength={6} value={code} onChange={(e) => setCode(e.target.value)} /></Field>
        </div>
      )}
    </Dialog>
  );
}

function RecoveryCodesControl({ enabled }: { enabled: boolean }) {
  const [open, setOpen] = useState(false);
  const [codes, setCodes] = useState<string[] | undefined>();
  const make = useMutation({
    mutationFn: regenerateRecoveryCodes,
    onSuccess: (next) => { setOpen(false); setCodes(next); },
    meta: { errorMessage: 'Could not make new recovery codes.' },
  });
  return (
    <>
      <Button size="sm" disabled={!enabled} onClick={() => setOpen(true)}>Make new codes…</Button>
      <PasswordPrompt open={open} title="Make new recovery codes?" description="Old recovery codes stop working. Confirm your current password." pending={make.isPending} onClose={() => setOpen(false)} onSubmit={(password) => make.mutate(password)} />
      <Dialog open={codes !== undefined} onOpenChange={(open) => !open && setCodes(undefined)} title="Save your recovery codes" description="These codes are shown once. Store them somewhere safe."
        footer={<Button variant="primary" onClick={() => setCodes(undefined)}>Done</Button>}>
        <ul className="security-codes">{codes?.map((code) => <li key={code}><code>{code}</code></li>)}</ul>
      </Dialog>
    </>
  );
}

function PasswordPrompt({ open, title, description, pending, onClose, onSubmit }: { open: boolean; title: string; description: string; pending: boolean; onClose: () => void; onSubmit: (password: string) => void }) {
  const [password, setPassword] = useState('');
  return (
    <Dialog open={open} onOpenChange={(next) => { if (!next) { setPassword(''); onClose(); } }} title={title} description={description}
      footer={<><Button onClick={onClose}>Cancel</Button><Button variant="primary" disabled={!password || pending} onClick={() => onSubmit(password)}>{pending ? 'Checking…' : 'Continue'}</Button></>}>
      <Field label="Current password"><Input type="password" autoComplete="current-password" value={password} onChange={(e) => setPassword(e.target.value)} /></Field>
    </Dialog>
  );
}

function PasskeysCard({ passkeys }: { passkeys: UseQueryResult<Passkey[]> }) {
  const queryClient = useQueryClient();
  const [renaming, setRenaming] = useState<Passkey | undefined>();
  const [deleting, setDeleting] = useState<Passkey | undefined>();
  const rename = useMutation({
    mutationFn: ({ id, name }: { id: string; name: string }) => renamePasskey(id, name),
    onSuccess: () => { setRenaming(undefined); return queryClient.invalidateQueries({ queryKey: securityKeys.passkeys }); },
    meta: { errorMessage: 'Could not rename the passkey.' },
  });
  const remove = useMutation({
    mutationFn: ({ id, password }: { id: string; password: string }) => deletePasskey(id, password),
    onSuccess: () => { setDeleting(undefined); showToast('Passkey removed.'); return queryClient.invalidateQueries({ queryKey: securityKeys.passkeys }); },
    meta: { errorMessage: 'Could not remove the passkey.' },
  });
  return (
    <Card title="Passkeys" description="Sign in with a fingerprint, face or security key." actions={passkeys.data && <AddPasskeyControl />}>
      {passkeys.isError && !passkeys.data ? (
        passkeys.error instanceof ApiError && passkeys.error.status === 404
          ? <p className="pg-empty">Passkeys are not enabled on this server.</p>
          : <LoadError what="your passkeys" onRetry={() => void passkeys.refetch()} />
      ) :
       passkeys.isPending ? [0, 1].map((i) => <span key={i} className="pg-skel" />) :
       passkeys.data.length === 0 ? <p className="pg-empty">No passkeys yet.</p> : (
        <div className="security-list account-security-list">
          {passkeys.data.map((key) => (
            <div key={key.id} className="security-row passkey-row">
              <div className="security-device"><Fingerprint size={20} aria-hidden /><div><strong>{key.name}</strong><small>Added {formatShortDate(key.created_at)}{key.transports.length ? ` · ${key.transports.join(', ')}` : ''}</small></div></div>
              <span className="security-meta">{key.last_used_at ? `Last used ${formatDateTime(key.last_used_at)}` : 'Not used yet'}</span>
              <div className="security-actions">
                <Menu trigger={<Button size="sm">Actions</Button>} label={`Actions for ${key.name}`}>
                  <MenuItem onClick={() => setRenaming(key)}>Rename</MenuItem>
                  <MenuItem danger onClick={() => setDeleting(key)}>Remove passkey…</MenuItem>
                </Menu>
              </div>
            </div>
          ))}
        </div>
      )}
      <RenamePasskeyDialog passkey={renaming} pending={rename.isPending} onClose={() => setRenaming(undefined)} onSubmit={(name) => renaming && rename.mutate({ id: renaming.id, name })} />
      <PasswordPrompt open={deleting !== undefined} title={`Remove ${deleting?.name ?? 'passkey'}?`} description="Confirm your current password. You can add the passkey again later." pending={remove.isPending} onClose={() => setDeleting(undefined)} onSubmit={(password) => deleting && remove.mutate({ id: deleting.id, password })} />
    </Card>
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
              <div className="security-actions"><Button size="sm" disabled={revoke.isPending} onClick={() => setRevoking(grant)}>Disconnect…</Button></div>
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
          <Button variant="danger" disabled={revoke.isPending} onClick={() => revoking && revoke.mutate(revoking)}>Disconnect</Button>
        </>}
      />
    </Card>
  );
}

function AddPasskeyControl() {
  const queryClient = useQueryClient();
  const [open, setOpen] = useState(false);
  const [name, setName] = useState('');
  const [password, setPassword] = useState('');
  const [error, setError] = useState('');
  const register = useMutation({
    mutationFn: async () => {
      const options = await beginPasskeyRegistration(password);
      const credential = await createPasskey(options);
      return finishPasskeyRegistration(name.trim(), credential);
    },
    onSuccess: () => {
      setOpen(false);
      setName('');
      setPassword('');
      setError('');
      showToast('Passkey added.');
      return queryClient.invalidateQueries({ queryKey: securityKeys.passkeys });
    },
    onError: (err) => setError(err instanceof ApiError && err.status === 401 ? 'The password did not match.' : errorText(err)),
  });
  return (
    <>
      <Button size="sm" onClick={() => setOpen(true)}>Add passkey</Button>
      <Dialog open={open} onOpenChange={(next) => { setOpen(next); if (!next) setError(''); }} title="Add a passkey"
        description="Your device asks for a fingerprint, face or security key."
        footer={<><Button onClick={() => setOpen(false)} disabled={register.isPending}>Cancel</Button><Button variant="primary" disabled={!name.trim() || !password || register.isPending} onClick={() => { setError(''); register.mutate(); }}>{register.isPending ? 'Waiting for device…' : 'Add passkey'}</Button></>}>
        <div className="rd-form">
          {error && <p role="alert" className="pg-alert">{error}</p>}
          <Field label="Passkey name"><Input value={name} maxLength={100} placeholder="This laptop" onChange={(e) => setName(e.target.value)} /></Field>
          <Field label="Current password"><Input type="password" autoComplete="current-password" value={password} onChange={(e) => setPassword(e.target.value)} /></Field>
        </div>
      </Dialog>
    </>
  );
}

function RenamePasskeyDialog({ passkey, pending, onClose, onSubmit }: { passkey: Passkey | undefined; pending: boolean; onClose: () => void; onSubmit: (name: string) => void }) {
  const [name, setName] = useState('');
  return (
    <Dialog open={passkey !== undefined} onOpenChange={(open) => { if (!open) { setName(''); onClose(); } }} title="Rename passkey"
      footer={<><Button onClick={onClose}>Cancel</Button><Button variant="primary" disabled={pending} onClick={() => onSubmit(name.trim() || passkey?.name || 'Passkey')}>{pending ? 'Saving…' : 'Save'}</Button></>}>
      <Field label="Passkey name"><Input key={passkey?.id} defaultValue={passkey?.name} maxLength={100} onChange={(e) => setName(e.target.value)} /></Field>
    </Dialog>
  );
}

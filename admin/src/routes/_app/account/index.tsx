import { zodResolver } from '@hookform/resolvers/zod';
import { useMutation, useQueryClient, useSuspenseQuery } from '@tanstack/react-query';
import { createFileRoute, Link, useBlocker, useNavigate } from '@tanstack/react-router';
import { useState } from 'react';
import { useForm } from 'react-hook-form';
import { ProfileSchema, profileValues, type ProfileValues, saveProfile } from '../../../account';
import { AccountSecurityPage } from '../../../account-security-layout';
import {
  cancelEmailChange,
  deleteAccount,
  emailChangeQuery,
  requestEmailChange,
  resendEmailChange,
  securityKeys,
} from '../../../account-security';
import { api, ApiError, type Profile, sessionQuery } from '../../../api';
import { formatDateTime } from '../../../format';
import { can } from '../../../capabilities';
import { MediaPicker } from '../../../editor/MediaPicker';
import { applyServerErrors } from '../../../form-errors';
import { updateTheme } from '../../../appearance';
import { Segmented } from '../../../ui/Choice';
import { showToast } from '../../../toast';
import { Avatar } from '../../../ui/Avatar';
import { Badge } from '../../../ui/Badge';
import { Button } from '../../../ui/Button';
import { Field, FormAlert, Input } from '../../../ui/Field';
import { Dialog } from '../../../ui/Overlay';
import { ROLES } from '../../../users';
import '../../../account.css';
import '../../../editor/editor.css';

export const Route = createFileRoute('/_app/account/')({ component: AccountPage });

function AccountPage() {
  const { data: profile } = useSuspenseQuery(sessionQuery);
  const queryClient = useQueryClient();
  const [picking, setPicking] = useState(false);
  const { register, handleSubmit, reset, setError, formState: { errors, isDirty, isSubmitting } } = useForm<ProfileValues>({
    resolver: zodResolver(ProfileSchema), defaultValues: profileValues(profile),
  });
  const blocker = useBlocker({
    shouldBlockFn: ({ current, next }) => isDirty && current.pathname !== next.pathname,
    enableBeforeUnload: () => isDirty,
    withResolver: true,
  });
  const theme = useMutation({
    mutationFn: updateTheme,
    onSuccess: (saved) => {
      queryClient.setQueryData(sessionQuery.queryKey, saved);
      return queryClient.invalidateQueries({ queryKey: sessionQuery.queryKey, exact: true });
    },
    meta: { errorMessage: 'Could not save your appearance preference.' },
  });
  const photo = useMutation({
    mutationFn: async (id: string | null) => (await api<{ data: Profile }>('/session/avatar', {
      method: id ? 'PUT' : 'DELETE', ...(id && { body: JSON.stringify({ media_id: id }) }),
    })).data,
    onSuccess: (saved) => {
      queryClient.setQueryData(sessionQuery.queryKey, saved);
      showToast('Profile photo updated.');
    },
    meta: { errorMessage: 'Could not update your profile photo.' },
  });

  return <AccountSecurityPage profile={profile} className="account-page" title="Your profile" sub="Your identity and preferences on this site." actions={
    <Button variant="primary" type="submit" form="account-profile" disabled={!isDirty || isSubmitting || photo.isPending}>
      {isSubmitting ? 'Saving…' : 'Save profile'}
    </Button>
  }>
    <div className="account-grid">
      <form id="account-profile" className="account-section rd-form" noValidate onSubmit={handleSubmit(async (values) => {
        try {
          const saved = await saveProfile(values);
          queryClient.setQueryData(sessionQuery.queryKey, saved);
          reset(profileValues(saved));
          showToast('Profile saved.');
        } catch (err) { applyServerErrors(err, setError, ['name', 'display_name', 'time_zone']); }
      })}>
        <h2>Personal details</h2>
        <FormAlert errors={errors} />
        <fieldset className="account-fields" disabled={isSubmitting} aria-label="Personal details">
        <Field label="Name" error={errors.name?.message}><Input autoComplete="name" maxLength={200} {...register('name')} /></Field>
        <Field label="Display name" description="Optional. Leave empty to use your name." error={errors.display_name?.message}>
          <Input autoComplete="nickname" maxLength={200} {...register('display_name')} />
        </Field>
        <Field label="Email" description={profile.email_managed_by ? `Managed by ${profile.email_managed_by}.` : 'Your current sign-in email address.'}>
          <Input type="email" value={profile.email} readOnly autoComplete="email" />
        </Field>
        {!profile.email_managed_by && <EmailChangeControl />}
        <Field label="Time zone" description="An IANA time zone, such as Europe/London. Leave empty to follow your browser." error={errors.time_zone?.message}>
          <Input placeholder={Intl.DateTimeFormat().resolvedOptions().timeZone} autoComplete="off" {...register('time_zone')} />
        </Field>
        </fieldset>
        <p className="ui-help" role="status">{isDirty ? 'You have unsaved profile changes.' : 'Your profile is saved.'}</p>
      </form>
      <aside className="account-aside" aria-label="Profile preferences">
        <section className="account-section">
          <h2>Profile photo</h2>
          <div className="account-identity"><Avatar name={profile.name} {...(profile.avatar_url ? { src: profile.avatar_url } : {})} size="xl" /><div><strong><bdi>{profile.display_name || profile.name}</bdi></strong><Badge>{ROLES[profile.role].label}</Badge></div></div>
          <div className="account-actions">
            {can(profile.role, 'media:upload') && <Button disabled={photo.isPending || isSubmitting} onClick={() => setPicking(true)}>Choose photo</Button>}
            {profile.avatar_media_id && <Button disabled={photo.isPending || isSubmitting} onClick={() => photo.mutate(null)}>Remove photo</Button>}
          </div>
          <p className="ui-help">Your initials appear when no photo is set.</p>
        </section>
        <section className="account-section"><h2>Appearance</h2><p className="ui-help">Applied immediately and saved to your account.</p><Segmented label="Profile appearance" value={profile.theme} disabled={theme.isPending || isSubmitting} options={[{ value: 'light', label: 'Light' }, { value: 'dark', label: 'Dark' }, { value: 'system', label: 'System' }]} onValueChange={(value) => { if (value === 'light' || value === 'dark' || value === 'system') theme.mutate(value); }} /></section>
        <section className="account-section"><h2>Account</h2><div className="account-links"><Link to="/account/sign-in">Sign-in and passkeys</Link><Link to="/account/sessions">Sessions</Link><Link to="/account/login-history">Login history</Link><Link to="/tokens">Manage your API tokens</Link></div></section>
        <DeleteAccountSection />
      </aside>
    </div>
    <MediaPicker open={picking} onOpenChange={setPicking} title="Choose a profile photo" onPick={(media) => photo.mutate(media.id)} />
    <Dialog open={blocker.status === 'blocked'} onOpenChange={(open) => { if (!open && blocker.status === 'blocked') blocker.reset(); }} role="alertdialog" title="Leave without saving?" description="Your profile changes have not been saved." footer={<>
      <Button onClick={() => blocker.status === 'blocked' && blocker.reset()}>Stay</Button>
      <Button onClick={() => blocker.status === 'blocked' && blocker.proceed()}>Leave without saving</Button>
    </>} />
  </AccountSecurityPage>;
}

function EmailChangeControl() {
  const queryClient = useQueryClient();
  const pending = useSuspenseQuery(emailChangeQuery);
  const [changing, setChanging] = useState(false);
  const [confirmCancel, setConfirmCancel] = useState(false);
  const resend = useMutation({
    mutationFn: resendEmailChange,
    onSuccess: (change) => {
      queryClient.setQueryData(securityKeys.emailChange, change);
      showToast('Confirmation email sent again.');
    },
    meta: { errorMessage: 'Could not resend the confirmation email.' },
  });
  const cancel = useMutation({
    mutationFn: cancelEmailChange,
    onSuccess: () => {
      queryClient.setQueryData(securityKeys.emailChange, null);
      showToast('Email change cancelled.');
    },
    onSettled: () => setConfirmCancel(false),
  });
  const change = pending.data;
  if (change) {
    return (
      <div className="account-pending" role="status">
        <p>
          A confirmation link was sent to <strong>{change.new_email}</strong>. Your sign-in email
          changes once you open it. The link expires {formatDateTime(change.expires_at)}.
        </p>
        <div className="account-actions">
          <Button size="sm" disabled={resend.isPending} onClick={() => resend.mutate()}>Resend email</Button>
          <Button size="sm" disabled={cancel.isPending} onClick={() => setConfirmCancel(true)}>Cancel change</Button>
        </div>
        <Dialog
          open={confirmCancel}
          onOpenChange={setConfirmCancel}
          size="sm"
          role="alertdialog"
          title="Cancel the email change?"
          description={`The link sent to ${change.new_email} stops working.`}
          footer={<>
            <Button onClick={() => setConfirmCancel(false)}>Keep the change</Button>
            <Button variant="danger" disabled={cancel.isPending} onClick={() => cancel.mutate()}>Cancel change</Button>
          </>}
        />
      </div>
    );
  }
  return (
    <>
      <Button onClick={() => setChanging(true)}>Change email</Button>
      {changing && <ChangeEmailDialog onClose={() => setChanging(false)} />}
    </>
  );
}

function ChangeEmailDialog({ onClose }: { onClose: () => void }) {
  const queryClient = useQueryClient();
  const [newEmail, setNewEmail] = useState('');
  const [password, setPassword] = useState('');
  const [formError, setFormError] = useState<string | null>(null);
  const request = useMutation({
    mutationFn: () => requestEmailChange(newEmail.trim(), password),
    onSuccess: (change) => {
      queryClient.setQueryData(securityKeys.emailChange, change);
      onClose();
      showToast('Confirmation email sent. Open it to finish the change.');
    },
    onError: (err) => {
      setFormError(err instanceof ApiError && err.status === 503
        ? 'Email delivery is not configured on this server.'
        : err instanceof ApiError && (err.status === 401 || err.status === 403)
          ? 'That password is not right.'
          : 'Could not request the email change.');
    },
    meta: { errorToast: false },
  });
  const invalid = !/^[^@\s]+@[^@\s]+\.[^@\s]+$/.test(newEmail.trim());
  return (
    <Dialog
      open
      onOpenChange={(open) => !open && onClose()}
      title="Change your email"
      description="We email a confirmation link to the new address. Your sign-in email changes once you open it."
      footer={<>
        <Button onClick={onClose}>Cancel</Button>
        <Button variant="primary" disabled={request.isPending || invalid || !password} onClick={() => request.mutate()}>
          Send confirmation
        </Button>
      </>}
    >
      {formError && <p role="alert" className="pg-alert">{formError}</p>}
      <Field label="New email"><Input type="email" autoComplete="email" value={newEmail} onChange={(e) => setNewEmail(e.target.value)} /></Field>
      <Field label="Current password" description="Needed to confirm it is you."><Input type="password" autoComplete="current-password" value={password} onChange={(e) => setPassword(e.target.value)} /></Field>
    </Dialog>
  );
}

function DeleteAccountSection() {
  const navigate = useNavigate();
  const [open, setOpen] = useState(false);
  const [password, setPassword] = useState('');
  const [formError, setFormError] = useState<string | null>(null);
  const del = useMutation({
    mutationFn: () => deleteAccount(password),
    onSuccess: () => void navigate({ to: '/login' }),
    onError: (err) => {
      setFormError(err instanceof ApiError && (err.status === 401 || err.status === 403)
        ? 'That password is not right.'
        : 'Could not delete your account.');
    },
    meta: { errorToast: false },
  });
  return (
    <section className="account-section account-danger">
      <h2>Delete account</h2>
      <p className="ui-help">Removes your sign-in, sessions and tokens. Content you made stays with the site.</p>
      <Button variant="danger" onClick={() => { setPassword(''); setFormError(null); setOpen(true); }}>Delete my account…</Button>
      <Dialog
        open={open}
        onOpenChange={setOpen}
        role="alertdialog"
        title="Delete your account?"
        description="This signs you out everywhere and cannot be undone."
        footer={<>
          <Button onClick={() => setOpen(false)}>Keep my account</Button>
          <Button variant="danger" disabled={del.isPending || !password} onClick={() => del.mutate()}>Delete account</Button>
        </>}
      >
        {formError && <p role="alert" className="pg-alert">{formError}</p>}
        <Field label="Current password"><Input type="password" autoComplete="current-password" value={password} onChange={(e) => setPassword(e.target.value)} /></Field>
      </Dialog>
    </section>
  );
}

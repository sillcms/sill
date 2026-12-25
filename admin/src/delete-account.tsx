import { useMutation, useQueryClient } from '@tanstack/react-query';
import { useNavigate } from '@tanstack/react-router';
import { useState } from 'react';
import { deleteAccount } from './account-security';
import { ApiError } from './api';
import { leaveAfterSignOut } from './auth';
import { Button } from './ui/Button';
import { Field, Input } from './ui/Field';
import { Dialog } from './ui/Overlay';
import './account.css';

export function DeleteAccountSection() {
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const [open, setOpen] = useState(false);
  const [password, setPassword] = useState('');
  const [formError, setFormError] = useState<string | null>(null);
  const show = (next: boolean) => {
    setPassword('');
    setFormError(null);
    setOpen(next);
  };
  // The password travels as a variable, which gcTime 0 and reset() keep out of
  // the mutation cache; in a closure it would stay with the mutation's options.
  const del = useMutation({
    mutationFn: (currentPassword: string) => deleteAccount(currentPassword),
    gcTime: 0,
    // The account is gone, so the cache and any unsaved-changes guard on
    // the profile form must not keep the page.
    onSuccess: () => leaveAfterSignOut((opts) => navigate(opts), () => queryClient.clear()),
    onError: (err) => {
      setFormError(err instanceof ApiError && (err.status === 401 || err.status === 403)
        ? 'That password is not right.'
        : err instanceof ApiError && err.status < 500
          ? err.message
          : 'Could not delete your account.');
    },
    onSettled: () => {
      del.reset();
    },
    meta: { errorToast: false },
  });
  return (
    <section className="account-section account-danger">
      <h2>Delete account</h2>
      <p className="ui-help">Removes your sign-in, sessions and tokens. Content you made stays with the site.</p>
      <Button variant="danger" onClick={() => show(true)}>Delete my account…</Button>
      <Dialog
        open={open}
        onOpenChange={show}
        role="alertdialog"
        title="Delete your account?"
        description="This signs you out everywhere and cannot be undone."
        footer={<>
          <Button onClick={() => show(false)}>Keep my account</Button>
          <Button variant="danger" busy={del.isPending} disabled={!password} onClick={() => del.mutate(password)}>Delete account</Button>
        </>}
      >
        {formError && <p role="alert" className="pg-alert">{formError}</p>}
        <Field label="Current password"><Input type="password" autoComplete="current-password" value={password} onChange={(e) => setPassword(e.target.value)} /></Field>
      </Dialog>
    </section>
  );
}

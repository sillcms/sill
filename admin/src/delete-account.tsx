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
  const del = useMutation({
    mutationFn: () => deleteAccount(password),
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

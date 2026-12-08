import { useMutation } from '@tanstack/react-query';
import { createFileRoute, Link } from '@tanstack/react-router';
import { type FormEvent, useState } from 'react';
import { ApiError, resetPassword } from '../api';

export const Route = createFileRoute('/reset-password')({
  component: ResetPasswordPage,
});

// The token arrives in the URL fragment (#token=...), which browsers never
// send to a server.
function tokenFromHash() {
  return new URLSearchParams(window.location.hash.slice(1)).get('token') ?? '';
}

function ResetPasswordPage() {
  const [token] = useState(tokenFromHash);
  const [password, setPassword] = useState('');
  const [confirm, setConfirm] = useState('');
  const [mismatch, setMismatch] = useState(false);
  const reset = useMutation({ mutationFn: () => resetPassword(token, password), meta: { errorToast: false } });

  function onSubmit(e: FormEvent) {
    e.preventDefault();
    setMismatch(password !== confirm);
    if (password === confirm) reset.mutate();
  }

  if (reset.isSuccess) {
    return (
      <main className="auth-page">
        <div className="auth-form" role="status">
          <h1>Password saved</h1>
          <p>
            You can now <Link to="/login">log in</Link> with your new password.
          </p>
        </div>
      </main>
    );
  }

  const apiError = reset.error instanceof ApiError ? reset.error : null;
  const error = !token
    ? 'This page needs the reset link from your administrator.'
    : mismatch
      ? 'The two passwords do not match.'
      : apiError
        ? apiError.message
        : reset.error
          ? 'Could not reach the server.'
          : '';
  const passwordInvalid = mismatch || apiError?.field === 'password';

  return (
    <main className="auth-page">
      <form className="auth-form" onSubmit={onSubmit} aria-labelledby="reset-title" noValidate>
        <h1 id="reset-title">Choose a new password</h1>
        <div role="alert" id="reset-error" className="form-error">
          {error}
        </div>
        <label htmlFor="new-password">New password</label>
        <input
          id="new-password"
          type="password"
          autoComplete="new-password"
          required
          minLength={12}
          maxLength={72}
          value={password}
          onChange={(e) => setPassword(e.target.value)}
          aria-invalid={passwordInvalid || undefined}
          aria-describedby="password-hint reset-error"
        />
        <p id="password-hint" className="hint">
          12 to 72 characters.
        </p>
        <label htmlFor="confirm-password">Repeat the new password</label>
        <input
          id="confirm-password"
          type="password"
          autoComplete="new-password"
          required
          value={confirm}
          onChange={(e) => setConfirm(e.target.value)}
          aria-invalid={mismatch || undefined}
          aria-describedby="reset-error"
        />
        <button type="submit" disabled={!token || reset.isPending}>
          {reset.isPending ? 'Saving…' : 'Save password'}
        </button>
      </form>
    </main>
  );
}

import { zodResolver } from '@hookform/resolvers/zod';
import { useMutation, useQuery } from '@tanstack/react-query';
import { createFileRoute, Link } from '@tanstack/react-router';
import { useMemo, useState } from 'react';
import { useForm } from 'react-hook-form';
import { z } from 'zod';
import { type PasswordRequirements, passwordRequirementsQuery, resetPassword } from '../api';
import { applyServerErrors } from '../form-errors';

export const Route = createFileRoute('/reset-password')({
  component: ResetPasswordPage,
});

// The token arrives in the URL fragment (#token=...), which browsers never
// send to a server.
function tokenFromHash() {
  return new URLSearchParams(window.location.hash.slice(1)).get('token') ?? '';
}

function resetSchema(requirements: PasswordRequirements) {
  return z
    .object({
      password: z.string(),
      confirm: z.string(),
    })
    .superRefine((values, ctx) => {
      const length = Array.from(values.password).length;
      if (length < requirements.min_length) {
        ctx.addIssue({
          code: 'custom',
          path: ['password'],
          message: `Enter at least ${requirements.min_length} characters.`,
        });
      } else if (length > requirements.max_length) {
        ctx.addIssue({
          code: 'custom',
          path: ['password'],
          message: `Enter at most ${requirements.max_length} characters.`,
        });
      }
      if (values.password !== values.confirm) {
        ctx.addIssue({ code: 'custom', path: ['confirm'], message: 'The two passwords do not match.' });
      }
    });
}

type ResetForm = z.infer<ReturnType<typeof resetSchema>>;
const resetFields = ['password', 'confirm'] as const;

function ResetPasswordPage() {
  const [token] = useState(tokenFromHash);
  const requirements = useQuery(passwordRequirementsQuery);

  if (requirements.isPending) {
    return (
      <main className="auth-page">
        <div className="auth-form">
          <h1>Choose a new password</h1>
          <p>Loading…</p>
        </div>
      </main>
    );
  }
  if (requirements.isError) {
    return (
      <main className="auth-page">
        <div className="auth-form" role="alert">
          <h1>Choose a new password</h1>
          <p>Could not load the password requirements. Try again later.</p>
        </div>
      </main>
    );
  }
  return <ResetPasswordForm token={token} requirements={requirements.data} />;
}

function ResetPasswordForm({ token, requirements }: { token: string; requirements: PasswordRequirements }) {
  const schema = useMemo(() => resetSchema(requirements), [requirements]);
  const {
    register,
    handleSubmit,
    setError,
    formState: { errors },
  } = useForm<ResetForm>({
    resolver: zodResolver(schema),
    defaultValues: { password: '', confirm: '' },
  });
  const reset = useMutation({
    mutationFn: (values: ResetForm) => resetPassword(token, values.password),
    meta: { errorToast: false },
    onError: (err) => applyServerErrors(err, setError, resetFields),
  });

  if (reset.isSuccess) {
    return (
      <main className="auth-page">
        <div className="auth-form" role="status">
          <h1>Password saved</h1>
          <p>
            You can now <Link to="/login">sign in</Link> with your new password.
          </p>
        </div>
      </main>
    );
  }

  const tokenError = token ? '' : 'This page needs the reset link from your administrator.';
  const serverError = errors.root?.server?.message ?? '';

  return (
    <main className="auth-page">
      <form
        className="auth-form"
        onSubmit={handleSubmit(
          (values) => reset.mutate(values),
          () => reset.reset(),
        )}
        aria-labelledby="reset-title"
        noValidate
      >
        <h1 id="reset-title">Choose a new password</h1>
        <div role="alert" id="reset-error" className="form-error">
          {tokenError || serverError}
        </div>
        <div className="auth-field">
          <label htmlFor="new-password">New password</label>
          {/* No maxLength attribute: it would truncate pasted input before validation can report the limit. */}
          <input
            id="new-password"
            type="password"
            autoComplete="new-password"
            required
            minLength={requirements.min_length}
            {...register('password')}
            aria-invalid={errors.password ? true : undefined}
            aria-describedby={`password-hint${errors.password ? ' password-error' : ''}${tokenError || serverError ? ' reset-error' : ''}`}
          />
          <p id="password-hint" className="hint">
            {requirements.min_length} to {requirements.max_length} characters.
          </p>
          {errors.password && (
            <p id="password-error" className="form-error">
              {errors.password.message}
            </p>
          )}
        </div>
        <div className="auth-field">
          <label htmlFor="confirm-password">Repeat the new password</label>
          <input
            id="confirm-password"
            type="password"
            autoComplete="new-password"
            required
            {...register('confirm')}
            aria-invalid={errors.confirm ? true : undefined}
            aria-describedby={errors.confirm ? 'confirm-error' : undefined}
          />
          {errors.confirm && (
            <p id="confirm-error" className="form-error">
              {errors.confirm.message}
            </p>
          )}
        </div>
        <button type="submit" disabled={!token || reset.isPending}>
          {reset.isPending ? 'Saving…' : 'Save password'}
        </button>
      </form>
    </main>
  );
}

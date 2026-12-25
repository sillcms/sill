import { zodResolver } from '@hookform/resolvers/zod';
import { useMutation, useQuery } from '@tanstack/react-query';
import { createFileRoute, Link } from '@tanstack/react-router';
import { useEffect, useMemo, useState } from 'react';
import { useForm } from 'react-hook-form';
import { z } from 'zod';
import { type PasswordRequirements, passwordRequirementsQuery, resetPassword } from '../api';
import { AuthError, AuthLayout, PasswordInput } from '../auth-ui';
import { applyServerErrors } from '../form-errors';
import { clearTokenFragment } from '../users';
import { Button } from '../ui/Button';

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
  useEffect(() => clearTokenFragment(window), []);
  const requirements = useQuery(passwordRequirementsQuery);

  if (requirements.isPending) {
    return (
      <AuthLayout>
        <div className="auth-card">
          <h1>Choose a new password</h1>
          <p className="auth-sub">Loading…</p>
        </div>
      </AuthLayout>
    );
  }
  if (requirements.isError) {
    return (
      <AuthLayout>
        <div className="auth-card" role="alert">
          <h1>Choose a new password</h1>
          <AuthError>Could not load the password requirements. Try again later.</AuthError>
        </div>
      </AuthLayout>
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
  const [saved, setSaved] = useState(false);
  // gcTime 0 and reset() keep the password out of the mutation cache.
  const reset = useMutation({
    mutationFn: (values: ResetForm) => resetPassword(token, values.password),
    gcTime: 0,
    meta: { errorToast: false },
    onSuccess: () => setSaved(true),
    onError: (err) => applyServerErrors(err, setError, resetFields),
    onSettled: () => {
      reset.reset();
    },
  });

  if (saved) {
    return (
      <AuthLayout>
        <div className="auth-card" role="status">
          <h1>Password saved</h1>
          <p className="auth-sub">
            You can now{' '}
            <Link className="auth-link" to="/login">
              sign in
            </Link>{' '}
            with your new password.
          </p>
        </div>
      </AuthLayout>
    );
  }

  const tokenError = token ? '' : 'This page needs the reset link from your administrator.';
  const serverError = errors.root?.server?.message ?? '';

  const passwordInvalid = Boolean(errors.password);
  const confirmInvalid = Boolean(errors.confirm);

  return (
    <AuthLayout>
      <form
        className="auth-card"
        onSubmit={handleSubmit((values) => reset.mutate(values))}
        aria-labelledby="reset-title"
        noValidate
      >
        <div>
          <h1 id="reset-title">Choose a new password</h1>
          <p className="auth-sub">Sill admin</p>
        </div>
        <div role="alert">{(tokenError || serverError) && <AuthError id="reset-error">{tokenError || serverError}</AuthError>}</div>
        <div className="ui-field">
          <label className="ui-label" htmlFor="new-password">
            New password
          </label>
          {/* No maxLength attribute: it would truncate pasted input before validation can report the limit. */}
          <PasswordInput
            id="new-password"
            autoComplete="new-password"
            required
            minLength={requirements.min_length}
            {...register('password')}
            invalid={passwordInvalid}
            toggleLabel="Show new password"
            aria-describedby={`${errors.password ? 'password-error' : 'password-hint'}${tokenError || serverError ? ' reset-error' : ''}`}
          />
          {errors.password ? (
            <AuthError id="password-error">{errors.password.message}</AuthError>
          ) : (
            <p id="password-hint" className="ui-help">
              {requirements.min_length} to {requirements.max_length} characters.
            </p>
          )}
        </div>
        <div className="ui-field">
          <label className="ui-label" htmlFor="confirm-password">
            Repeat the new password
          </label>
          <PasswordInput
            id="confirm-password"
            autoComplete="new-password"
            required
            {...register('confirm')}
            invalid={confirmInvalid}
            toggleLabel="Show repeated new password"
            aria-describedby={errors.confirm ? 'confirm-error' : undefined}
          />
          {errors.confirm && <AuthError id="confirm-error">{errors.confirm.message}</AuthError>}
        </div>
        <Button type="submit" variant="primary" size="lg" className="auth-submit" busy={reset.isPending} disabled={!token}>
          {reset.isPending ? 'Saving…' : 'Save password'}
        </Button>
      </form>
    </AuthLayout>
  );
}

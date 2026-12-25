import { zodResolver } from '@hookform/resolvers/zod';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { createFileRoute, useNavigate } from '@tanstack/react-router';
import { useEffect, useState } from 'react';
import { useForm } from 'react-hook-form';
import { z } from 'zod';
import {
  ApiError,
  errorText,
  login,
  type TwoFactorChallenge,
  type TwoFactorEnrollment,
} from '../api';
import {
  type CodeForm,
  CodeSchema,
  enrollMutation,
  finishSignIn,
  setupKey,
  signInExpired,
  signInTimedOut,
  verifyMutation,
} from '../auth';
import { AuthError, AuthLayout, KeepSignedIn, PasswordInput } from '../auth-ui';
import { browserStorage, pruneExpiredDrafts } from '../editor/draft-store';
import { returnPathParam } from '../return-path';
import { ssoMessage, ssoProviderQuery, ssoStartURL } from '../sso';
import { Button } from '../ui/Button';

export const Route = createFileRoute('/login')({
  // Set by the single sign-on callback: two_factor when a code is still
  // needed, otherwise the reason the sign-in failed. redirect is the page the
  // session guard came from.
  validateSearch: z.object({ sso: z.string().max(40).optional().catch(undefined), redirect: returnPathParam }),
  component: LoginPage,
});

// Sign-in checks only that the fields are filled: the server decides whether a
// password is right, and older accounts may predate the reset-time length rule.
const LoginSchema = z.object({
  email: z.email('Enter your email address.'),
  password: z.string().min(1, 'Enter your password.'),
  keepSignedIn: z.boolean(),
});
type LoginForm = z.infer<typeof LoginSchema>;


function LoginPage() {
  useEffect(() => pruneExpiredDrafts(browserStorage()), []);
  const queryClient = useQueryClient();
  const navigate = useNavigate();
  const { sso, redirect } = Route.useSearch();
  const provider = useQuery(ssoProviderQuery);
  const [challenge, setChallenge] = useState<TwoFactorChallenge | null>(
    sso === 'two_factor' ? { two_factor_required: true, setup_required: false } : null,
  );
  // Derived from the URL so a history step to another ?sso= shows its own
  // reason; a password attempt hides the one it was shown for.
  const [dismissedSso, setDismissedSso] = useState<string>();
  const ssoNotice = sso === dismissedSso ? '' : ssoMessage(sso);
  const [forgotOpen, setForgotOpen] = useState(false);
  const [timedOut, setTimedOut] = useState(false);
  const {
    register,
    handleSubmit,
    getValues,
    setValue,
    watch,
    formState: { errors },
  } = useForm<LoginForm>({
    resolver: zodResolver(LoginSchema),
    defaultValues: { email: '', password: '', keepSignedIn: false },
  });
  const keepSignedIn = watch('keepSignedIn');
  const signedIn = () => void finishSignIn(queryClient, navigate, redirect);
  const signIn = useMutation({
    mutationFn: (values: LoginForm) => login(values.email, values.password, values.keepSignedIn),
    // The variables hold the password; drop them as soon as the page unmounts.
    gcTime: 0,
    meta: { errorToast: false },
    onSuccess: (result) => ('user' in result ? signedIn() : setChallenge(result.challenge)),
  });

  if (challenge) {
    return (
      <TwoStep
        setup={challenge.setup_required}
        password={getValues('password')}
        onDone={signedIn}
        onBack={() => {
          signIn.reset();
          setChallenge(null);
          if (sso) void navigate({ to: '/login', search: { redirect }, replace: true });
        }}
        onExpired={() => {
          signIn.reset();
          setValue('password', '');
          setTimedOut(true);
          setChallenge(null);
          if (sso) void navigate({ to: '/login', search: { redirect }, replace: true });
        }}
      />
    );
  }

  // A failed sign-in marks both inputs: saying which one was wrong would
  // tell an attacker which emails have accounts.
  const serverError = signIn.error ? errorText(signIn.error) : timedOut ? signInTimedOut : '';
  const emailInvalid = Boolean(serverError || errors.email);
  const passwordInvalid = Boolean(serverError || errors.password);

  return (
    <AuthLayout>
      <form
        className="auth-card"
        onSubmit={handleSubmit(
          (values) => {
            setTimedOut(false);
            setDismissedSso(sso);
            signIn.mutate(values);
          },
          () => {
            setTimedOut(false);
            signIn.reset();
          },
        )}
        aria-labelledby="login-title"
        noValidate
      >
        <div>
          <h1 id="login-title">Sign in</h1>
          <p className="auth-sub">Sill admin</p>
        </div>
        <div role="alert">
          {serverError ? (
            <AuthError id="login-error">{serverError}</AuthError>
          ) : (
            ssoNotice && <AuthError>{ssoNotice}</AuthError>
          )}
        </div>
        <div className="ui-field">
          <label className="ui-label" htmlFor="email">
            Email
          </label>
          <input
            id="email"
            className="ui-inp"
            type="email"
            autoComplete="username"
            required
            {...register('email')}
            {...(emailInvalid && { 'data-invalid': '' })}
            aria-invalid={emailInvalid || undefined}
            aria-describedby={serverError ? 'login-error' : errors.email ? 'email-error' : undefined}
          />
          {errors.email && <AuthError id="email-error">{errors.email.message}</AuthError>}
        </div>
        <div className="ui-field">
          <div className="auth-label-row">
            <label className="ui-label" htmlFor="password">
              Password
            </label>
            <button
              type="button"
              className="auth-link"
              aria-expanded={forgotOpen}
              aria-controls="forgot-hint"
              onClick={() => setForgotOpen((o) => !o)}
            >
              Forgot password?
            </button>
          </div>
          <PasswordInput
            id="password"
            autoComplete="current-password"
            required
            {...register('password')}
            invalid={passwordInvalid}
            aria-describedby={serverError ? 'login-error' : errors.password ? 'password-error' : undefined}
          />
          {errors.password && <AuthError id="password-error">{errors.password.message}</AuthError>}
          <p id="forgot-hint" className="ui-help" hidden={!forgotOpen}>
            Ask an administrator for a reset link.
          </p>
        </div>
        <KeepSignedIn checked={keepSignedIn} onCheckedChange={(checked) => setValue('keepSignedIn', checked)} />
        <Button type="submit" variant="primary" size="lg" className="auth-submit" disabled={signIn.isPending}>
          {signIn.isPending ? 'Signing in…' : 'Sign in'}
        </Button>
        {provider.data?.enabled && (
          <>
            <p className="auth-or">or</p>
            <a className="ui-btn ui-btn-lg auth-submit auth-sso" href={ssoStartURL(redirect, keepSignedIn)}>
              Sign in with {provider.data.name}
            </a>
          </>
        )}
      </form>
    </AuthLayout>
  );
}

// The second step after a correct password. With `setup`, the user's role
// requires two-step verification they have not set up yet: the pending
// session may start enrollment, and the first code both enables it and signs in.
function TwoStep({
  setup,
  password,
  onDone,
  onBack,
  onExpired,
}: {
  setup: boolean;
  password: string;
  onDone: () => void;
  onBack: () => void;
  onExpired: () => void;
}) {
  const enrollment = useMutation(enrollMutation);
  // The setup key and recovery codes live in component state only, so they go
  // when the screen does; the mutation is reset as soon as they are copied.
  const [enrolled, setEnrolled] = useState<TwoFactorEnrollment | null>(null);
  const {
    register,
    handleSubmit,
    reset: resetForm,
    watch,
    formState: { errors },
  } = useForm<CodeForm>({
    resolver: zodResolver(CodeSchema),
    defaultValues: { code: '', recovery: false },
  });
  const recovery = watch('recovery');
  const verify = useMutation(verifyMutation);
  const onError = (err: Error) => {
    if (signInExpired(err)) onExpired();
  };

  // The server's 401 text is terse; a wrong code is the usual cause, and an
  // expired sign-in never gets here because it goes back to the password.
  const serverError =
    verify.error instanceof ApiError && verify.error.status === 401
      ? recovery
        ? 'That recovery code did not work. Check it and try again.'
        : 'That code did not work. Try the newest code from your app.'
      : verify.error
        ? errorText(verify.error)
        : '';
  const fieldError = errors.code?.message ?? '';
  const invalid = Boolean(serverError || fieldError);

  return (
    <AuthLayout>
      <form
        className="auth-card"
        onSubmit={handleSubmit(
          (values) =>
            verify.mutate(values, {
              onSuccess: () => {
                verify.reset();
                onDone();
              },
              onError,
            }),
          () => verify.reset(),
        )}
        aria-labelledby="two-step-title"
        noValidate
      >
        <div>
          <h1 id="two-step-title">{setup ? 'Set up two-step verification' : 'Two-step verification'}</h1>
          <p className="auth-sub">
            {setup
              ? 'Your role needs a code from an authenticator app at every sign-in.'
              : recovery
                ? 'Enter one of the recovery codes you saved when you set up two-step verification.'
                : 'Enter the 6-digit code from your authenticator app.'}
          </p>
        </div>
        {setup && !enrolled && (
          <>
            <div role="alert">
              {enrollment.error && <AuthError>{errorText(enrollment.error)}</AuthError>}
            </div>
            <Button
              variant="primary"
              size="lg"
              className="auth-submit"
              disabled={enrollment.isPending}
              onClick={() =>
                enrollment.mutate(password, {
                  onSuccess: (data) => {
                    setEnrolled(data);
                    enrollment.reset();
                  },
                  onError,
                })
              }
            >
              {enrollment.isPending ? 'Starting…' : 'Start setup'}
            </Button>
          </>
        )}
        {setup && enrolled && (
          <div className="auth-setup">
            <p>
              Add this key to your authenticator app, or{' '}
              <a className="auth-link" href={enrolled.uri}>
                open it in the app
              </a>
              .
            </p>
            <code className="auth-key">{setupKey(enrolled.uri)}</code>
            <p>Save these recovery codes. Each one signs you in once if you lose your phone.</p>
            <ul className="auth-codes">
              {enrolled.recovery_codes.map((c) => (
                <li key={c}>{c}</li>
              ))}
            </ul>
          </div>
        )}
        {(!setup || enrolled) && (
          <>
            <div role="alert">{serverError && <AuthError id="code-error">{serverError}</AuthError>}</div>
            <div className="ui-field">
              <label className="ui-label" htmlFor="code">
                {recovery ? 'Recovery code' : 'Code'}
              </label>
              <input
                id="code"
                className="ui-inp auth-code"
                autoComplete="one-time-code"
                inputMode={recovery ? 'text' : 'numeric'}
                spellCheck={false}
                required
                {...register('code')}
                {...(invalid && { 'data-invalid': '' })}
                aria-invalid={invalid || undefined}
                aria-describedby={serverError ? 'code-error' : fieldError ? 'code-field-error' : undefined}
              />
              {fieldError && <AuthError id="code-field-error">{fieldError}</AuthError>}
            </div>
            <Button type="submit" variant="primary" size="lg" className="auth-submit" disabled={verify.isPending}>
              {verify.isPending ? 'Checking…' : 'Verify'}
            </Button>
          </>
        )}
        <div className="auth-actions">
          {!setup && (
            <button
              type="button"
              className="auth-link"
              onClick={() => {
                resetForm({ code: '', recovery: !recovery });
                verify.reset();
              }}
            >
              {recovery ? 'Use an authenticator code' : 'Use a recovery code'}
            </button>
          )}
          <button type="button" className="auth-link" onClick={onBack}>
            Back to sign in
          </button>
        </div>
      </form>
    </AuthLayout>
  );
}

import { zodResolver } from '@hookform/resolvers/zod';
import { useMutation, useQuery } from '@tanstack/react-query';
import { createFileRoute, useNavigate } from '@tanstack/react-router';
import { type ReactNode, useMemo, useState } from 'react';
import { Controller, useForm } from 'react-hook-form';
import { z } from 'zod';
import { ApiError, errorText, type PasswordRequirements, passwordRequirementsQuery } from '../api';
import { AuthError, AuthLayout, PasswordInput } from '../auth-ui';
import { applyServerErrors } from '../form-errors';
import { formatDateTime } from '../format';
import { showToast } from '../toast';
import { Button } from '../ui/Button';
import { Select } from '../ui/Select';
import { acceptInvite, type InviteDetails, inviteGoneMessage, inviteLookupQuery, ROLES } from '../users';
import '../screens.css';

export const Route = createFileRoute('/accept-invite')({
  component: AcceptInvitePage,
});

// The token arrives in the URL fragment (#token=...), which browsers never
// send to a server.
function tokenFromHash() {
  return new URLSearchParams(window.location.hash.slice(1)).get('token') ?? '';
}

// The admin interface has no list of its own languages; these are the two
// tags the accept endpoint documents, stored as the account's preference.
const LANGUAGES = [
  { value: 'en', label: 'English' },
  { value: 'he', label: 'עברית (Hebrew)' },
];

function browserLanguage() {
  const tag = navigator.language.split('-')[0];
  return LANGUAGES.find((l) => l.value === tag)?.value ?? 'en';
}

function acceptSchema(requirements: PasswordRequirements) {
  return z
    .object({
      name: z.string().trim().min(1, 'Enter your name.').max(200, 'Enter at most 200 characters.'),
      password: z.string(),
      language: z.string(),
    })
    .superRefine((values, ctx) => {
      const length = Array.from(values.password).length;
      if (length < requirements.min_length) {
        ctx.addIssue({ code: 'custom', path: ['password'], message: `Enter at least ${requirements.min_length} characters.` });
      } else if (length > requirements.max_length) {
        ctx.addIssue({ code: 'custom', path: ['password'], message: `Enter at most ${requirements.max_length} characters.` });
      }
    });
}

type AcceptForm = z.infer<ReturnType<typeof acceptSchema>>;
const acceptFields = ['name', 'password', 'language'] as const;

function Message({ title, children }: { title: string; children?: ReactNode }) {
  return (
    <AuthLayout>
      <div className="auth-card" role="alert">
        <h1>{title}</h1>
        {children}
      </div>
    </AuthLayout>
  );
}

function AcceptInvitePage() {
  const [token] = useState(tokenFromHash);
  const invite = useQuery({ ...inviteLookupQuery(token), enabled: token !== '' });
  const requirements = useQuery(passwordRequirementsQuery);

  if (!token) {
    return (
      <Message title="Invite link needed">
        <p className="auth-sub">Open this page from the link in your invitation email.</p>
      </Message>
    );
  }
  if (invite.isError) {
    const err = invite.error;
    if (err instanceof ApiError && err.status === 410) {
      return (
        <Message title={inviteGoneMessage(err.problem.state)}>
          <p className="auth-sub">Ask the administrator who invited you to send a new invite.</p>
        </Message>
      );
    }
    if (err instanceof ApiError && err.status === 404) {
      return (
        <Message title="This invite link is not valid">
          <p className="auth-sub">It may have been replaced by a newer link. Use the latest invite you received.</p>
        </Message>
      );
    }
    return (
      <Message title="Could not open this invite">
        <AuthError>{errorText(err)}</AuthError>
      </Message>
    );
  }
  if (requirements.isError) {
    return (
      <Message title="Could not open this invite">
        <AuthError>Could not load the password requirements. Try again later.</AuthError>
      </Message>
    );
  }
  if (invite.isPending || requirements.isPending) {
    return (
      <AuthLayout>
        <div className="auth-card">
          <h1>Accept your invite</h1>
          <p className="auth-sub">Loading…</p>
        </div>
      </AuthLayout>
    );
  }
  return <AcceptInviteForm token={token} invite={invite.data} requirements={requirements.data} />;
}

function AcceptInviteForm({
  token,
  invite,
  requirements,
}: {
  token: string;
  invite: InviteDetails;
  requirements: PasswordRequirements;
}) {
  const navigate = useNavigate();
  const schema = useMemo(() => acceptSchema(requirements), [requirements]);
  const {
    register,
    control,
    handleSubmit,
    setError,
    formState: { errors },
  } = useForm<AcceptForm>({
    resolver: zodResolver(schema),
    defaultValues: { name: '', password: '', language: browserLanguage() },
  });
  const [gone, setGone] = useState<unknown>(null);
  const accept = useMutation({
    mutationFn: (values: AcceptForm) => acceptInvite({ token, ...values }),
    meta: { errorToast: false },
    onSuccess: () => {
      showToast('Your account is ready. Sign in with your email and new password.');
      void navigate({ to: '/login' });
    },
    onError: (err) => {
      if (err instanceof ApiError && err.status === 410) setGone(err.problem.state);
      else applyServerErrors(err, setError, acceptFields);
    },
  });

  if (gone !== null) {
    return (
      <Message title={inviteGoneMessage(gone)}>
        <p className="auth-sub">Ask the administrator who invited you to send a new invite.</p>
      </Message>
    );
  }

  const serverError = errors.root?.server?.message ?? '';
  const inviter = invite.invited_by_name || 'An administrator';

  return (
    <AuthLayout>
      <form
        className="auth-card"
        onSubmit={handleSubmit((values) => accept.mutate(values))}
        aria-labelledby="accept-title"
        noValidate
      >
        <div>
          <h1 id="accept-title">Accept your invite</h1>
          <p className="auth-sub">{inviter} invited you to the Sill admin.</p>
        </div>
        <dl className="ai-facts">
          <div>
            <dt>Email</dt>
            <dd>{invite.email}</dd>
          </div>
          <div>
            <dt>Role</dt>
            <dd>
              {ROLES[invite.role].label}
              {invite.can_publish ? ', can publish' : ''}
            </dd>
          </div>
          <div>
            <dt>Invite expires</dt>
            <dd>{formatDateTime(invite.expires_at)}</dd>
          </div>
        </dl>
        <div role="alert">{serverError && <AuthError id="accept-error">{serverError}</AuthError>}</div>
        <div className="ui-field">
          <label className="ui-label" htmlFor="accept-name">
            Your name
          </label>
          <input
            id="accept-name"
            className="ui-inp"
            autoComplete="name"
            required
            aria-invalid={Boolean(errors.name)}
            aria-describedby={errors.name ? 'name-error' : undefined}
            {...register('name')}
          />
          {errors.name && <AuthError id="name-error">{errors.name.message}</AuthError>}
        </div>
        {/* Lets a password manager save the new password under the invited email. */}
        <input type="email" hidden readOnly autoComplete="username" value={invite.email} />
        <div className="ui-field">
          <label className="ui-label" htmlFor="accept-password">
            Password
          </label>
          {/* No maxLength attribute: it would truncate pasted input before validation can report the limit. */}
          <PasswordInput
            id="accept-password"
            autoComplete="new-password"
            required
            minLength={requirements.min_length}
            {...register('password')}
            invalid={Boolean(errors.password)}
            toggleLabel="Show password"
            aria-describedby={errors.password ? 'password-error' : 'password-hint'}
          />
          {errors.password ? (
            <AuthError id="password-error">{errors.password.message}</AuthError>
          ) : (
            <p id="password-hint" className="ui-help">
              {requirements.min_length} to {requirements.max_length} characters. Avoid a password used on other sites.
            </p>
          )}
        </div>
        <Controller
          control={control}
          name="language"
          render={({ field }) => (
            <Select
              label="Language"
              options={LANGUAGES}
              value={field.value}
              onValueChange={field.onChange}
              {...(errors.language?.message && { description: errors.language.message })}
            />
          )}
        />
        <Button type="submit" variant="primary" size="lg" className="auth-submit" disabled={accept.isPending}>
          {accept.isPending ? 'Creating your account…' : 'Create account'}
        </Button>
      </form>
    </AuthLayout>
  );
}

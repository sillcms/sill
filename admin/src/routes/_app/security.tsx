import { zodResolver } from '@hookform/resolvers/zod';
import { noop, useMutation, useQuery, useQueryClient, useSuspenseQuery } from '@tanstack/react-query';
import { createFileRoute, useBlocker } from '@tanstack/react-router';
import { useState } from 'react';
import { Controller, useForm } from 'react-hook-form';
import { z } from 'zod';
import { twoFactorStatusQuery } from '../../account-security';
import { AccountSecurityPage } from '../../account-security-layout';
import { ApiError, sessionQuery } from '../../api';
import { can } from '../../capabilities';
import { applyServerErrors } from '../../form-errors';
import {
  type PasswordPolicy,
  passwordPolicyQuery,
  savePasswordPolicy,
  saveSessionPolicy,
  saveTwoFactorPolicy,
  secondsToUnit,
  type SessionPolicy,
  sessionPolicyQuery,
  TIME_UNITS,
  twoFactorPolicyQuery,
} from '../../security-policies';
import { type OIDCSettings, parseDomains, saveSSOPolicy, ssoKeys, ssoPolicyQuery } from '../../sso';
import { showToast } from '../../toast';
import { Button } from '../../ui/Button';
import { Switch } from '../../ui/Choice';
import { Field, FormAlert, Input, Textarea } from '../../ui/Field';
import { Dialog } from '../../ui/Overlay';
import { Card, LoadError, Page, PageHeader } from '../../ui/Page';
import { Select } from '../../ui/Select';
import { ROLE_NAMES, ROLES, type Role } from '../../users';

export const Route = createFileRoute('/_app/security')({
  loader: ({ context }) => {
    const me = context.queryClient.getQueryData(sessionQuery.queryKey);
    if (!me || !can(me.role, 'settings:manage')) return;
    void context.queryClient.query(ssoPolicyQuery).catch(noop);
    void context.queryClient.query(passwordPolicyQuery).catch(noop);
    void context.queryClient.query(sessionPolicyQuery).catch(noop);
    void context.queryClient.query(twoFactorPolicyQuery).catch(noop);
  },
  component: SecurityPage,
});

// Administrator is not offered: a domain rule must never hand out full control.
const DEFAULT_ROLES = ['editor', 'author', 'contributor'] as const;
const ROLE_OPTIONS = DEFAULT_ROLES.map((role) => ({ value: role, label: ROLES[role].label }));

const PolicySchema = z.object({
  allowed_domains: z.string().refine((s) => parseDomains(s).length <= 100, 'List at most 100 domains.'),
  default_role: z.enum(DEFAULT_ROLES),
  invite_only: z.boolean(),
  link_verified_email: z.boolean(),
});
type PolicyForm = z.infer<typeof PolicySchema>;

function formValues(s: OIDCSettings): PolicyForm {
  return {
    allowed_domains: s.allowed_domains.join('\n'),
    default_role: s.default_role,
    invite_only: s.invite_only,
    link_verified_email: s.link_verified_email,
  };
}

function SecurityPage() {
  const { data: me } = useSuspenseQuery(sessionQuery);
  const allowed = can(me.role, 'settings:manage');
  const { data, isPending, isError, refetch } = useQuery({ ...ssoPolicyQuery, enabled: allowed });
  const passwordPolicy = useQuery({ ...passwordPolicyQuery, enabled: allowed });
  const sessionPolicy = useQuery({ ...sessionPolicyQuery, enabled: allowed });
  const twoFactorPolicy = useQuery({ ...twoFactorPolicyQuery, enabled: allowed });
  const twoFactor = useQuery({ ...twoFactorStatusQuery, enabled: allowed });
  const twoFactorOff = twoFactor.error instanceof ApiError && twoFactor.error.status === 404;
  if (!allowed) {
    return (
      <Page>
        <PageHeader title="Security" />
        <p className="pg-alert" role="alert">
          Only administrators can change sign-in settings.
        </p>
      </Page>
    );
  }
  return (
    <AccountSecurityPage profile={me} title="Security" sub="Who can sign in to the admin, and how.">
      {isError && !data ? (
        <LoadError what="the single sign-on settings" onRetry={() => void refetch()} />
      ) : isPending ? (
        <Card title="Single sign-on">
          {[0, 1, 2, 3].map((i) => (
            <span key={i} className="pg-skel" aria-hidden />
          ))}
        </Card>
      ) : (
        <SSOCard settings={data} />
      )}
      {twoFactorPolicy.isPending ? (
        <Card title="Two-step verification"><span className="pg-skel" aria-hidden /></Card>
      ) : twoFactorPolicy.isError && !twoFactorPolicy.data ? (
        <Card title="Two-step verification"><LoadError what="the two-step rules" onRetry={() => void twoFactorPolicy.refetch()} /></Card>
      ) : twoFactorPolicy.data ? (
        <TwoFactorPolicyCard required={twoFactorPolicy.data.required_roles} unavailable={twoFactorOff} />
      ) : null}
      {passwordPolicy.isPending ? (
        <Card title="Password policy"><span className="pg-skel" aria-hidden /></Card>
      ) : passwordPolicy.isError && !passwordPolicy.data ? (
        <Card title="Password policy"><LoadError what="the password policy" onRetry={() => void passwordPolicy.refetch()} /></Card>
      ) : passwordPolicy.data ? (
        <PasswordPolicyCard policy={passwordPolicy.data} />
      ) : null}
      {sessionPolicy.isPending ? (
        <Card title="Sessions"><span className="pg-skel" aria-hidden /></Card>
      ) : sessionPolicy.isError && !sessionPolicy.data ? (
        <Card title="Sessions"><LoadError what="the session policy" onRetry={() => void sessionPolicy.refetch()} /></Card>
      ) : sessionPolicy.data ? (
        <SessionPolicyCard policy={sessionPolicy.data} />
      ) : null}
    </AccountSecurityPage>
  );
}

function SSOCard({ settings }: { settings: OIDCSettings }) {
  const queryClient = useQueryClient();
  const {
    register,
    control,
    handleSubmit,
    reset,
    setError,
    watch,
    formState: { errors, isDirty },
  } = useForm<PolicyForm>({
    resolver: zodResolver(PolicySchema),
    // A background refetch updates the untouched fields and keeps the edited ones.
    values: formValues(settings),
    resetOptions: { keepDirtyValues: true },
  });
  const inviteOnly = watch('invite_only');

  const save = useMutation({
    mutationFn: (values: PolicyForm) =>
      saveSSOPolicy({
        allowed_domains: parseDomains(values.allowed_domains),
        default_role: values.default_role,
        invite_only: values.invite_only,
        link_verified_email: values.link_verified_email,
      }),
    meta: { errorToast: false },
    onSuccess: (saved) => {
      queryClient.setQueryData(ssoKeys.policy(), saved);
      reset(formValues(saved), { keepDirtyValues: false });
      showToast('Single sign-on settings saved.');
    },
    // default_role has no inline error slot, so its error goes to the summary.
    onError: (err) => applyServerErrors(err, setError, ['allowed_domains']),
  });
  const unsaved = isDirty || save.isPending;
  const blocker = useBlocker({
    shouldBlockFn: ({ current, next }) => unsaved && next.pathname !== current.pathname,
    enableBeforeUnload: () => unsaved,
    withResolver: true,
  });

  const provider = settings.provider;
  return (
    <form aria-label="Single sign-on" noValidate onSubmit={handleSubmit((values) => save.mutate(values))}>
      <Card
        title="Single sign-on"
        description={
          provider
            ? `People can sign in with ${provider}. The provider is set in the server configuration.`
            : 'No provider is configured. Set OIDC_ISSUER_URL, OIDC_CLIENT_ID and OIDC_CLIENT_SECRET on the server to turn it on; these rules apply once it is.'
        }
        footer={
          <Button type="submit" variant="primary" disabled={save.isPending || !isDirty}>
            {save.isPending ? 'Saving…' : 'Save'}
          </Button>
        }
      >
        <Field
          label="Allowed email domains"
          description="One per line, such as example.com. Leave empty to allow any domain."
          error={errors.allowed_domains?.message}
        >
          <Textarea rows={3} spellCheck={false} autoComplete="off" {...register('allowed_domains')} />
        </Field>
        <Controller
          control={control}
          name="invite_only"
          render={({ field }) => (
            <Switch checked={field.value} onCheckedChange={field.onChange}>
              Invite only: only people who already have an account can sign in
            </Switch>
          )}
        />
        <Controller
          control={control}
          name="default_role"
          render={({ field }) => (
            <Select
              label="Role for new accounts"
              options={ROLE_OPTIONS}
              value={field.value}
              onValueChange={field.onChange}
              disabled={inviteOnly}
              description={
                inviteOnly
                  ? 'Not used while sign-in is invite only.'
                  : 'Given to someone the first time they sign in with the provider.'
              }
            />
          )}
        />
        <Controller
          control={control}
          name="link_verified_email"
          render={({ field }) => (
            <Switch checked={field.value} onCheckedChange={field.onChange}>
              Connect existing accounts by verified email. Turn on only when the provider owns your domain's
              mailboxes, as Google does for a Google Workspace domain.
            </Switch>
          )}
        />
        <FormAlert errors={errors} />
      </Card>
      <Dialog
        open={blocker.status === 'blocked'}
        onOpenChange={(open) => !open && blocker.reset?.()}
        size="sm"
        title="Leave without saving?"
        description={save.isPending ? 'A save is still running.' : 'Your single sign-on changes are not saved yet.'}
        footer={
          <>
            <Button onClick={() => blocker.proceed?.()}>Leave</Button>
            <Button variant="primary" onClick={() => blocker.reset?.()}>
              Stay
            </Button>
          </>
        }
      />
    </form>
  );
}

function TwoFactorPolicyCard({ required, unavailable }: { required: Role[] | null; unavailable: boolean }) {
  const queryClient = useQueryClient();
  const initial = required ?? [];
  const [roles, setRoles] = useState<Role[]>(initial);
  const dirty = JSON.stringify([...roles].sort()) !== JSON.stringify([...initial].sort());
  const save = useMutation({
    mutationFn: () => saveTwoFactorPolicy(roles),
    onSuccess: (saved) => {
      queryClient.setQueryData(twoFactorPolicyQuery.queryKey, saved);
      setRoles(saved.required_roles ?? []);
      showToast('Two-step verification rules saved.');
    },
    meta: { errorMessage: 'Could not save the two-step rules.' },
  });
  const toggle = (role: Role, on: boolean) => setRoles((prev) => (on ? [...prev, role] : prev.filter((r) => r !== role)));
  return (
    <Card
      title="Two-step verification"
      description={
        unavailable
          ? 'Two-step verification is not enabled on this server, so these rules cannot be saved.'
          : 'Roles that must set up an authenticator app before they can use the admin.'
      }
      footer={
        <>
          <Button disabled={!dirty || save.isPending} onClick={() => setRoles(initial)}>Discard</Button>
          <Button variant="primary" disabled={!dirty || unavailable || save.isPending} onClick={() => save.mutate()}>
            {save.isPending ? 'Saving…' : 'Save'}
          </Button>
        </>
      }
    >
      {ROLE_NAMES.map((role) => (
        <Switch key={role} checked={roles.includes(role)} disabled={unavailable} onCheckedChange={(on) => toggle(role, on)}>
          {ROLES[role].label}
        </Switch>
      ))}
    </Card>
  );
}

type PasswordPolicyState = {
  min_length: string;
  breach_check: boolean;
  block_site_name: boolean;
  lockout_attempts: string;
  lockout_minutes: string;
  change_every_days: string;
};

function PasswordPolicyCard({ policy }: { policy: PasswordPolicy }) {
  const queryClient = useQueryClient();
  const initial: PasswordPolicyState = {
    min_length: String(policy.min_length),
    breach_check: policy.breach_check,
    block_site_name: policy.block_site_name,
    lockout_attempts: String(policy.lockout_attempts),
    lockout_minutes: String(policy.lockout_minutes),
    change_every_days: String(policy.change_every_days),
  };
  const [form, setForm] = useState(initial);
  const dirty = JSON.stringify(form) !== JSON.stringify(initial);
  const [formError, setFormError] = useState('');
  const save = useMutation({
    mutationFn: () =>
      savePasswordPolicy({
        min_length: Number(form.min_length),
        breach_check: form.breach_check,
        block_site_name: form.block_site_name,
        lockout_attempts: Number(form.lockout_attempts),
        lockout_minutes: Number(form.lockout_minutes),
        change_every_days: Number(form.change_every_days),
      }),
    onSuccess: (saved) => {
      queryClient.setQueryData(passwordPolicyQuery.queryKey, saved);
      showToast('Password policy saved.');
    },
    onError: () => setFormError('The server rejected these rules. Check the numbers and try again.'),
    meta: { errorToast: false },
  });
  const set = (patch: Partial<PasswordPolicyState>) => setForm((prev) => ({ ...prev, ...patch }));
  const submit = () => {
    const lockout = Number(form.lockout_attempts);
    if (Number.isNaN(lockout) || (lockout !== 0 && (lockout < 3 || lockout > 100))) {
      setFormError('Pause sign-in after needs 0 (off) or 3 to 100 tries.');
      return;
    }
    const window = Number(form.lockout_minutes);
    if (lockout > 0 && (Number.isNaN(window) || window < 1 || window > 1440)) {
      setFormError('The failed-try window needs 1 to 1440 minutes.');
      return;
    }
    setFormError('');
    save.mutate();
  };
  return (
    <Card
      title="Password policy"
      description="Rules for new passwords. Applies to people who sign in with a password; single sign-on users follow the provider's rules."
      footer={
        <>
          <Button disabled={!dirty || save.isPending} onClick={() => { setForm(initial); setFormError(''); }}>Discard</Button>
          <Button variant="primary" disabled={!dirty || save.isPending} onClick={submit}>
            {save.isPending ? 'Saving…' : 'Save'}
          </Button>
        </>
      }
    >
      <Field label="Minimum length" description="Long beats complicated. 12 characters or more is a good floor.">
        <Input type="number" min={1} max={256} value={form.min_length} onChange={(e) => set({ min_length: e.target.value })} />
      </Field>
      <Switch checked={form.breach_check} onCheckedChange={(on) => set({ breach_check: on })}>
        Block known leaked passwords. Only the first 5 characters of a hash leave the server.
      </Switch>
      <Switch checked={form.block_site_name} onCheckedChange={(on) => set({ block_site_name: on })}>
        Block passwords with the site name or the person's own name or email.
      </Switch>
      <Field
        label="Pause sign-in after failed tries"
        description="0 turns lockout off. Otherwise 3 to 100 wrong passwords in the window below holds that account back."
      >
        <Input type="number" min={0} max={100} value={form.lockout_attempts} onChange={(e) => set({ lockout_attempts: e.target.value })} />
      </Field>
      <Field label="Failed-try window (minutes)" description="How far back failed sign-ins count, 1 to 1440.">
        <Input type="number" min={1} max={1440} disabled={Number(form.lockout_attempts) === 0} value={form.lockout_minutes} onChange={(e) => set({ lockout_minutes: e.target.value })} />
      </Field>
      <Field
        label="Ask for a new password every (days)"
        description="0 turns this off. A reminder only; sign-in is never blocked by an old password."
      >
        <Input type="number" min={0} value={form.change_every_days} onChange={(e) => set({ change_every_days: e.target.value })} />
      </Field>
      {formError && <p role="alert" className="pg-alert">{formError}</p>}
    </Card>
  );
}

function SessionPolicyCard({ policy }: { policy: SessionPolicy }) {
  const queryClient = useQueryClient();
  const idle = secondsToUnit(policy.idle_timeout_seconds);
  const absolute = secondsToUnit(policy.absolute_lifetime_seconds);
  const initial = { idleValue: idle.value, idleUnit: idle.unit, absValue: absolute.value, absUnit: absolute.unit };
  const [form, setForm] = useState(initial);
  const dirty = JSON.stringify(form) !== JSON.stringify(initial);
  const [formError, setFormError] = useState('');
  const save = useMutation({
    mutationFn: () =>
      saveSessionPolicy({
        idle_timeout_seconds: Math.round(form.idleValue * form.idleUnit),
        absolute_lifetime_seconds: Math.round(form.absValue * form.absUnit),
      }),
    onSuccess: (saved) => {
      queryClient.setQueryData(sessionPolicyQuery.queryKey, saved);
      showToast('Session policy saved.');
    },
    onError: () => setFormError('The server rejected these lifetimes. The idle time cannot exceed the maximum lifetime.'),
    meta: { errorToast: false },
  });
  const submit = () => {
    if (!(form.idleValue > 0) || !(form.absValue > 0)) {
      setFormError('Both lifetimes must be at least 1.');
      return;
    }
    if (form.idleValue * form.idleUnit > form.absValue * form.absUnit) {
      setFormError('The idle time cannot be longer than the maximum lifetime.');
      return;
    }
    setFormError('');
    save.mutate();
  };
  const unitOptions = TIME_UNITS.map((u) => ({ value: String(u.value), label: u.label }));
  return (
    <Card
      title="Sessions"
      description="How long people stay signed in. Closing the browser does not sign out."
      footer={
        <>
          <Button disabled={!dirty || save.isPending} onClick={() => { setForm(initial); setFormError(''); }}>Discard</Button>
          <Button variant="primary" disabled={!dirty || save.isPending} onClick={submit}>
            {save.isPending ? 'Saving…' : 'Save'}
          </Button>
        </>
      }
    >
      <Field label="Sign people out after" description="Without activity.">
        <span className="sec-time-row">
          <Input type="number" min={1} value={form.idleValue} onChange={(e) => setForm((f) => ({ ...f, idleValue: Number(e.target.value) }))} />
          <Select hideLabel label="Idle time unit" options={unitOptions} value={String(form.idleUnit)} onValueChange={(v) => setForm((f) => ({ ...f, idleUnit: Number(v) }))} />
        </span>
      </Field>
      <Field label="Never keep a session longer than" description="Even with activity, signing in again is required after this.">
        <span className="sec-time-row">
          <Input type="number" min={1} value={form.absValue} onChange={(e) => setForm((f) => ({ ...f, absValue: Number(e.target.value) }))} />
          <Select hideLabel label="Lifetime unit" options={unitOptions} value={String(form.absUnit)} onValueChange={(v) => setForm((f) => ({ ...f, absUnit: Number(v) }))} />
        </span>
      </Field>
      {formError && <p role="alert" className="pg-alert">{formError}</p>}
    </Card>
  );
}

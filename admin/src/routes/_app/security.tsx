import { zodResolver } from '@hookform/resolvers/zod';
import { noop, useMutation, useQuery, useQueryClient, useSuspenseQuery } from '@tanstack/react-query';
import { createFileRoute, Link, useBlocker } from '@tanstack/react-router';
import { ExternalLink } from 'lucide-react';
import { useState } from 'react';
import { Controller, useForm } from 'react-hook-form';
import { z } from 'zod';
import { twoFactorStatusQuery } from '../../account-security';
import { AccountSecurityPage } from '../../account-security-layout';
import { SessionPolicyCard } from '../../session-policy-card';
import { ApiError, sessionQuery } from '../../api';
import { can } from '../../capabilities';
import { applyServerErrors } from '../../form-errors';
import { GUIDE_URL, networkAccessQuery } from '../../network-access';
import { NetworkAccessCard } from '../../network-access-card';
import { CompanyGatewayCard } from '../../network-gateway-card';
import {
  type PasswordPolicy,
  passwordPolicyQuery,
  savePasswordPolicy,
  sessionPolicyQuery,
  twoFactorPolicyQuery,
} from '../../security-policies';
import { roleOptions, type RoleDetails, rolesQuery } from '../../roles';
import { type OIDCSettings, parseDomains, saveSSOPolicy, ssoKeys, ssoPolicyQuery } from '../../sso';
import { showToast } from '../../toast';
import { TwoFactorPolicyCard } from '../../two-factor-policy-card';
import { Button } from '../../ui/Button';
import { Switch } from '../../ui/Choice';
import { Field, FormAlert, Input, Textarea } from '../../ui/Field';
import { Dialog } from '../../ui/Overlay';
import { Card, LoadError, Page, PageHeader } from '../../ui/Page';
import { Select } from '../../ui/Select';

export const Route = createFileRoute('/_app/security')({
  loader: ({ context }) => {
    const me = context.queryClient.getQueryData(sessionQuery.queryKey);
    if (!me || !can(me, 'settings:manage')) return;
    void context.queryClient.query(networkAccessQuery).catch(noop);
    void context.queryClient.query(rolesQuery).catch(noop);
    void context.queryClient.query(ssoPolicyQuery).catch(noop);
    void context.queryClient.query(passwordPolicyQuery).catch(noop);
    void context.queryClient.query(sessionPolicyQuery).catch(noop);
    void context.queryClient.query(twoFactorPolicyQuery).catch(noop);
  },
  component: SecurityPage,
});

const PolicySchema = z.object({
  allowed_domains: z.string().refine((s) => parseDomains(s).length <= 100, 'List at most 100 domains.'),
  default_role: z.string().min(1),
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
  const allowed = can(me, 'settings:manage');
  const { data, isPending, isError, refetch } = useQuery({ ...ssoPolicyQuery, enabled: allowed });
  const networkAccess = useQuery({ ...networkAccessQuery, enabled: allowed });
  const roles = useQuery({ ...rolesQuery, enabled: allowed });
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
    <AccountSecurityPage
      profile={me}
      title="Security"
      sub="Who can sign in to the admin, from where, and how."
      actions={<a href={GUIDE_URL} target="_blank" rel="noreferrer">Guide: secure sign-in <ExternalLink size={13} aria-hidden /></a>}
    >
      {networkAccess.isPending ? (
        <Card title="Network access"><span className="pg-skel" aria-hidden /></Card>
      ) : networkAccess.data ? (
        <>
          <NetworkAccessCard access={networkAccess.data} />
          <CompanyGatewayCard access={networkAccess.data} />
        </>
      ) : (
        <Card title="Network access"><LoadError what="the allowed networks" onRetry={() => void networkAccess.refetch()} /></Card>
      )}
      {isError && !data ? (
        <LoadError what="the single sign-on settings" onRetry={() => void refetch()} />
      ) : isPending ? (
        <Card title="Single sign-on">
          {[0, 1, 2, 3].map((i) => (
            <span key={i} className="pg-skel" aria-hidden />
          ))}
        </Card>
      ) : (
        <SSOCard settings={data} roles={roles.data?.data} />
      )}
      {twoFactorPolicy.isPending || roles.isPending ? (
        <Card title="Two-step verification"><span className="pg-skel" aria-hidden /></Card>
      ) : twoFactorPolicy.data && roles.data ? (
        <TwoFactorPolicyCard policy={twoFactorPolicy.data} roles={roles.data.data} unavailable={twoFactorOff} />
      ) : (
        <Card title="Two-step verification">
          <LoadError
            what="the two-step rules"
            onRetry={() => {
              void twoFactorPolicy.refetch();
              void roles.refetch();
            }}
          />
        </Card>
      )}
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
      {can(me, 'audit:read') && (
        <Card title="Audit log" description="Who changed what, when and how: in the admin, by API tokens, connected apps and MCP.">
          <Link to="/settings/audit-log" className="ui-btn ui-btn-sm">Open audit log</Link>
        </Card>
      )}
    </AccountSecurityPage>
  );
}

function SSOCard({ settings, roles }: { settings: OIDCSettings; roles: readonly RoleDetails[] | undefined }) {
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
  const linkVerified = watch('link_verified_email');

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
  const showPolicyRules = provider !== '' || settings.providers.length === 0;
  return (
    <form aria-label="Single sign-on" noValidate onSubmit={handleSubmit((values) => save.mutate(values))}>
      <Card
        title="Single sign-on"
        description={
          provider
            ? 'The providers are set in the server configuration. GitHub and further OpenID Connect providers sign in only an account connected on Account security.'
            : settings.providers.length > 0
              ? 'The providers are set in the server configuration. GitHub signs in only an account connected on Account security.'
              : 'No provider is configured. Set OIDC_ISSUER_URL, OIDC_CLIENT_ID and OIDC_CLIENT_SECRET, or GITHUB_CLIENT_ID and GITHUB_CLIENT_SECRET, on the server to turn it on; these rules apply to an OpenID Connect provider once it is.'
        }
        footer={
          showPolicyRules ? (
            <Button type="submit" variant="primary" busy={save.isPending} disabled={!isDirty}>
              {save.isPending ? 'Saving…' : 'Save'}
            </Button>
          ) : undefined
        }
      >
        {settings.providers.length > 0 && (
          <dl className="pg-dl">
            {settings.providers.map((ssoProvider) => (
              <div className="pg-dl-row" key={ssoProvider.key}>
                <dt>
                  {ssoProvider.name}
                  {ssoProvider.key === 'main' ? ' (main)' : ''}
                </dt>
                <dd>
                  {ssoProvider.users} connected {ssoProvider.users === 1 ? 'user' : 'users'}
                </dd>
              </div>
            ))}
          </dl>
        )}
        {showPolicyRules && (
          <>
            <Field
              label="Allowed email domains"
              description="One per line, such as example.com. Leave empty to allow any domain. For Google Workspace, enter every domain your people's email addresses use."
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
                  // Administrator is not offered: a domain rule must never hand out full control.
                  options={roleOptions(roles, field.value).filter((r) => r.value !== 'administrator')}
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
                  mailboxes, as Google does for a Google Workspace domain. With Google, only Workspace accounts and Gmail
                  addresses are connected. Administrators are never connected this way.
                </Switch>
              )}
            />
            {provider && inviteOnly && !linkVerified && (
              <p className="pg-note">
                These rules let nobody start signing in with {provider} on their own. It works only for accounts already
                connected to it and for people who accept an invite with it. To let in people who already have an account,
                turn on connecting by verified email. To let in new people, turn off invite only.
              </p>
            )}
            <FormAlert errors={errors} />
          </>
        )}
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
          <Button busy={save.isPending} disabled={!dirty} onClick={() => { setForm(initial); setFormError(''); }}>Discard</Button>
          <Button variant="primary" busy={save.isPending} disabled={!dirty} onClick={submit}>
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

import { zodResolver } from '@hookform/resolvers/zod';
import { noop, useMutation, useQuery, useQueryClient, useSuspenseQuery } from '@tanstack/react-query';
import { createFileRoute, useBlocker } from '@tanstack/react-router';
import { Controller, useForm } from 'react-hook-form';
import { z } from 'zod';
import { sessionQuery } from '../../api';
import { can } from '../../capabilities';
import { applyServerErrors } from '../../form-errors';
import { type OIDCSettings, parseDomains, saveSSOPolicy, ssoKeys, ssoPolicyQuery } from '../../sso';
import { showToast } from '../../toast';
import { Button } from '../../ui/Button';
import { Switch } from '../../ui/Choice';
import { Field, Textarea } from '../../ui/Field';
import { Dialog } from '../../ui/Overlay';
import { Card, LoadError, Page, PageHeader } from '../../ui/Page';
import { Select } from '../../ui/Select';
import { ROLES } from '../../users';

export const Route = createFileRoute('/_app/security')({
  loader: ({ context }) => {
    const me = context.queryClient.getQueryData(sessionQuery.queryKey);
    if (me && can(me.role, 'settings:manage')) void context.queryClient.query(ssoPolicyQuery).catch(noop);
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
    <Page>
      <PageHeader title="Security" sub="Who can sign in to the admin, and how." />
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
    </Page>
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
        {errors.root?.server?.message && (
          <p role="alert" className="pg-alert">
            {errors.root.server.message}
          </p>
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

import { zodResolver } from '@hookform/resolvers/zod';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import { Link } from '@tanstack/react-router';
import { Controller, useForm } from 'react-hook-form';
import { z } from 'zod';
import { sessionQuery } from './api';
import { applyServerErrors } from './form-errors';
import { type Role, type RoleDetails, roleOptions } from './roles';
import { type SecondStepMethod, saveTwoFactorPolicy, type TwoFactorPolicy, twoFactorPolicyQuery } from './security-policies';
import { showToast } from './toast';
import { Button } from './ui/Button';
import { Switch } from './ui/Choice';
import { Field, FormAlert, Input } from './ui/Field';
import { Card } from './ui/Page';
import './screens.css';

const MAX_GRACE_DAYS = 90;
const DAYS_ERROR = `Enter a whole number from 0 to ${MAX_GRACE_DAYS}.`;

const METHODS = [
  { method: 'totp', label: 'Authenticator app' },
  { method: 'passkey', label: 'Passkey' },
] as const satisfies { method: SecondStepMethod; label: string }[];
const METHOD_NAMES = METHODS.map(({ method }) => method);

const PolicySchema = z.object({
  required_roles: z.array(z.string()),
  grace_days: z.number(DAYS_ERROR).int(DAYS_ERROR).min(0, DAYS_ERROR).max(MAX_GRACE_DAYS, DAYS_ERROR),
  allowed_methods: z.array(z.enum(METHOD_NAMES)).min(1),
  allow_trusted_browsers: z.boolean(),
});
type PolicyForm = z.infer<typeof PolicySchema>;

// One order for the roles and the methods, so that switching one off and on
// again is no change.
const inOrder = (roles: readonly RoleDetails[], picked: readonly Role[]): Role[] => {
  const listed = roles.map((r) => r.key).filter((key) => picked.includes(key));
  return [...listed, ...picked.filter((key) => !listed.includes(key))];
};
const methodsInOrder = (methods: readonly SecondStepMethod[]) => METHOD_NAMES.filter((method) => methods.includes(method));

function formValues(policy: TwoFactorPolicy, roles: readonly RoleDetails[]): PolicyForm {
  return {
    required_roles: inOrder(roles, policy.required_roles ?? []),
    grace_days: policy.grace_days,
    allowed_methods: methodsInOrder(policy.allowed_methods ?? METHOD_NAMES),
    allow_trusted_browsers: policy.allow_trusted_browsers ?? false,
  };
}

export function TwoFactorPolicyCard({
  policy,
  roles,
  unavailable,
}: {
  policy: TwoFactorPolicy;
  roles: readonly RoleDetails[];
  unavailable: boolean;
}) {
  const queryClient = useQueryClient();
  const {
    register,
    control,
    handleSubmit,
    reset,
    setError,
    formState: { errors, isDirty },
  } = useForm<PolicyForm>({
    resolver: zodResolver(PolicySchema),
    // A background refetch updates the untouched fields and keeps the edited ones.
    values: formValues(policy, roles),
    resetOptions: { keepDirtyValues: true },
  });
  const save = useMutation({
    mutationFn: (values: PolicyForm) => saveTwoFactorPolicy(values),
    meta: { errorToast: false },
    onSuccess: (saved) => {
      queryClient.setQueryData(twoFactorPolicyQuery.queryKey, saved);
      reset(formValues(saved, roles), { keepDirtyValues: false });
      showToast('Two-step verification rules saved.');
      // The rules can give the person who saves them a deadline too.
      void queryClient.invalidateQueries({ queryKey: sessionQuery.queryKey, exact: true });
    },
    onError: (err) => applyServerErrors(err, setError, ['grace_days']),
  });
  return (
    <form
      aria-label="Two-step verification"
      noValidate
      onSubmit={handleSubmit((values) => {
        if (!save.isPending) save.mutate(values);
      })}
    >
      <Card
        title="Two-step verification"
        description={
          unavailable
            ? 'Two-step verification is not enabled on this server, so these rules cannot be saved.'
            : 'Roles that need a second step to sign in. The counts are of active people.'
        }
        footer={
          <>
            <Button busy={save.isPending} disabled={!isDirty} onClick={() => reset(undefined, { keepDirtyValues: false })}>Discard</Button>
            <Button type="submit" variant="primary" busy={save.isPending} disabled={!isDirty || unavailable}>
              {save.isPending ? 'Saving…' : 'Save'}
            </Button>
          </>
        }
      >
        <Controller
          control={control}
          name="required_roles"
          render={({ field }) => (
            <>
              {roleOptions(roles).map(({ value: role, label }) => (
                <div key={role} className="ui-field">
                  <Switch
                    checked={field.value.includes(role)}
                    disabled={unavailable}
                    onCheckedChange={(on) => field.onChange(on ? inOrder(roles, [...field.value, role]) : field.value.filter((r) => r !== role))}
                  >
                    {label}
                  </Switch>
                  <SecondStepCount role={role} label={label} people={policy.people} />
                </div>
              ))}
            </>
          )}
        />
        <Field
          label="Days to set it up"
          description="From 0 to 90. People without a second step sign in as before for this many days. The days count from when their role first needed one or from when they got the role, whichever is later. With 0, the next sign-in asks for it."
          error={errors.grace_days?.message}
          disabled={unavailable}
        >
          <span className="sec-time-row">
            <Input type="number" min={0} max={MAX_GRACE_DAYS} {...register('grace_days', { valueAsNumber: true })} />
          </span>
        </Field>
        <Controller
          control={control}
          name="allowed_methods"
          render={({ field }) => (
            <div className="ui-field" role="group" aria-labelledby="second-steps" aria-describedby="second-steps-note">
              <span id="second-steps" className="ui-label">What counts as a second step</span>
              {METHODS.map(({ method, label }) => {
                const on = field.value.includes(method);
                return (
                  <Switch
                    key={method}
                    checked={on}
                    disabled={unavailable || (on && field.value.length === 1)}
                    onCheckedChange={(next) => field.onChange(next ? methodsInOrder([...field.value, method]) : field.value.filter((m) => m !== method))}
                  >
                    {label}
                  </Switch>
                );
              })}
              <p id="second-steps-note" className="pg-note">
                At least one stays on. People who only have the one you turn off count as people without a second step. If
                their role needs one, they get the days above to set up the other.
              </p>
            </div>
          )}
        />
        <Controller
          control={control}
          name="allow_trusted_browsers"
          render={({ field }) => (
            <div className="ui-field">
              <Switch checked={field.value} disabled={unavailable} onCheckedChange={field.onChange}>
                Let people trust a browser for 30 days
              </Switch>
              <p className="pg-note">
                Someone who chooses it at the second step enters only their password on that browser until the 30 days are
                over. Turning this off ends the trust of every browser.
              </p>
            </div>
          )}
        />
        <FormAlert errors={errors} />
      </Card>
    </form>
  );
}

function SecondStepCount({ role, label, people }: { role: Role; label: string; people: TwoFactorPolicy['people'] }) {
  const count = people.find((p) => p.role === role);
  if (!count) return null;
  const { with_second_step: having, without_second_step: missing } = count;
  const total = having + missing;
  if (total === 0) return <p className="pg-note">Nobody has this role.</p>;
  return (
    <p className="pg-note">
      {having} of {total} {total === 1 ? 'person has' : 'people have'} a second step.
      {missing > 0 && (
        <>
          {' '}
          <Link to="/users" search={{ tab: 'people', page: 1, role, status: 'active', secondStep: 'missing' }}>
            Show who has none<span className="ui-sr"> with the role {label}</span>
          </Link>
        </>
      )}
    </p>
  );
}

import { zodResolver } from '@hookform/resolvers/zod';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import { Link } from '@tanstack/react-router';
import { Controller, useForm } from 'react-hook-form';
import { z } from 'zod';
import { sessionQuery } from './api';
import { applyServerErrors } from './form-errors';
import { saveTwoFactorPolicy, type TwoFactorPolicy, twoFactorPolicyQuery } from './security-policies';
import { showToast } from './toast';
import { Button } from './ui/Button';
import { Switch } from './ui/Choice';
import { Field, FormAlert, Input } from './ui/Field';
import { Card } from './ui/Page';
import { ROLE_NAMES, ROLES, type Role } from './users';
import './screens.css';

const MAX_GRACE_DAYS = 90;
const DAYS_ERROR = `Enter a whole number from 0 to ${MAX_GRACE_DAYS}.`;

const PolicySchema = z.object({
  required_roles: z.array(z.enum(['administrator', 'editor', 'author', 'contributor'])),
  grace_days: z.number(DAYS_ERROR).int(DAYS_ERROR).min(0, DAYS_ERROR).max(MAX_GRACE_DAYS, DAYS_ERROR),
});
type PolicyForm = z.infer<typeof PolicySchema>;

// One order for the roles, so that switching one off and on again is no change.
const inOrder = (roles: readonly Role[]) => ROLE_NAMES.filter((role) => roles.includes(role));

function formValues(policy: TwoFactorPolicy): PolicyForm {
  return { required_roles: inOrder(policy.required_roles ?? []), grace_days: policy.grace_days };
}

export function TwoFactorPolicyCard({ policy, unavailable }: { policy: TwoFactorPolicy; unavailable: boolean }) {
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
    values: formValues(policy),
    resetOptions: { keepDirtyValues: true },
  });
  const save = useMutation({
    mutationFn: (values: PolicyForm) => saveTwoFactorPolicy(values),
    meta: { errorToast: false },
    onSuccess: (saved) => {
      queryClient.setQueryData(twoFactorPolicyQuery.queryKey, saved);
      reset(formValues(saved), { keepDirtyValues: false });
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
            : 'Roles that need a second step to sign in: an authenticator app or a passkey. The counts are of active people.'
        }
        footer={
          <>
            <Button disabled={!isDirty || save.isPending} onClick={() => reset()}>Discard</Button>
            {/* Not natively disabled while it saves: that drops the keyboard focus. */}
            <Button type="submit" variant="primary" disabled={!isDirty || unavailable} aria-disabled={save.isPending || undefined}>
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
              {ROLE_NAMES.map((role) => (
                <div key={role} className="ui-field">
                  <Switch
                    checked={field.value.includes(role)}
                    disabled={unavailable}
                    onCheckedChange={(on) => field.onChange(on ? inOrder([...field.value, role]) : field.value.filter((r) => r !== role))}
                  >
                    {ROLES[role].label}
                  </Switch>
                  <SecondStepCount role={role} people={policy.people} />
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
        <FormAlert errors={errors} />
      </Card>
    </form>
  );
}

function SecondStepCount({ role, people }: { role: Role; people: TwoFactorPolicy['people'] }) {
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
            Show {ROLES[role].label.toLowerCase()}s without one
          </Link>
        </>
      )}
    </p>
  );
}

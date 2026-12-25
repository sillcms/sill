import { useMutation, useQueryClient } from '@tanstack/react-query';
import { useState } from 'react';
import { saveSessionPolicy, secondsToUnit, type SessionPolicy, sessionPolicyQuery, TIME_UNITS } from './security-policies';
import { showToast } from './toast';
import { Button } from './ui/Button';
import { Switch } from './ui/Choice';
import { Field, Input } from './ui/Field';
import { Card } from './ui/Page';
import { Select } from './ui/Select';
import './screens.css';

function sessionPolicyForm(policy: SessionPolicy) {
  const idle = secondsToUnit(policy.idle_timeout_seconds);
  const absolute = secondsToUnit(policy.absolute_lifetime_seconds);
  return { idleValue: idle.value, idleUnit: idle.unit, absValue: absolute.value, absUnit: absolute.unit, allowKeep: policy.allow_keep_signed_in };
}

export function SessionPolicyCard({ policy }: { policy: SessionPolicy }) {
  const queryClient = useQueryClient();
  const initial = sessionPolicyForm(policy);
  const [form, setForm] = useState(initial);
  const dirty = JSON.stringify(form) !== JSON.stringify(initial);
  const [formError, setFormError] = useState('');
  const save = useMutation({
    mutationFn: () =>
      saveSessionPolicy({
        idle_timeout_seconds: Math.round(form.idleValue * form.idleUnit),
        absolute_lifetime_seconds: Math.round(form.absValue * form.absUnit),
        allow_keep_signed_in: form.allowKeep,
      }),
    onSuccess: (saved) => {
      queryClient.setQueryData(sessionPolicyQuery.queryKey, saved);
      // 120 minutes comes back as 2 hours; show the saved units so the card
      // is clean again.
      setForm(sessionPolicyForm(saved));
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
          <Button busy={save.isPending} disabled={!dirty} onClick={() => { setForm(initial); setFormError(''); }}>Discard</Button>
          <Button variant="primary" busy={save.isPending} disabled={!dirty} onClick={submit}>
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
      <div className="ui-field">
        <Switch checked={form.allowKeep} onCheckedChange={(allowKeep) => setForm((f) => ({ ...f, allowKeep }))}>
          Allow people to stay signed in
        </Switch>
        <p className="pg-note">
          Someone who chooses Keep me signed in stays signed in for up to 30 days without activity and 90 days in all, even when the times above are shorter.
        </p>
      </div>
      {formError && <p role="alert" className="pg-alert">{formError}</p>}
    </Card>
  );
}

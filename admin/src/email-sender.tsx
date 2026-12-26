import { zodResolver } from '@hookform/resolvers/zod';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import { useBlocker } from '@tanstack/react-router';
import { useState } from 'react';
import { useForm } from 'react-hook-form';
import { errorText } from './api';
import {
  checkEmailDomain, type EmailDomainCheck, type EmailDomainRecord, emailKeys, type EmailSettings, emailSettingsQuery, RECORD_STATUS, saveSender, SenderSchema, senderValues, type SenderValues,
} from './email';
import { EmailChange } from './email-change';
import { applyServerErrors } from './form-errors';
import { formatDateTime } from './format';
import { settingsChanged } from './settings';
import { showToast } from './toast';
import { Badge } from './ui/Badge';
import { Button } from './ui/Button';
import { Field, FormAlert, Input } from './ui/Field';
import { Dialog } from './ui/Overlay';
import { Card, EmptyState } from './ui/Page';

const senderFields = ['sender_name', 'sender_address', 'reply_to', 'dkim_selector'] as const;

export function SenderForm({ settings }: { settings: EmailSettings }) {
  const client = useQueryClient();
  const { register, handleSubmit, reset, getValues, setValue, setError, formState: { errors, isDirty } } = useForm<SenderValues>({
    resolver: zodResolver(SenderSchema),
    defaultValues: senderValues(settings),
  });
  const [readUpdatedAt, setReadUpdatedAt] = useState(settings.updated_at);
  const [conflict, setConflict] = useState(false);
  const [reloading, setReloading] = useState(false);
  const save = useMutation({
    mutationFn: (values: SenderValues) => saveSender({ ...values, updated_at: readUpdatedAt }),
    meta: { errorToast: false },
    onSuccess: (saved, sent) => {
      client.setQueryData(emailKeys.settings(), saved);
      setReadUpdatedAt(saved.updated_at);
      setConflict(false);
      const typed = getValues();
      reset(senderValues(saved));
      // What was typed while the save ran is not saved yet.
      for (const name of senderFields) if (typed[name].trim() !== sent[name]) setValue(name, typed[name], { shouldDirty: true });
      showToast('Sender saved.');
    },
    onError: (error) => {
      const changed = settingsChanged(error);
      setConflict(changed);
      if (!changed) applyServerErrors(error, setError, senderFields);
    },
  });
  async function reloadSettings() {
    setReloading(true);
    try {
      const fresh = await client.query({ ...emailSettingsQuery, staleTime: 0 });
      setReadUpdatedAt(fresh.updated_at);
      setConflict(false);
      reset(senderValues(fresh));
    } catch (error) {
      setError('root.server', { message: errorText(error) });
    } finally {
      setReloading(false);
    }
  }
  const unsaved = isDirty || save.isPending;
  // The other tabs replace this form, so a change of ?view= asks too.
  const blocker = useBlocker({ shouldBlockFn: () => unsaved, enableBeforeUnload: () => unsaved, withResolver: true });
  const fallback = (value: string) => (value ? <>Leave empty to use <bdi>{value}</bdi> from the server’s configuration.</> : 'The server’s configuration has none.');
  return (
    <Card title="Sender" description="Who mail from this site comes from. Your mail server must be allowed to send for the address.">
      <form className="email-form" aria-label="Sender" noValidate onSubmit={handleSubmit((values) => save.mutate(values))}>
        <FormAlert errors={errors} />
        {conflict && (
          <div className="pg-alert" role="alert">
            <p>These settings changed since you opened them. Your edits are still here; reload the settings to see the latest values.</p>
            <div className="pg-row"><Button size="sm" busy={reloading} onClick={() => void reloadSettings()}>{reloading ? 'Reloading…' : 'Reload settings'}</Button></div>
          </div>
        )}
        <EmailChange at={settings.updated_at} name={settings.updated_by_name} />
        <Field label="Name" description={fallback(settings.default_name)} error={errors.sender_name?.message}>
          <Input autoComplete="off" maxLength={100} placeholder={settings.default_name} {...register('sender_name')} />
        </Field>
        <Field label="Address" description={<>{fallback(settings.default_address)} Mail that can’t be delivered comes back to the address, so use a mailbox that only administrators read.</>} error={errors.sender_address?.message}>
          <Input type="email" autoComplete="off" maxLength={254} placeholder={settings.default_address} {...register('sender_address')} />
        </Field>
        <Field label="Reply-to address" description="Where answers go. Leave empty to send them to the sender." error={errors.reply_to?.message}>
          <Input type="email" autoComplete="off" maxLength={254} {...register('reply_to')} />
        </Field>
        <Field label="DKIM selector" description="Your mail provider gives it, for example s1 or google. The domain check needs it." error={errors.dkim_selector?.message}>
          <Input autoComplete="off" autoCapitalize="none" spellCheck={false} maxLength={100} {...register('dkim_selector')} />
        </Field>
        <div className="pg-row">
          <Button type="submit" variant="primary" busy={save.isPending} disabled={!isDirty}>{save.isPending ? 'Saving…' : 'Save sender'}</Button>
        </div>
      </form>
      <Dialog
        open={blocker.status === 'blocked'}
        onOpenChange={(open) => !open && blocker.reset?.()}
        size="sm"
        role="alertdialog"
        title="Leave without saving?"
        description={save.isPending ? 'A save is still running.' : 'Your changes to the sender are not saved yet.'}
        footer={<><Button onClick={() => blocker.proceed?.()}>Leave</Button><Button variant="primary" onClick={() => blocker.reset?.()}>Stay</Button></>}
      />
    </Card>
  );
}

export function DomainCard({ settings }: { settings: EmailSettings }) {
  const client = useQueryClient();
  const check = useMutation({
    mutationFn: checkEmailDomain,
    meta: { errorToast: false },
    onSuccess: () => client.invalidateQueries({ queryKey: emailKeys.settings() }),
  });
  const address = settings.sender_address || settings.default_address;
  const domain = address.slice(address.lastIndexOf('@') + 1);
  const last = settings.domain_check;
  return (
    <Card
      title="Domain check"
      description={domain ? <>Looks up the DNS records of <bdi>{domain}</bdi> that tell receivers this mail is really yours.</> : 'Looks up the DNS records that tell receivers this mail is really yours.'}
      actions={domain && <Button busy={check.isPending} onClick={() => check.mutate()}>{check.isPending ? 'Checking…' : last ? 'Check again' : 'Check now'}</Button>}
    >
      {check.isError && <p role="alert" className="pg-alert">{errorText(check.error)}</p>}
      <div role="status" className="pg-note">{check.isPending ? 'Looking up the records…' : last && <CheckSummary check={last} />}</div>
      {!domain ? (
        <EmptyState title="No sender address yet"><p>Save a sender address first.</p></EmptyState>
      ) : last ? (
        <ul className="email-records">{last.records.map((r) => <DomainRecord key={r.type} record={r} />)}</ul>
      ) : (
        !check.isPending && <EmptyState title="Not checked yet"><p>The check reads public DNS and changes nothing.</p></EmptyState>
      )}
    </Card>
  );
}

function CheckSummary({ check }: { check: EmailDomainCheck }) {
  const found = check.records.filter((r) => r.status === 'found').length;
  return <>{found} of {check.records.length} records found. Checked <time dateTime={check.checked_at}>{formatDateTime(check.checked_at)}</time>. A change in DNS can take hours to show.</>;
}

// A value to enter somewhere else.
export function ValueToSet({ value, copyLabel }: { value: string; copyLabel: string }) {
  const copy = () =>
    // navigator.clipboard is undefined outside a secure context.
    Promise.resolve().then(() => navigator.clipboard.writeText(value)).then(() => showToast('Value copied.'), () => showToast('Could not copy. Copy the value by hand.'));
  return <div className="email-set"><p className="email-value"><bdi>{value}</bdi></p><Button size="sm" aria-label={copyLabel} onClick={copy}>Copy</Button></div>;
}

function DomainRecord({ record: r }: { record: EmailDomainRecord }) {
  return (
    <li>
      <div className="email-record-h"><h3>{r.type}</h3><Badge tone={RECORD_STATUS[r.status].tone}>{RECORD_STATUS[r.status].label}</Badge></div>
      {r.name && <p className="pg-mono"><bdi>{r.name}</bdi></p>}
      <p>{r.message}</p>
      {r.found.length > 0 && <><h4>In DNS now</h4>{r.found.map((text, i) => <p key={i} className="email-value"><bdi>{text}</bdi></p>)}</>}
      {r.value && (
        <>
          <h4>Value to set</h4>
          <ValueToSet value={r.value} copyLabel={`Copy the ${r.type} value`} />
        </>
      )}
    </li>
  );
}

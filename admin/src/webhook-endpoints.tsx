import { zodResolver } from '@hookform/resolvers/zod';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Ellipsis } from 'lucide-react';
import { useRef, useState } from 'react';
import { Controller, useForm } from 'react-hook-form';
import { ApiError } from './api';
import { applyServerErrors } from './form-errors';
import { formatDateTime } from './format';
import { languagesQuery } from './languages';
import { showToast } from './toast';
import { Badge } from './ui/Badge';
import { Button, IconButton } from './ui/Button';
import { Checkbox } from './ui/Choice';
import { Field, FormAlert, Input } from './ui/Field';
import { Menu, MenuItem } from './ui/Menu';
import { Dialog } from './ui/Overlay';
import { EmptyState, LoadError, PrevNext, SkeletonRows } from './ui/Page';
import { Table } from './ui/Table';
import { DeliveryFacts } from './webhook-deliveries';
import {
  createWebhook, deleteWebhook, deliveryQuery, disableWebhook, enableWebhook, endPreviousWebhookSecret, EVENT_HELP, eventCount, formatDuration, rotateWebhookSecret, testWebhook,
  updateWebhook, type Webhook, WEBHOOK_PAGE_SIZE, webhookEvents, webhookKeys, webhookName, WebhookSchema, type WebhookValues, webhooksQuery,
} from './webhooks';

type Open =
  | { kind: 'edit' | 'enable' | 'rotate' | 'end-secret' | 'test' | 'delete'; hook: Webhook }
  | { kind: 'secret'; name: string; secret: string; until: string | null };

export function EndpointsPanel({ page, manage, creating, onCreating, onPage, onLog }: {
  page: number;
  manage: boolean;
  creating: boolean;
  onCreating: (creating: boolean) => void;
  onPage: (page: number) => void;
  onLog: (endpoint: string) => void;
}) {
  const client = useQueryClient();
  const list = useQuery(webhooksQuery(page));
  const [open, setOpen] = useState<Open | null>(null);
  const close = () => setOpen(null);
  const changed = () => client.invalidateQueries({ queryKey: webhookKeys.all });
  const disable = useMutation({
    mutationFn: (hook: Webhook) => disableWebhook(hook.id),
    onSuccess: () => showToast('Endpoint turned off. New events wait until you turn it back on.'),
    onSettled: changed,
    meta: { errorMessage: 'Could not turn this endpoint off.' },
  });
  const enable = useMutation({
    mutationFn: ({ hook, send }: { hook: Webhook; send: boolean }) => enableWebhook(hook.id, send),
    onSuccess: (_, { hook, send }) => {
      close();
      showToast(hook.waiting > 0 && send ? `Endpoint turned on. ${eventCount(hook.waiting)} on the way.` : 'Endpoint turned on.');
    },
    onSettled: changed,
    meta: { errorMessage: 'Could not turn this endpoint on.' },
  });
  const turnOn = (hook: Webhook) => (hook.waiting > 0 ? setOpen({ kind: 'enable', hook }) : enable.mutate({ hook, send: true }));
  const rows = list.data?.slice(0, WEBHOOK_PAGE_SIZE);
  return (
    <div className="pg-stack wh-panel">
      {list.isError ? (
        <LoadError what="webhooks" onRetry={() => void list.refetch()} />
      ) : rows?.length === 0 ? (
        <EmptyState title="No webhook endpoints">
          <p>{manage ? 'Add an endpoint to tell another service when an entry goes live or changes.' : 'An administrator can add one.'}</p>
        </EmptyState>
      ) : (
        <Table label="Webhook endpoints">
          <thead>
            <tr>
              <th scope="col">Endpoint</th>
              <th scope="col">Events</th>
              <th scope="col">Last delivery</th>
              <th scope="col">State</th>
              <th scope="col" className="pg-act"><span className="ui-sr">Actions</span></th>
            </tr>
          </thead>
          <tbody>
            {list.isPending && <SkeletonRows cols={5} />}
            {rows?.map((hook) => (
              <tr key={hook.id}>
                <td className="wh-name">
                  <bdi>{webhookName(hook)}</bdi>
                  {hook.name && <span className="pg-sub pg-mono"><bdi>{hook.url}</bdi></span>}
                </td>
                <td className="wh-events" data-label="Events">
                  {hook.events.map((event) => event.replace('entry.', '')).join(', ')}
                  <span className="pg-sub">{hook.languages.length > 0 ? hook.languages.join(', ') : 'All languages'}</span>
                </td>
                <td data-label="Last delivery"><LastDelivery hook={hook} /></td>
                <td><EndpointState hook={hook} /></td>
                <td className="pg-act">
                  <div className="wh-actions">
                    {manage && !hook.enabled && <Button size="sm" disabled={enable.isPending} onClick={() => turnOn(hook)}>Turn on{hook.waiting > 0 && '…'}</Button>}
                    <Menu label={`Actions for ${webhookName(hook)}`} trigger={<IconButton label={`Actions for ${webhookName(hook)}`}><Ellipsis size={16} className="ui-icon" aria-hidden /></IconButton>}>
                      <MenuItem onClick={() => onLog(hook.id)}>View deliveries</MenuItem>
                      {manage && (
                        <>
                          <MenuItem onClick={() => setOpen({ kind: 'edit', hook })}>Edit…</MenuItem>
                          <MenuItem onClick={() => setOpen({ kind: 'test', hook })}>Send a test event…</MenuItem>
                          <MenuItem onClick={() => setOpen({ kind: 'rotate', hook })}>Change the signing secret…</MenuItem>
                          {hook.previous_secret_expires_at && <MenuItem onClick={() => setOpen({ kind: 'end-secret', hook })}>Stop using the old secret…</MenuItem>}
                          {hook.enabled && <MenuItem onClick={() => disable.mutate(hook)}>Turn off</MenuItem>}
                          <MenuItem danger onClick={() => setOpen({ kind: 'delete', hook })}>Delete…</MenuItem>
                        </>
                      )}
                    </Menu>
                  </div>
                </td>
              </tr>
            ))}
          </tbody>
        </Table>
      )}
      {(page > 1 || (list.data?.length ?? 0) > WEBHOOK_PAGE_SIZE) && (
        <PrevNext label={`Page ${page}`} prevDisabled={page === 1 || list.isPlaceholderData} nextDisabled={list.isPlaceholderData || (list.data?.length ?? 0) <= WEBHOOK_PAGE_SIZE} onPrev={() => onPage(page - 1)} onNext={() => onPage(page + 1)} />
      )}
      {creating && <EndpointDialog onClose={() => onCreating(false)} onSecret={(name, secret) => { onCreating(false); setOpen({ kind: 'secret', name, secret, until: null }); }} />}
      {open?.kind === 'edit' && <EndpointDialog hook={open.hook} onClose={close} onRotate={() => setOpen({ kind: 'rotate', hook: open.hook })} />}
      {open?.kind === 'rotate' && <RotateDialog hook={open.hook} onClose={close} onSecret={(secret, until) => setOpen({ kind: 'secret', name: webhookName(open.hook), secret, until })} />}
      {open?.kind === 'end-secret' && <EndSecretDialog hook={open.hook} onClose={close} />}
      {open?.kind === 'secret' && <SecretDialog {...open} onDone={close} />}
      {open?.kind === 'test' && <TestDialog hook={open.hook} onClose={close} />}
      {open?.kind === 'delete' && <DeleteDialog hook={open.hook} onClose={close} />}
      {open?.kind === 'enable' && (
        <Dialog
          open
          onOpenChange={(next) => !next && !enable.isPending && close()}
          role="alertdialog"
          title="Turn this endpoint on?"
          description={`${eventCount(open.hook.waiting)} waited while it was off. Send them now, or start with the next event.`}
          footer={
            <>
              <Button disabled={enable.isPending} onClick={close}>Cancel</Button>
              <Button disabled={enable.isPending} onClick={() => enable.mutate({ hook: open.hook, send: false })}>Turn on without them</Button>
              <Button variant="primary" disabled={enable.isPending} onClick={() => enable.mutate({ hook: open.hook, send: true })}>Send {eventCount(open.hook.waiting)}</Button>
            </>
          }
        />
      )}
    </div>
  );
}

function LastDelivery({ hook }: { hook: Webhook }) {
  if (!hook.last_delivery_at) return <span className="pg-mut">None yet</span>;
  return (
    <>
      <Badge tone={hook.last_error ? 'err' : 'ok'}>{hook.last_status ?? 'No response'}</Badge>
      {hook.last_duration_ms !== null && <span className="wh-latency">{formatDuration(hook.last_duration_ms)}</span>}
      <span className="pg-sub">{formatDateTime(hook.last_delivery_at)}</span>
      {hook.last_error && hook.last_status === null && <span className="pg-sub wh-error">{hook.last_error}</span>}
    </>
  );
}

function EndpointState({ hook }: { hook: Webhook }) {
  if (hook.enabled) {
    return (
      <>
        <Badge tone="ok">On</Badge>
        {hook.previous_secret_expires_at && <span className="pg-sub">Old secret signs until {formatDateTime(hook.previous_secret_expires_at)}</span>}
      </>
    );
  }
  return (
    <>
      {hook.disabled_reason === 'failures' ? <Badge tone="warn">Off after failures</Badge> : <Badge>Off</Badge>}
      <span className="pg-sub">{hook.waiting > 0 ? `${eventCount(hook.waiting)} waiting` : 'New events will wait'}</span>
    </>
  );
}

function EndpointDialog({ hook, onClose, onSecret, onRotate }: { hook?: Webhook; onClose: () => void; onSecret?: (name: string, secret: string) => void; onRotate?: () => void }) {
  const client = useQueryClient();
  const languages = useQuery(languagesQuery);
  const request = useRef<{ body: string; key: string } | null>(null);
  const { register, control, handleSubmit, setError, formState: { errors, isSubmitting, isDirty } } = useForm<WebhookValues>({
    resolver: zodResolver(WebhookSchema),
    defaultValues: hook ? { name: hook.name, url: hook.url, events: hook.events, languages: hook.languages } : { name: '', url: '', events: ['entry.published'], languages: [] },
  });
  const save = handleSubmit(async (values) => {
    try {
      if (hook) {
        await updateWebhook(hook.id, values);
        showToast('Endpoint saved.');
        onClose();
      } else {
        const body = JSON.stringify(values);
        if (request.current?.body !== body) request.current = { body, key: crypto.randomUUID() };
        const made = await createWebhook(values, request.current.key);
        onSecret?.(webhookName(made), made.secret ?? '');
      }
    } catch (error) {
      if (!hook && error instanceof ApiError && error.status === 409) {
        setError('root.server', { message: 'The endpoint was added, but its secret can no longer be shown. Close this and change its signing secret to get a new one.' });
      } else {
        applyServerErrors(error, setError, ['name', 'url', 'events', 'languages']);
      }
    }
    void client.invalidateQueries({ queryKey: webhookKeys.all });
  });
  // A language the site no longer has stays listed, so it can be taken off.
  const codes = [...new Set([...(languages.data ?? []).map((l) => l.code), ...(hook?.languages ?? [])])];
  return (
    <Dialog
      open
      onOpenChange={(open) => !open && !isSubmitting && onClose()}
      title={hook ? 'Edit webhook endpoint' : 'Add webhook endpoint'}
      description={hook ? undefined : 'Sill makes the signing secret and shows it once, after you add the endpoint.'}
      footer={
        <>
          <Button disabled={isSubmitting} onClick={onClose}>Cancel</Button>
          <Button type="submit" form="webhook-form" variant="primary" disabled={isSubmitting || (!!hook && !isDirty)}>{isSubmitting ? 'Saving…' : hook ? 'Save changes' : 'Add endpoint'}</Button>
        </>
      }
    >
      <form id="webhook-form" className="wh-form" noValidate onSubmit={save}>
        <FormAlert errors={errors} />
        <Field label="Name" description="Helps you tell endpoints apart, such as “Search index”." error={errors.name?.message}>
          <Input autoComplete="off" maxLength={100} disabled={isSubmitting} {...register('name')} />
        </Field>
        <Field label="Address" description="A public HTTPS address." error={errors.url?.message}>
          <Input type="url" autoComplete="off" disabled={isSubmitting} {...register('url')} />
        </Field>
        <Controller control={control} name="events" render={({ field }) => (
          <fieldset aria-describedby={errors.events ? 'webhook-events-error' : undefined}>
            <legend>Entry events</legend>
            {webhookEvents.map((event) => (
              <Checkbox key={event} disabled={isSubmitting} checked={field.value.includes(event)} onCheckedChange={(on) => field.onChange(on ? [...field.value, event] : field.value.filter((e) => e !== event))}>
                <span>{EVENT_HELP[event]} <span className="pg-mono pg-mut">{event}</span></span>
              </Checkbox>
            ))}
            {errors.events?.message && <p id="webhook-events-error" className="wh-error">{errors.events.message}</p>}
          </fieldset>
        )} />
        {codes.length > 1 && (
          <Controller control={control} name="languages" render={({ field }) => (
            <fieldset aria-describedby="webhook-languages-help">
              <legend>Languages</legend>
              <p id="webhook-languages-help" className="ui-help">Choose none to hear about every language.</p>
              <div className="wh-languages">
                {codes.map((code) => (
                  <Checkbox key={code} disabled={isSubmitting} checked={field.value.includes(code)} onCheckedChange={(on) => field.onChange(on ? [...field.value, code] : field.value.filter((l) => l !== code))}>{code}</Checkbox>
                ))}
              </div>
              {errors.languages?.message && <p className="wh-error">{errors.languages.message}</p>}
            </fieldset>
          )} />
        )}
        {onRotate && (
          <div className="wh-secret">
            <Field label="Signing secret"><Input type="password" readOnly value="0000000000000000" aria-label="Signing secret, hidden" /></Field>
            <Button disabled={isSubmitting} onClick={onRotate}>Change…</Button>
          </div>
        )}
      </form>
    </Dialog>
  );
}

function RotateDialog({ hook, onClose, onSecret }: { hook: Webhook; onClose: () => void; onSecret: (secret: string, until: string | null) => void }) {
  const client = useQueryClient();
  const rotate = useMutation({
    mutationFn: () => rotateWebhookSecret(hook.id),
    onSuccess: (made) => onSecret(made.secret ?? '', made.previous_secret_expires_at),
    onSettled: () => client.invalidateQueries({ queryKey: webhookKeys.all }),
    meta: { errorMessage: 'Could not change the signing secret.' },
  });
  return (
    <Dialog
      open
      onOpenChange={(open) => !open && !rotate.isPending && onClose()}
      role="alertdialog"
      title="Change the signing secret?"
      description={hook.previous_secret_expires_at
        ? 'The last change is still under way. This replaces the secret you got then, and the old secret signs for another 24 hours.'
        : 'You get a new secret. The old one keeps signing for 24 hours, so you have time to add the new one to the receiving service.'}
      footer={<><Button disabled={rotate.isPending} onClick={onClose}>Cancel</Button><Button variant="primary" disabled={rotate.isPending} onClick={() => rotate.mutate()}>{rotate.isPending ? 'Making a secret…' : 'Make a new secret'}</Button></>}
    />
  );
}

function EndSecretDialog({ hook, onClose }: { hook: Webhook; onClose: () => void }) {
  const client = useQueryClient();
  const end = useMutation({
    mutationFn: () => endPreviousWebhookSecret(hook.id),
    onSuccess: () => { onClose(); showToast('Only the new secret signs from now on.'); },
    onSettled: () => client.invalidateQueries({ queryKey: webhookKeys.all }),
    meta: { errorMessage: 'Could not stop using the old secret.' },
  });
  return (
    <Dialog
      open
      onOpenChange={(open) => !open && !end.isPending && onClose()}
      role="alertdialog"
      title="Stop using the old secret?"
      description={<>From the next delivery on, only the new secret signs. Check that <bdi>{webhookName(hook)}</bdi> has the new secret first, or it refuses the deliveries.</>}
      footer={<><Button disabled={end.isPending} onClick={onClose}>Cancel</Button><Button variant="primary" disabled={end.isPending} onClick={() => end.mutate()}>{end.isPending ? 'Stopping…' : 'Stop using it'}</Button></>}
    />
  );
}

// Closes only on Done: the secret cannot be shown again.
function SecretDialog({ name, secret, until, onDone }: { name: string; secret: string; until: string | null; onDone: () => void }) {
  const [shown, setShown] = useState(false);
  const copy = () =>
    // navigator.clipboard is undefined outside a secure context.
    Promise.resolve()
      .then(() => navigator.clipboard.writeText(secret))
      .then(() => showToast('Secret copied.'), () => { setShown(true); showToast('Could not copy. Copy the secret by hand.'); });
  return (
    <Dialog
      open
      role="alertdialog"
      title="Copy the signing secret"
      description={<>Save it in the service behind <bdi>{name}</bdi> now. Sill does not show it again.</>}
      footer={<><Button onClick={() => setShown(!shown)}>{shown ? 'Hide' : 'Show'}</Button><Button onClick={copy}>Copy</Button><Button variant="primary" onClick={onDone}>Done</Button></>}
    >
      <Field label="Signing secret"><Input className="pg-mono" type={shown ? 'text' : 'password'} readOnly value={secret} autoComplete="off" spellCheck={false} /></Field>
      {until && <p className="ui-help">Until {formatDateTime(until)} the old secret signs as before, and the header <span className="pg-mono">X-CMS-Timestamp-Signature-Next</span> carries the signature of the new one.</p>}
    </Dialog>
  );
}

function TestDialog({ hook, onClose }: { hook: Webhook; onClose: () => void }) {
  const client = useQueryClient();
  const send = useMutation({
    mutationFn: () => testWebhook(hook.id),
    onSuccess: () => client.invalidateQueries({ queryKey: webhookKeys.deliveries() }),
    meta: { errorMessage: 'Could not send a test event.' },
  });
  const result = useQuery({ ...deliveryQuery(send.data?.id ?? 0), enabled: send.data !== undefined });
  const busy = send.isPending || (send.data !== undefined && !result.isError && result.data?.status !== 'delivered' && result.data?.status !== 'failed');
  return (
    <Dialog
      open
      onOpenChange={(open) => !open && onClose()}
      size="lg"
      title="Send a test event"
      description={<><bdi>{webhookName(hook)}</bdi> gets one <span className="pg-mono">webhook.test</span> event. It says nothing about your content.</>}
      footer={<><Button onClick={onClose}>Close</Button><Button variant="primary" disabled={busy} onClick={() => send.mutate()}>{busy ? 'Sending…' : send.data ? 'Send another' : 'Send test event'}</Button></>}
    >
      {busy ? <p role="status">Waiting for the response…</p> : result.isError ? <LoadError what="the result" onRetry={() => void result.refetch()} /> : result.data && <DeliveryFacts delivery={result.data} manage />}
    </Dialog>
  );
}

function DeleteDialog({ hook, onClose }: { hook: Webhook; onClose: () => void }) {
  const client = useQueryClient();
  const remove = useMutation({
    mutationFn: () => deleteWebhook(hook.id),
    onSuccess: () => { onClose(); showToast('Endpoint deleted.'); },
    onSettled: () => client.invalidateQueries({ queryKey: webhookKeys.all }),
    meta: { errorMessage: 'Could not delete this endpoint.' },
  });
  return (
    <Dialog
      open
      onOpenChange={(open) => !open && !remove.isPending && onClose()}
      role="alertdialog"
      title="Delete this endpoint?"
      description={<><bdi>{webhookName(hook)}</bdi> gets no more events, and its delivery log is deleted too. To pause it, turn it off instead.</>}
      footer={<><Button disabled={remove.isPending} onClick={onClose}>Cancel</Button><Button variant="danger" disabled={remove.isPending} onClick={() => remove.mutate()}>{remove.isPending ? 'Deleting…' : 'Delete endpoint'}</Button></>}
    />
  );
}

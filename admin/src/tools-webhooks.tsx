import { zodResolver } from '@hookform/resolvers/zod';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { useRef, useState } from 'react';
import { useForm } from 'react-hook-form';
import { applyServerErrors } from './form-errors';
import { formatDateTime } from './format';
import { showToast } from './toast';
import { TOOL_PAGE_SIZE, toolKeys } from './tools';
import { createWebhook, deleteWebhook, type Webhook, webhookEvents, WebhookSchema, type WebhookValues, webhooksQuery } from './webhooks';
import { Badge } from './ui/Badge';
import { Button } from './ui/Button';
import { Checkbox } from './ui/Choice';
import { Field, FormAlert, Input } from './ui/Field';
import { Dialog } from './ui/Overlay';
import { EmptyState, LoadError, PrevNext, Toolbar } from './ui/Page';

export function WebhooksPanel({ page, onPage }: { page: number; onPage: (page: number) => void }) {
  const client = useQueryClient();
  const list = useQuery(webhooksQuery(page));
  const [creating, setCreating] = useState(false);
  const [removing, setRemoving] = useState<Webhook | null>(null);
  const remove = useMutation({ mutationFn: deleteWebhook, onSuccess: () => { setRemoving(null); void client.invalidateQueries({ queryKey: toolKeys.all }); showToast('Webhook deleted.'); }, meta: { errorMessage: 'Could not delete this webhook.' } });
  return <section className="ops-panel" aria-label="Webhooks">
    <Toolbar><h2>Webhooks</h2><span className="pg-grow" /><Button disabled={list.isFetching} onClick={() => void list.refetch()}>Refresh</Button><Button variant="primary" onClick={() => setCreating(true)}>Add endpoint</Button></Toolbar>
    <p className="ui-help">Send signed entry events to a public HTTPS endpoint. To change an endpoint or signing secret, create a replacement and delete the old one.</p>
    {list.isPending ? <p role="status">Loading webhooks…</p> : list.isError ? <LoadError what="webhooks" onRetry={() => void list.refetch()} /> : list.data.length === 0 ? <EmptyState title="No webhook endpoints"><p>Add an endpoint to receive publishing and content updates.</p></EmptyState> : <ul className="ops-list">{list.data.slice(0, TOOL_PAGE_SIZE).map((hook) => <li key={hook.id}>
      <div className="ops-copy"><strong><bdi>{hook.url}</bdi></strong><p className="ui-help">{hook.events.join(', ')}</p><p className="ui-help">{hook.last_delivery_at ? `Last delivery ${formatDateTime(hook.last_delivery_at)}` : 'No deliveries yet'}</p>{hook.last_error && <p className="ops-error">{hook.last_error}</p>}</div>
      {hook.last_status !== null && <Badge tone={hook.last_status >= 200 && hook.last_status < 300 ? 'ok' : 'err'}>HTTP {hook.last_status}</Badge>}<Button size="sm" onClick={() => setRemoving(hook)}>Delete…</Button>
    </li>)}</ul>}
    <PrevNext label={`Page ${page}`} prevDisabled={page === 1 || list.isFetching} nextDisabled={list.isFetching || (list.data?.length ?? 0) <= TOOL_PAGE_SIZE} onPrev={() => onPage(page - 1)} onNext={() => onPage(page + 1)} />
    {creating && <CreateWebhookDialog onClose={() => setCreating(false)} onStarting={() => onPage(1)} />}
    <Dialog open={!!removing} onOpenChange={(open) => { if (!open && !remove.isPending) setRemoving(null); }} role="alertdialog" title="Delete this webhook?" description="This endpoint will stop receiving future entry events. You will need its URL and a signing secret to add it again." footer={<><Button disabled={remove.isPending} onClick={() => setRemoving(null)}>Cancel</Button><Button variant="danger" disabled={remove.isPending || !removing} onClick={() => { if (removing) remove.mutate(removing.id); }}>{remove.isPending ? 'Deleting…' : 'Delete endpoint'}</Button></>}>{removing && <p className="ops-confirm"><bdi>{removing.url}</bdi></p>}</Dialog>
  </section>;
}

function CreateWebhookDialog({ onClose, onStarting }: { onClose: () => void; onStarting: () => void }) {
  const client = useQueryClient();
  const request = useRef<{ body: string; key: string } | null>(null);
  const { register, handleSubmit, watch, setValue, setError, formState: { errors, isSubmitting } } = useForm<WebhookValues>({ resolver: zodResolver(WebhookSchema), defaultValues: { url: '', events: ['entry.published'], secret: '' } });
  const selected = watch('events');
  return <Dialog open onOpenChange={(open) => { if (!open && !isSubmitting) onClose(); }} title="Add webhook endpoint" description="Deliveries are signed with your secret. Save the same secret in the receiving service; Sill never returns it." footer={<><Button disabled={isSubmitting} onClick={onClose}>Cancel</Button><Button type="submit" form="create-webhook" variant="primary" disabled={isSubmitting}>{isSubmitting ? 'Adding endpoint…' : 'Add endpoint'}</Button></>}>
    <form id="create-webhook" className="ops-panel" noValidate onSubmit={handleSubmit(async (values) => {
      const body = JSON.stringify(values);
      if (!request.current || request.current.body !== body) request.current = { body, key: crypto.randomUUID() };
      onStarting();
      try {
        await createWebhook(values, request.current.key);
        void client.invalidateQueries({ queryKey: toolKeys.all }); showToast('Webhook endpoint added.'); onClose();
      } catch (error) { applyServerErrors(error, setError, ['url', 'events', 'secret']); }
    })}>
      <FormAlert errors={errors} />
      <Field label="Endpoint URL" error={errors.url?.message}><Input type="url" autoComplete="off" disabled={isSubmitting} {...register('url')} /></Field>
      <fieldset className="ops-fields"><legend>Entry events</legend>{webhookEvents.map((event) => <Checkbox key={event} disabled={isSubmitting} checked={selected.includes(event)} onCheckedChange={(checked) => setValue('events', checked ? [...selected, event] : selected.filter((value) => value !== event), { shouldDirty: true, shouldValidate: true })}>{event}</Checkbox>)}{errors.events?.message && <p className="ops-error">{errors.events.message}</p>}</fieldset>
      <Field label="Signing secret" error={errors.secret?.message}><Input type="password" autoComplete="new-password" disabled={isSubmitting} {...register('secret')} /></Field>
      <p className="ui-help">Use a strong secret of 16 to 256 characters. Do not put credentials in the endpoint URL.</p>
    </form>
  </Dialog>;
}

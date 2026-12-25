import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import type { ReactNode } from 'react';
import { formatDateTime } from './format';
import { Badge } from './ui/Badge';
import { Button } from './ui/Button';
import { Dialog } from './ui/Overlay';
import { EmptyState, LoadError, PrevNext, SkeletonRows, Toolbar } from './ui/Page';
import { Select } from './ui/Select';
import { Table } from './ui/Table';
import {
  deliveriesQuery, deliveryQuery, deliveryResult, deliveryStatuses, type DeliveryDetail, formatDuration, refusalText, RESULT_LABELS, retryDelivery,
  WEBHOOK_PAGE_SIZE, type WebhookFilters, webhookKeys, webhookName, webhookNamesQuery,
} from './webhooks';

export function DeliveriesPanel({ filters, manage, resend, onFilters }: { filters: WebhookFilters; manage: boolean; resend: boolean; onFilters: (next: Partial<WebhookFilters>) => void }) {
  const list = useQuery(deliveriesQuery(filters));
  const endpoints = useQuery(webhookNamesQuery);
  const nameOf = (id: string) => {
    const hook = endpoints.data?.find((e) => e.id === id);
    return hook ? webhookName(hook) : 'Endpoint';
  };
  const { page } = filters;
  const filtered = Boolean(filters.endpoint || filters.result);
  return (
    <div className="pg-stack wh-panel">
      <Toolbar>
        <Select
          label="Endpoint"
          value={filters.endpoint ?? 'all'}
          onValueChange={(next) => onFilters({ endpoint: next === 'all' ? undefined : next, page: 1 })}
          options={[{ value: 'all', label: 'All endpoints' }, ...(endpoints.data ?? []).map((e) => ({ value: e.id, label: webhookName(e) }))]}
        />
        <Select
          label="Result"
          value={filters.result ?? 'all'}
          onValueChange={(next) => onFilters({ result: deliveryStatuses.find((status) => status === next), page: 1 })}
          options={[{ value: 'all', label: 'All results' }, ...deliveryStatuses.map((status) => ({ value: status, label: RESULT_LABELS[status] }))]}
        />
        <span className="pg-grow" />
        <Button disabled={list.isFetching} onClick={() => void list.refetch()}>Refresh</Button>
      </Toolbar>
      {list.isError ? (
        <LoadError what="deliveries" onRetry={() => void list.refetch()} />
      ) : list.data?.length === 0 ? (
        <EmptyState title={filtered ? 'No deliveries match these filters' : 'No deliveries yet'}>
          {filtered ? <Button onClick={() => onFilters({ endpoint: undefined, result: undefined, page: 1 })}>Clear filters</Button> : <p>Each event sent to an endpoint is listed here for 30 days.</p>}
        </EmptyState>
      ) : (
        <Table label="Deliveries">
          <thead>
            <tr>
              {['Event', 'Endpoint', 'Result', 'Status', 'Time', 'Duration', 'Tries'].map((title) => <th key={title} scope="col">{title}</th>)}
            </tr>
          </thead>
          <tbody>
            {list.isPending && <SkeletonRows cols={7} />}
            {list.data?.slice(0, WEBHOOK_PAGE_SIZE).map((d) => {
              const result = deliveryResult(d);
              return (
                <tr key={d.id}>
                  <td>
                    <button type="button" className="wh-open pg-mono" onClick={() => onFilters({ delivery: d.id })}>{d.event}</button>
                  </td>
                  <td className="wh-endpoint" data-label="Endpoint"><bdi>{nameOf(d.endpoint_id)}</bdi></td>
                  <td><Badge tone={result.tone}>{result.label}</Badge></td>
                  <td data-label="Status">{d.status_code ?? '–'}</td>
                  <td className="pg-mut" data-label="Time">{formatDateTime(d.last_attempt_at ?? d.created_at)}</td>
                  <td className="pg-mut" data-label="Duration">{d.duration_ms === null ? '–' : formatDuration(d.duration_ms)}</td>
                  <td className="pg-mut" data-label="Tries">{d.attempts}</td>
                </tr>
              );
            })}
          </tbody>
        </Table>
      )}
      {(page > 1 || (list.data?.length ?? 0) > WEBHOOK_PAGE_SIZE) && (
        <PrevNext
          label={`Page ${page}`}
          prevDisabled={page === 1 || list.isPlaceholderData}
          nextDisabled={list.isPlaceholderData || (list.data?.length ?? 0) <= WEBHOOK_PAGE_SIZE}
          onPrev={() => onFilters({ page: page - 1 })}
          onNext={() => onFilters({ page: page + 1 })}
        />
      )}
      {filters.delivery !== undefined && <DeliveryDialog id={filters.delivery} manage={manage} resend={resend} nameOf={nameOf} onClose={() => onFilters({ delivery: undefined })} />}
    </div>
  );
}

function DeliveryDialog({ id, manage, resend, nameOf, onClose }: { id: number; manage: boolean; resend: boolean; nameOf: (id: string) => string; onClose: () => void }) {
  const client = useQueryClient();
  const delivery = useQuery(deliveryQuery(id));
  const d = delivery.data;
  const retry = useMutation({
    mutationFn: () => retryDelivery(id),
    onSettled: () => client.invalidateQueries({ queryKey: webhookKeys.deliveries() }),
    meta: { errorMessage: refusalText('Could not send this delivery again') },
  });
  const finished = d && d.status !== 'pending' && d.status !== 'waiting';
  return (
    <Dialog
      open
      onOpenChange={(open) => !open && onClose()}
      size="lg"
      title={d ? <span className="pg-mono">{d.event}</span> : 'Delivery'}
      description={d ? <>To <bdi>{nameOf(d.endpoint_id)}</bdi></> : undefined}
      footer={
        <>
          {resend && finished && <Button disabled={retry.isPending} onClick={() => retry.mutate()}>{retry.isPending ? 'Retrying…' : 'Send again'}</Button>}
          <Button variant="primary" onClick={onClose}>Close</Button>
        </>
      }
    >
      {delivery.isPending ? <p role="status">Loading the delivery…</p> : delivery.isError || !d ? <LoadError what="this delivery" onRetry={() => void delivery.refetch()} /> : <DeliveryFacts delivery={d} manage={manage} />}
    </Dialog>
  );
}

// What was sent and what came back. The response is the receiver's own text, so
// it is shown as text and never as a page.
export function DeliveryFacts({ delivery: d, manage }: { delivery: DeliveryDetail; manage: boolean }) {
  const result = deliveryResult(d);
  const facts: Array<[string, ReactNode]> = [
    ['Result', <Badge key="result" tone={result.tone}>{result.label}</Badge>],
    ['Status', d.status_code ?? 'No response'],
    ['Duration', d.duration_ms === null ? '–' : formatDuration(d.duration_ms)],
    ['Tries', d.attempts],
    ['Last try', d.last_attempt_at ? formatDateTime(d.last_attempt_at) : 'Not yet'],
    ['Delivery ID', d.id],
  ];
  return (
    <div className="wh-facts" aria-live="polite">
      <dl>{facts.map(([term, value]) => <div key={term}><dt>{term}</dt><dd>{value}</dd></div>)}</dl>
      {d.status === 'waiting' && <p className="ui-help">The endpoint is off. This event waits until someone turns it back on.</p>}
      {d.error && <p className="wh-error">{d.error}</p>}
      <h3>Response body</h3>
      {d.response_body ? <pre tabIndex={0} aria-label="Response body">{d.response_body}</pre> : <p className="ui-help">{manage ? 'The receiver sent no text.' : 'Only people who manage webhooks can read the response.'}</p>}
      <h3>Payload sent</h3>
      {d.payload ? <pre tabIndex={0} aria-label="Payload sent">{JSON.stringify(d.payload, null, 2)}</pre> : <p className="ui-help">Your role cannot read the entry in this payload.</p>}
    </div>
  );
}

import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Link } from '@tanstack/react-router';
import { EMAIL_MARKS_PAGE_SIZE, emailKeys, type EmailMark, emailMarksQuery, type EmailWebhook, MARK_REASON, type MarkFilters, removeEmailMark, WEBHOOK_SETUP } from './email';
import { ValueToSet } from './email-sender';
import { formatDateTime } from './format';
import { showToast } from './toast';
import { Badge } from './ui/Badge';
import { Button } from './ui/Button';
import { Card, EmptyState, LoadError, PrevNext } from './ui/Page';
import { userKeys } from './users';

// The API leaves an address out only for a caller who may not manage users.
const addressOf = (mark: EmailMark) => mark.address ?? 'a hidden address';

export function MarksCard({ page, address, onPage }: MarkFilters & { onPage: (page: number) => void }) {
  const client = useQueryClient();
  const marks = useQuery(emailMarksQuery({ page, address }));
  const more = (marks.data?.length ?? 0) > EMAIL_MARKS_PAGE_SIZE;
  const remove = useMutation({
    mutationFn: (mark: EmailMark) => removeEmailMark(mark.id),
    onSuccess: (_, mark) => showToast(`Notifications go to ${addressOf(mark)} again.`),
    // Also after a refusal: another administrator can have taken the mark off.
    onSettled: () => Promise.all([client.invalidateQueries({ queryKey: emailKeys.marks() }), client.invalidateQueries({ queryKey: userKeys.lists() })]),
    meta: { errorMessage: 'Could not take the mark off.' },
  });
  return (
    <Card
      title="Marked addresses"
      description="Mail to these addresses came back for good, or the person marked one as spam. Sill sends them no notifications. Password resets, invitations and other mail about access still go out. A mark also goes away when the person confirms a new address or their account is deleted."
    >
      {marks.isPending ? (
        <p role="status" className="pg-note">Loading the marked addresses…</p>
      ) : marks.isError ? (
        <LoadError what="the marked addresses" onRetry={() => void marks.refetch()} />
      ) : marks.data.length === 0 ? (
        <EmptyState title={address ? `${address} is not marked` : page > 1 ? 'No marked address on this page' : 'No marked address'} />
      ) : (
        <ul className="email-mails">
          {marks.data.slice(0, EMAIL_MARKS_PAGE_SIZE).map((m) => (
            <li key={m.id}>
              <div className="email-mail-text">
                <h3 className="email-long"><bdi>{addressOf(m)}</bdi></h3>
                <p className="email-long">{MARK_REASON[m.kind]} on <time dateTime={m.marked_at}>{formatDateTime(m.marked_at)}</time>{m.reason && <>: {m.reason}</>}</p>
              </div>
              <Button size="sm" busy={remove.isPending} aria-label={`Take the mark off ${addressOf(m)}`} onClick={() => remove.mutate(m)}>Take the mark off</Button>
            </li>
          ))}
        </ul>
      )}
      {(page > 1 || more) && (
        <PrevNext label={`Page ${page}`} busy={marks.isPlaceholderData} prevDisabled={page === 1} nextDisabled={!more} onPrev={() => onPage(page - 1)} onNext={() => onPage(page + 1)} />
      )}
      {address && <p className="pg-note"><Link to="/integrations/email" search={{ view: 'failures' }}>Show all marked addresses</Link></p>}
    </Card>
  );
}

export function WebhooksCard({ webhooks }: { webhooks: EmailWebhook[] }) {
  return (
    <Card
      title="Returned mail"
      description="A mail server can take a mail and return it later. Your mail provider can tell Sill about it: add a webhook with the address below at the provider, and put its secret in the server’s environment. The secret is never shown here."
    >
      <ul className="email-records">
        {webhooks.map((w) => {
          const { variable, secret, events } = WEBHOOK_SETUP[w.provider];
          return (
            <li key={w.provider}>
              <div className="email-record-h"><h3>{w.name}</h3>{w.secret_set ? <Badge tone="ok">Secret set</Badge> : <Badge>No secret</Badge>}</div>
              <p>
                {w.secret_set ? 'Sill takes signed reports at this address.' : <>Reports are refused until <code>{variable}</code> holds {secret} and the server has restarted.</>}{' '}
                Events to choose: {events}.
              </p>
              <h4>Webhook address</h4>
              <ValueToSet value={w.url} copyLabel={`Copy the ${w.name} webhook address`} />
            </li>
          );
        })}
      </ul>
    </Card>
  );
}

import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { EMAIL_MARKS_SHOWN, emailKeys, type EmailMark, emailMarksQuery, type EmailWebhook, MARK_REASON, removeEmailMark, WEBHOOK_SETUP } from './email';
import { ValueToSet } from './email-sender';
import { formatDateTime } from './format';
import { showToast } from './toast';
import { Badge } from './ui/Badge';
import { Button } from './ui/Button';
import { Card, EmptyState, LoadError } from './ui/Page';
import { userKeys } from './users';

export function MarksCard() {
  const client = useQueryClient();
  const marks = useQuery(emailMarksQuery);
  const remove = useMutation({
    mutationFn: (mark: EmailMark) => removeEmailMark(mark.id),
    onSuccess: (_, mark) => showToast(`Notifications go to ${mark.address} again.`),
    // Also after a refusal: another administrator can have taken the mark off.
    onSettled: () => Promise.all([client.invalidateQueries({ queryKey: emailKeys.marks() }), client.invalidateQueries({ queryKey: userKeys.lists() })]),
    meta: { errorMessage: 'Could not take the mark off.' },
  });
  return (
    <Card
      title="Marked addresses"
      description="Mail to these addresses came back for good, or the person marked one as spam. Sill sends them no notifications. Password resets, invitations and other mail about access still go out. A mark also goes away when the person confirms a new address."
    >
      {marks.isPending ? (
        <p role="status" className="pg-note">Loading the marked addresses…</p>
      ) : marks.isError ? (
        <LoadError what="the marked addresses" onRetry={() => void marks.refetch()} />
      ) : marks.data.length === 0 ? (
        <EmptyState title="No marked address" />
      ) : (
        <>
          <ul className="email-mails">
            {marks.data.map((m) => (
              <li key={m.id}>
                <div className="email-mail-text">
                  <h3 className="email-long"><bdi>{m.address}</bdi></h3>
                  <p className="email-long">{MARK_REASON[m.kind]} on <time dateTime={m.marked_at}>{formatDateTime(m.marked_at)}</time>{m.reason && <>: {m.reason}</>}</p>
                </div>
                <Button size="sm" busy={remove.isPending} aria-label={`Take the mark off ${m.address}`} onClick={() => remove.mutate(m)}>Take the mark off</Button>
              </li>
            ))}
          </ul>
          {marks.data.length === EMAIL_MARKS_SHOWN && <p className="pg-note">These are the {EMAIL_MARKS_SHOWN} newest.</p>}
        </>
      )}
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

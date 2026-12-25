import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Link } from '@tanstack/react-router';
import { type ReactNode, useState } from 'react';
import { errorText, type Profile } from './api';
import { EMAIL_FAILURES_SHOWN, emailFailuresQuery, emailKeys, type EmailMail, emailMailsQuery, emailPreviewsQuery, type EmailSettings, type EmailText, emailTextsQuery, saveEmailEvents, senderLine, sendTestEmail } from './email';
import { WebhooksCard } from './email-returns';
import { formatDateTime } from './format';
import { Badge } from './ui/Badge';
import { Button } from './ui/Button';
import { Switch } from './ui/Choice';
import { Dialog } from './ui/Overlay';
import { Card, EmptyState, LoadError, SkeletonRows } from './ui/Page';
import { Table } from './ui/Table';

export function MailsPanel({ settings, profile }: { settings: EmailSettings; profile: Profile }) {
  const client = useQueryClient();
  const mails = useQuery(emailMailsQuery);
  const texts = useQuery(emailTextsQuery);
  const [preview, setPreview] = useState<EmailMail | null>(null);
  const setMails = (change: (list: EmailMail[]) => EmailMail[]) => client.setQueryData(emailMailsQuery.queryKey, (list) => list && change(list));
  const saving = ['email-events'];
  const toggle = useMutation({
    mutationKey: saving,
    // One save at a time, so that two clicks on one switch arrive in order.
    scope: { id: 'email-events' },
    mutationFn: ({ key, on }: { key: string; on: boolean }) => saveEmailEvents({ [key]: on }),
    onMutate: async ({ key, on }) => {
      await client.cancelQueries({ queryKey: emailKeys.mails() });
      setMails((list) => list.map((m) => (m.key === key ? { ...m, enabled: on } : m)));
    },
    // Only after the last save: an earlier answer lacks the changes still waiting.
    onSettled: () => (client.isMutating({ mutationKey: saving }) === 1 ? client.invalidateQueries({ queryKey: emailKeys.mails() }) : undefined),
    meta: { errorMessage: 'Could not save this switch.' },
  });
  if (mails.isPending) return <p role="status" className="pg-note">Loading the mails…</p>;
  if (mails.isError) return <LoadError what="the mails" onRetry={() => void mails.refetch()} />;
  const rows = (always: boolean) => (
    <ul className="email-mails">
      {mails.data.filter((m) => m.always === always).map((m) => (
        <li key={m.key}>
          <div className="email-mail-text">
            <div className="email-record-h"><h3>{m.name}</h3><TextState text={texts.data?.find((t) => t.key === m.key)} /></div>
            <p>{m.description}</p>
          </div>
          <div className="email-mail-actions">
            {!always && <Switch checked={m.enabled} onCheckedChange={(on) => toggle.mutate({ key: m.key, on })}><span className="ui-sr">Send mail: {m.name}</span></Switch>}
            <Button size="sm" aria-label={`Preview ${m.name}`} onClick={() => setPreview(m)}>Preview</Button>
            <Link className="ui-btn ui-btn-sm" to="/integrations/email" search={{ view: 'mails', mail: m.key }} aria-label={`Edit the text of ${m.name}`}>Edit text</Link>
          </div>
        </li>
      ))}
    </ul>
  );
  return (
    <div className="email-panel">
      <Card title="Notifications" description="These switches are for the whole site. People can also turn mail off for themselves in their notification settings.">{rows(false)}</Card>
      <Card title="Always sent" description="Mail people need to sign in, or about the safety of their account, has no switch.">{rows(true)}</Card>
      {preview && <PreviewDialog key={preview.key} mail={preview} settings={settings} to={profile.email} onClose={() => setPreview(null)} />}
    </div>
  );
}

export function TextState({ text }: { text: EmailText | undefined }) {
  if (!text?.edited) return null;
  return text.problem ? <Badge tone="warn">Edited, not used</Badge> : <Badge tone="info">Edited</Badge>;
}

const languageName = (code: string) => new Intl.DisplayNames(['en'], { type: 'language' }).of(code) ?? code;

function PreviewDialog({ mail, settings, to, onClose }: { mail: EmailMail; settings: EmailSettings; to: string; onClose: () => void }) {
  const client = useQueryClient();
  const previews = useQuery(emailPreviewsQuery);
  const test = useMutation({
    mutationFn: () => sendTestEmail(mail.key),
    // A test that goes out ends the message about a refused sender.
    onSuccess: ({ sent }) => (sent ? client.invalidateQueries({ queryKey: emailKeys.settings() }) : undefined),
    meta: { errorToast: false },
  });
  const shown = previews.data?.filter((p) => p.key === mail.key) ?? [];
  const off = settings.driver === null;
  return (
    <Dialog
      open
      onOpenChange={(open) => !open && onClose()}
      size="lg"
      title={mail.name}
      description="The mail as Sill sends it, with made-up names and links."
      footer={
        <>
          {!off && <Button busy={test.isPending} disabled={!previews.isSuccess} onClick={() => test.mutate()}>{test.isPending ? 'Sending…' : 'Send me a test'}</Button>}
          <Button variant="primary" onClick={onClose}>Close</Button>
        </>
      }
    >
      <div className="email-preview">
        {previews.isPending ? <p role="status">Loading the preview…</p> : previews.isError ? <LoadError what="the preview" onRetry={() => void previews.refetch()} /> : shown.map((p) => (
          <article key={p.lang} aria-label={p.lang ? `${mail.name}, ${languageName(p.lang)}` : mail.name}>
            <dl className="pg-dl">
              <div className="pg-dl-row"><dt>From</dt><dd><bdi>{senderLine(settings) || 'No sender yet'}</bdi></dd></div>
              <div className="pg-dl-row"><dt>Subject</dt><dd dir="auto" lang={p.lang || undefined}>{p.subject}</dd></div>
              {p.lang && <div className="pg-dl-row"><dt>Language</dt><dd>{languageName(p.lang)}</dd></div>}
            </dl>
            <pre lang={p.lang || undefined} dir="auto" tabIndex={0} aria-label="Text of the mail">{p.text}</pre>
          </article>
        ))}
        <div role="status" className="pg-note">
          {off ? 'Email is off, so no test can be sent.' : test.data?.sent ? (settings.driver === 'log' ? 'The test is in the server’s log.' : <>The mail server took the test for <bdi>{test.data.to}</bdi>.</>) : !test.data && !test.isError && <>A test goes to your own address, <bdi>{to}</bdi>.</>}
        </div>
        {test.isError && <p role="alert" className="pg-alert">{errorText(test.error)}</p>}
        {test.data?.sent === false && <p role="alert" className="pg-alert">The test was not sent. {test.data.reason}.</p>}
      </div>
    </Dialog>
  );
}

// marksFirst puts the marks above the mail, for a link that leads to one of them.
export function FailuresPanel({ settings: { webhooks }, marks, marksFirst }: { settings: EmailSettings; marks: ReactNode; marksFirst: boolean }) {
  const client = useQueryClient();
  const failures = useQuery(emailFailuresQuery);
  // A report of a returned mail changes the marks too.
  const refresh = () => {
    void failures.refetch();
    void client.invalidateQueries({ queryKey: emailKeys.marks() });
  };
  return (
    <div className="email-panel pg-stack">
      {marksFirst && marks}
      <div className="pg-row">
        <p className="pg-note email-grow">Mail of the last week that was not delivered, at most {EMAIL_FAILURES_SHOWN}. {!webhooks.some((w) => w.secret_set) && 'A mail that the mail server took and returned later is listed only when your mail provider reports it, see Returned mail below.'}</p>
        <Button busy={failures.isFetching} onClick={refresh}>Refresh</Button>
      </div>
      {failures.isError ? (
        <LoadError what="the failed mail" onRetry={() => void failures.refetch()} />
      ) : failures.data?.length === 0 ? (
        <EmptyState title="No failed mail"><p>Sill lists a mail here when its last try failed, or when it came back.</p></EmptyState>
      ) : (
        <Table label="Failed mail">
          <thead><tr>{['Mail', 'Reason', 'When', 'State'].map((title) => <th key={title} scope="col">{title}</th>)}</tr></thead>
          <tbody>
            {failures.isPending && <SkeletonRows cols={4} />}
            {failures.data?.map((f, i) => (
              <tr key={`${f.failed_at}-${i}`}>
                <td>{f.name}{f.address && <bdi className="pg-sub email-long">{f.address}</bdi>}</td>
                <td className="email-long" data-label="Reason">{f.reason}</td>
                <td className="pg-mut" data-label="When">{formatDateTime(f.failed_at)}</td>
                <td>{f.returned ? <Badge tone="err">Returned</Badge> : f.retrying ? <Badge tone="info">Trying again</Badge> : <Badge tone="err">Given up</Badge>}</td>
              </tr>
            ))}
          </tbody>
        </Table>
      )}
      {!marksFirst && marks}
      <WebhooksCard webhooks={webhooks} />
    </div>
  );
}

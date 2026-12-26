import { useQuery, useSuspenseQuery } from '@tanstack/react-query';
import { createFileRoute } from '@tanstack/react-router';
import { sessionQuery } from '../../api';
import { can } from '../../capabilities';
import { DRIVER_STATE, EmailSearch, type EmailSettings, emailSettingsQuery, type EmailView } from '../../email';
import { FailuresPanel, MailsPanel } from '../../email-mails';
import { MarksCard } from '../../email-returns';
import { DomainCard, SenderForm } from '../../email-sender';
import { TextPanel } from '../../email-text';
import { formatDateTime } from '../../format';
import { Badge } from '../../ui/Badge';
import { EmptyState, LoadError, Page, PageHeader } from '../../ui/Page';
import { TabPanel, Tabs } from '../../ui/Tabs';
import '../../email.css';

export const Route = createFileRoute('/_app/integrations_/email')({ validateSearch: EmailSearch, component: EmailPage });

const TABS: Array<{ value: EmailView; label: string }> = [
  { value: 'sender', label: 'Sender' },
  { value: 'mails', label: 'Mails' },
  { value: 'failures', label: 'Not delivered' },
];

function EmailPage() {
  const { data: profile } = useSuspenseQuery(sessionQuery);
  const { view, mail, page = 1, address } = Route.useSearch();
  const navigate = Route.useNavigate();
  const allowed = can(profile, 'settings:manage');
  const settings = useQuery({ ...emailSettingsQuery, enabled: allowed });
  if (!allowed) return <Page><PageHeader title="Email" /><EmptyState title="Your role cannot view the email settings" /></Page>;
  return (
    <Page label="Email" className="email-page">
      <PageHeader title="Email" sub="The mail Sill sends to the people who work on this site." />
      {settings.isPending ? (
        <p role="status">Loading the email settings…</p>
      ) : settings.isError ? (
        <LoadError what="the email settings" onRetry={() => void settings.refetch()} />
      ) : (
        <>
          <DeliveryState settings={settings.data} />
          <Tabs label="Email" value={view} onValueChange={(next) => void navigate({ search: { view: TABS.find((t) => t.value === next)?.value ?? 'sender' } })} tabs={TABS}>
            <TabPanel value="sender">
              <div className="email-panel"><SenderForm settings={settings.data} /><DomainCard settings={settings.data} /></div>
            </TabPanel>
            <TabPanel value="mails">{mail === undefined ? <MailsPanel settings={settings.data} profile={profile} /> : <TextPanel key={mail} mail={mail} />}</TabPanel>
            <TabPanel value="failures">
              <FailuresPanel settings={settings.data} marksFirst={Boolean(address)}
                marks={<MarksCard page={address ? 1 : page} address={address} onPage={(next) => void navigate({ search: (prev) => ({ ...prev, page: next }) })} />} />
            </TabPanel>
          </Tabs>
        </>
      )}
    </Page>
  );
}

function DeliveryState({ settings: { driver, sender_address, default_address, sender_refusal: refusal } }: { settings: EmailSettings }) {
  const state = DRIVER_STATE[driver ?? 'off'];
  return (
    <section className="email-state" aria-label="Sending">
      <p><Badge tone={state.tone}>{state.label}</Badge> <span>{state.text}</span></p>
      {driver === null && (
        <p>
          Password resets and address changes do not work, and an invite link has to be copied by hand. To turn email on, set <code>MAIL_DRIVER=smtp</code>, <code>MAIL_FROM</code> and the <code>SMTP_</code> settings in the server’s environment and restart it.
          What you save here is used from then on.
        </p>
      )}
      {refusal && (
        <>
          <p>
            <Badge tone="warn">Sender refused</Badge>{' '}
            <span>
              The mail server did not accept <bdi>{sender_address}</bdi> as the sender, last on <time dateTime={refusal.refused_at}>{formatDateTime(refusal.refused_at)}</time>. Its answer was {refusal.code}, {refusal.code < 500 ? 'which asks to try again later' : 'a permanent refusal'}. Sill tries such mail once more from <bdi>{default_address}</bdi>, the address in the server’s configuration.
            </span>
          </p>
          <p>Ask your mail provider to allow the address, or save another one. This message goes away when the mail server takes a mail from it. To check, send yourself a test under Mails.</p>
        </>
      )}
    </section>
  );
}

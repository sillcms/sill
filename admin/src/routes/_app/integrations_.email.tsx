import { useQuery, useSuspenseQuery } from '@tanstack/react-query';
import { createFileRoute } from '@tanstack/react-router';
import { sessionQuery } from '../../api';
import { can } from '../../capabilities';
import { DRIVER_STATE, EmailSearch, emailSettingsQuery, type EmailView } from '../../email';
import { FailuresPanel, MailsPanel } from '../../email-mails';
import { DomainCard, SenderForm } from '../../email-sender';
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
  const { view } = Route.useSearch();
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
          <DeliveryState driver={settings.data.driver} />
          <Tabs label="Email" value={view} onValueChange={(next) => void navigate({ search: { view: TABS.find((t) => t.value === next)?.value ?? 'sender' } })} tabs={TABS}>
            <TabPanel value="sender">
              <div className="email-panel"><SenderForm settings={settings.data} /><DomainCard settings={settings.data} /></div>
            </TabPanel>
            <TabPanel value="mails"><MailsPanel settings={settings.data} profile={profile} /></TabPanel>
            <TabPanel value="failures"><FailuresPanel /></TabPanel>
          </Tabs>
        </>
      )}
    </Page>
  );
}

function DeliveryState({ driver }: { driver: 'smtp' | 'log' | null }) {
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
    </section>
  );
}

import { useSuspenseQuery } from '@tanstack/react-query';
import { createFileRoute } from '@tanstack/react-router';
import { useState } from 'react';
import { sessionQuery } from '../../api';
import { can } from '../../capabilities';
import { Button } from '../../ui/Button';
import { EmptyState, Page, PageHeader } from '../../ui/Page';
import { TabPanel, Tabs } from '../../ui/Tabs';
import { DeliveriesPanel } from '../../webhook-deliveries';
import { EndpointsPanel } from '../../webhook-endpoints';
import { WebhookSearch } from '../../webhooks';
import '../../webhooks.css';

export const Route = createFileRoute('/_app/integrations_/webhooks')({ validateSearch: WebhookSearch, component: WebhooksPage });

function WebhooksPage() {
  const { data: profile } = useSuspenseQuery(sessionQuery);
  const search = Route.useSearch();
  const navigate = Route.useNavigate();
  const [creating, setCreating] = useState(false);
  const manage = can(profile, 'webhooks:manage');
  const resend = manage && can(profile, 'entries:read') && can(profile, 'entries:edit_any');
  if (!manage && !can(profile, 'integrations:read')) return <Page><PageHeader title="Webhooks" /><EmptyState title="Your role cannot view webhooks" /></Page>;
  const show = (view: 'endpoints' | 'deliveries', endpoint?: string) => void navigate({ search: { view, page: 1, endpoint } });
  return (
    <Page label="Webhooks" className="wh-page">
      <PageHeader
        title="Webhooks"
        sub={manage ? 'Tell your other services when an entry goes live, changes or is taken down.' : 'Where Sill sends news about your entries. An administrator can change this.'}
        actions={manage && search.view === 'endpoints' && <Button variant="primary" onClick={() => setCreating(true)}>Add endpoint</Button>}
      />
      <Tabs label="Webhooks" value={search.view} onValueChange={(next) => show(next === 'deliveries' ? 'deliveries' : 'endpoints')} tabs={[{ value: 'endpoints', label: 'Endpoints' }, { value: 'deliveries', label: 'Deliveries' }]}>
        <TabPanel value="endpoints">
          <EndpointsPanel page={search.page} manage={manage} creating={creating} onCreating={setCreating} onPage={(page) => void navigate({ search: { ...search, page } })} onLog={(endpoint) => show('deliveries', endpoint)} />
        </TabPanel>
        <TabPanel value="deliveries">
          <DeliveriesPanel filters={search} manage={manage} resend={resend} onFilters={(next) => void navigate({ search: { ...search, ...next } })} />
        </TabPanel>
      </Tabs>
    </Page>
  );
}

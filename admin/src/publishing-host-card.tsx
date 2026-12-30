import { useQuery, useSuspenseQuery } from '@tanstack/react-query';
import { sessionQuery } from './api';
import { can } from './capabilities';
import { publishingHostStatusQuery } from './publishing-host';
import { Badge } from './ui/Badge';
import { Button } from './ui/Button';
import { Card, EmptyState, LoadError } from './ui/Page';

const cloudflareLine = 'Serves the site from Cloudflare’s network. The key can be limited to Pages.';

export function PublishingHostCard() {
  const { data: me } = useSuspenseQuery(sessionQuery);
  const mayRead = can(me, 'integrations:read');
  const mayManage = can(me, 'integrations:manage');
  const query = useQuery({ ...publishingHostStatusQuery, enabled: mayRead });
  if (!mayRead) return null;
  if (query.isError) {
    return (
      <Card title="Publishing host">
        <LoadError what="the publishing host" onRetry={() => void query.refetch()} />
      </Card>
    );
  }
  if (!query.data) {
    return (
      <Card title="Publishing host">
        <span className="pg-skel" aria-hidden />
        <span className="pg-skel" aria-hidden />
      </Card>
    );
  }
  if (!query.data.connected) {
    return (
      <Card title="Connect a host" description="Sill builds the pages and uploads them to the host. Visitors keep reading them there, even while this server is off.">
        <ul className="pb-hosts">
          <li className="pb-host-row">
            <div className="pb-host-copy">
              <h3>Cloudflare Pages</h3>
              <p>{cloudflareLine}</p>
            </div>
            {mayManage && <Button variant="primary">Connect Cloudflare Pages</Button>}
          </li>
        </ul>
      </Card>
    );
  }
  return (
    <Card title="Cloudflare Pages" actions={<Badge tone="ok">Connected</Badge>}>
      <EmptyState title="Connected" />
    </Card>
  );
}

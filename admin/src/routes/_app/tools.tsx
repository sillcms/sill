import { useSuspenseQuery } from '@tanstack/react-query';
import { createFileRoute, Link } from '@tanstack/react-router';
import { z } from 'zod';
import { sessionQuery } from '../../api';
import { can } from '../../capabilities';
import { BackupsPanel } from '../../tools-backups';
import { ExportsPanel } from '../../tools-exports';
import { WordPressPanel } from '../../tools-wordpress';
import { WebhooksPanel } from '../../tools-webhooks';
import { EmptyState, Page, PageHeader } from '../../ui/Page';
import { Select } from '../../ui/Select';
import '../../tools.css';

const SECTIONS = [{ value: 'backups', label: 'Backups and restore' }, { value: 'exports', label: 'Export' }, { value: 'wordpress', label: 'WordPress import' }, { value: 'webhooks', label: 'Webhooks' }] as const;
export const Route = createFileRoute('/_app/tools')({
  validateSearch: z.object({ view: z.enum(['backups', 'exports', 'wordpress', 'webhooks']).default('backups').catch('backups'), page: z.number().int().positive().default(1).catch(1), run: z.string().uuid().optional().catch(undefined) }),
  component: ToolsPage,
});

function ToolsPage() {
  const { data: profile } = useSuspenseQuery(sessionQuery);
  const search = Route.useSearch();
  const navigate = Route.useNavigate();
  if (!can(profile.role, 'backups:manage')) return <Page><PageHeader title="Tools" /><EmptyState title="Your role cannot manage site operations" /></Page>;
  const onPage = (page: number) => void navigate({ search: { ...search, page } });
  return <Page label="Site tools" className="ops-page">
    <PageHeader title="Tools" sub="Back up your site, export content, or bring in a WordPress export." />
    <div className="ops-layout">
      <nav className="ops-nav" aria-label="Tools sections">{SECTIONS.map((section) => <Link key={section.value} to="/tools" search={{ view: section.value, page: 1 }} aria-current={search.view === section.value ? 'page' : undefined}>{section.label}</Link>)}</nav>
      <div className="ops-mobile-nav"><Select label="Tools section" value={search.view} onValueChange={(view) => void navigate({ search: { view: view === 'exports' || view === 'wordpress' || view === 'webhooks' ? view : 'backups', page: 1 } })} options={SECTIONS.map((section) => ({ ...section }))} /></div>
      <div className="ops-content">{search.view === 'backups' ? <BackupsPanel page={search.page} onPage={onPage} /> : search.view === 'exports' ? <ExportsPanel page={search.page} onPage={onPage} /> : search.view === 'webhooks' ? <WebhooksPanel page={search.page} onPage={onPage} /> : <WordPressPanel runId={search.run} onRun={(run) => void navigate({ search: { view: 'wordpress', page: 1, run } })} />}</div>
    </div>
  </Page>;
}

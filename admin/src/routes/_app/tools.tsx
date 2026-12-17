import { useSuspenseQuery } from '@tanstack/react-query';
import { createFileRoute, Link } from '@tanstack/react-router';
import { z } from 'zod';
import { sessionQuery } from '../../api';
import { toolSections, type ToolView } from '../../tools';
import { BackupsPanel } from '../../tools-backups';
import { ExportsPanel } from '../../tools-exports';
import { WordPressPanel } from '../../tools-wordpress';
import { WebhooksPanel } from '../../tools-webhooks';
import { EmptyState, Page, PageHeader } from '../../ui/Page';
import { Select } from '../../ui/Select';
import '../../tools.css';

export const Route = createFileRoute('/_app/tools')({
  validateSearch: z.object({ view: z.enum(['backups', 'exports', 'wordpress', 'webhooks']).default('backups').catch('backups'), page: z.number().int().positive().default(1).catch(1), run: z.string().uuid().optional().catch(undefined) }),
  component: ToolsPage,
});

function ToolsPage() {
  const { data: profile } = useSuspenseQuery(sessionQuery);
  const search = Route.useSearch();
  const navigate = Route.useNavigate();
  const sections = toolSections(profile.role);
  const first = sections[0];
  if (!first) return <Page><PageHeader title="Tools" /><EmptyState title="Your role cannot manage site operations" /></Page>;
  const view: ToolView = sections.some((section) => section.value === search.view) ? search.view : first.value;
  const onPage = (page: number) => void navigate({ search: { ...search, page } });
  return <Page label="Site tools" className="ops-page">
    <PageHeader title="Tools" sub="Back up your site, export content, or bring in a WordPress export." />
    <div className="ops-layout">
      <nav className="ops-nav" aria-label="Tools sections">{sections.map((section) => <Link key={section.value} to="/tools" search={{ view: section.value, page: 1 }} aria-current={view === section.value ? 'page' : undefined}>{section.label}</Link>)}</nav>
      <div className="ops-mobile-nav"><Select label="Tools section" value={view} onValueChange={(next) => void navigate({ search: { view: sections.find((section) => section.value === next)?.value ?? first.value, page: 1 } })} options={sections.map(({ value, label }) => ({ value, label }))} /></div>
      <div className="ops-content">{view === 'backups' ? <BackupsPanel page={search.page} onPage={onPage} /> : view === 'exports' ? <ExportsPanel page={search.page} onPage={onPage} /> : view === 'webhooks' ? <WebhooksPanel page={search.page} onPage={onPage} /> : <WordPressPanel runId={search.run} onRun={(run) => void navigate({ search: { view: 'wordpress', page: 1, run } })} />}</div>
    </div>
  </Page>;
}

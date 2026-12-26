import { keepPreviousData, useInfiniteQuery, useMutation, useQuery, useSuspenseQuery } from '@tanstack/react-query';
import { createFileRoute, Link } from '@tanstack/react-router';
import { Download } from 'lucide-react';
import { useState } from 'react';
import { z } from 'zod';
import { actionWords, ACTION_WORDS, kindWords, KIND_WORDS, VIA_WORDS } from '../../../audit-actions';
import { auditLogPagesQuery, auditPeopleQuery, type AuditLogRow, exportAuditLog } from '../../../audit-log';
import { sessionQuery } from '../../../api';
import { isCalendarDate } from '../../../calendar';
import { can, type HasCapabilities } from '../../../capabilities';
import { saveFile } from '../../../entry-markdown';
import { formatDateTime } from '../../../format';
import { Button } from '../../../ui/Button';
import { Combobox } from '../../../ui/Combobox';
import { Field, Input } from '../../../ui/Field';
import { EmptyState, LoadError, Page, PageHeader, SearchBox, SkeletonRows, Toolbar } from '../../../ui/Page';
import { Select } from '../../../ui/Select';
import { Table } from '../../../ui/Table';
import '../../../account.css';

const day = z.string().refine(isCalendarDate).optional().catch(undefined);
const AuditSearch = z.object({
  user: z.string().uuid().optional().catch(undefined),
  action: z.string().min(1).max(200).optional().catch(undefined),
  kind: z.string().min(1).max(100).optional().catch(undefined),
  item: z.string().min(1).max(200).optional().catch(undefined),
  from: day,
  to: day,
});
type Search = z.infer<typeof AuditSearch>;

export const Route = createFileRoute('/_app/settings/audit-log')({
  validateSearch: AuditSearch,
  component: AuditLogPage,
});

function AuditLogPage() {
  const { data: me } = useSuspenseQuery(sessionQuery);
  if (!can(me, 'audit:read')) {
    return (
      <Page>
        <PageHeader title="Audit log" />
        <p className="pg-alert" role="alert">
          Only administrators can read the audit log.
        </p>
      </Page>
    );
  }
  return <AuditLogData me={me} />;
}

function AuditLogData({ me }: { me: HasCapabilities }) {
  const search = Route.useSearch();
  const navigate = Route.useNavigate();
  const list = useInfiniteQuery({ ...auditLogPagesQuery(search), placeholderData: keepPreviousData });
  const [personQuery, setPersonQuery] = useState('');
  // The people directory answers users:manage or entries:read, the same rule the API uses to name actors.
  const mayPickPeople = can(me, 'users:manage') || can(me, 'entries:read');
  const people = useQuery({ ...auditPeopleQuery(personQuery.trim()), enabled: mayPickPeople, placeholderData: keepPreviousData });
  const download = useMutation({
    mutationFn: () => exportAuditLog(search),
    onSuccess: saveFile,
    meta: { errorMessage: 'Could not download the audit log.' },
  });
  // Typing a year sends one change per digit; replace keeps them out of Back.
  const setFilter = (patch: Partial<Search>, replace = false) => void navigate({ search: (prev) => ({ ...prev, ...patch }), replace });
  const filtered = Object.values(search).some(Boolean);
  const pages = list.data?.pages ?? [];
  const rows = pages.flatMap((page) => page.data);
  const limit = pages[0]?.export_limit ?? 10_000;
  const namesHidden = !can(me, 'users:manage') && !can(me, 'entries:read');
  const personInRows = rows.flatMap((row) => [row.actor, row.impersonator]).find((person) => person?.id === search.user);
  const chosen = people.data?.find((person) => person.id === search.user);
  const selectedPerson = search.user
    ? { id: search.user, name: chosen?.name ?? personInRows?.name ?? 'Selected person' }
    : undefined;
  const personItems = [
    ...(selectedPerson ? [{ value: selectedPerson.id, label: selectedPerson.name }] : []),
    ...(people.data ?? [])
      .filter((person) => person.id !== selectedPerson?.id)
      .map((person) => ({ value: person.id, label: person.name })),
  ];
  const actionOptions = Object.keys(ACTION_WORDS).sort().map((action) => ({ value: action, label: actionWords(action) }));
  if (search.action && !actionOptions.some((option) => option.value === search.action)) {
    actionOptions.push({ value: search.action, label: search.action });
  }
  const kindOptions = Object.keys(KIND_WORDS).sort().map((kind) => ({ value: kind, label: kindWords(kind) }));
  if (search.kind && !kindOptions.some((option) => option.value === search.kind)) kindOptions.push({ value: search.kind, label: search.kind });

  return (
    <Page label="Audit log">
      <PageHeader
        title="Audit log"
        sub="Every change saved in the admin, by API tokens, connected apps and MCP, newest first."
        actions={
          <Button size="sm" onClick={() => download.mutate()} busy={download.isPending} disabled={rows.length === 0}>
            <Download size={14} aria-hidden />{download.isPending ? 'Downloading…' : 'Download CSV'}
          </Button>
        }
      />
      <Toolbar>
        <SearchBox label="Filter by object" value={search.item} onCommit={(item) => setFilter({ item })} placeholder="Object or id" maxLength={200} />
        {mayPickPeople && (
          <Combobox
            label="Filter by person"
            hideLabel
            items={personItems}
            value={search.user ? [search.user] : []}
            onValueChange={(values) => setFilter({ user: values.at(-1) })}
            onSearch={setPersonQuery}
            closeOnPick
            placeholder="Person"
            emptyText={people.isError ? 'Could not load people.' : 'No matching people.'}
          />
        )}
        <Select
          hideLabel
          label="Filter by action"
          value={search.action ?? ''}
          options={[{ value: '', label: 'All actions' }, ...actionOptions]}
          onValueChange={(value) => setFilter({ action: value || undefined })}
        />
        <Select
          hideLabel
          label="Filter by kind"
          value={search.kind ?? ''}
          options={[{ value: '', label: 'All kinds' }, ...kindOptions]}
          onValueChange={(value) => setFilter({ kind: value || undefined })}
        />
        <Field label="From" className="history-date">
          <Input type="date" value={search.from ?? ''} max={search.to} onChange={(e) => setFilter({ from: e.target.value || undefined }, true)} />
        </Field>
        <Field label="To" className="history-date">
          <Input type="date" value={search.to ?? ''} min={search.from} onChange={(e) => setFilter({ to: e.target.value || undefined }, true)} />
        </Field>
        {filtered && <Button size="sm" variant="ghost" onClick={() => void navigate({ search: {} })}>Clear filters</Button>}
      </Toolbar>
      <p className="ui-help" role="status">
        {rows.length} {rows.length === 1 ? 'row' : 'rows'} shown. The CSV has the newest {limit.toLocaleString()} matching rows at most.
      </p>
      {list.isError && !list.data ? (
        <div className="ui-tbl-wrap">
          <LoadError what="the audit log" onRetry={() => void list.refetch()} />
        </div>
      ) : (
        <div className="pg-tbl pg-wide pg-stack">
          <Table label="Audit log">
            <thead>
              <tr>
                <th scope="col">When</th>
                <th scope="col">Who</th>
                <th scope="col">What happened</th>
                <th scope="col">Object</th>
                <th scope="col">How</th>
                <th scope="col" className="ui-num">Changes</th>
              </tr>
            </thead>
            <tbody aria-busy={list.isFetching && !list.isFetchingNextPage}>
              {list.isPending && <SkeletonRows cols={6} rows={4} />}
              {rows.map((row) => <AuditRow key={row.id} row={row} namesHidden={namesHidden} />)}
            </tbody>
          </Table>
          {!list.isPending && rows.length === 0 && (
            <EmptyState title={filtered ? 'No rows match these filters.' : 'Nothing recorded yet.'} />
          )}
        </div>
      )}
      {list.hasNextPage && (
        <Button size="sm" busy={list.isFetchingNextPage} onClick={() => void list.fetchNextPage()}>
          {list.isFetchingNextPage ? 'Loading…' : list.isFetchNextPageError ? 'Could not load more. Try again' : 'Load more'}
        </Button>
      )}
    </Page>
  );
}

function personName(person: { name: string } | null, namesHidden: boolean): string {
  return person?.name ?? (namesHidden ? 'Hidden' : 'Deleted user');
}

function AuditRow({ row, namesHidden }: { row: AuditLogRow; namesHidden: boolean }) {
  const writer = row.impersonated ? personName(row.impersonator, namesHidden) : personName(row.actor, namesHidden);
  const viewedAs = row.impersonated ? `As ${row.actor?.name ?? 'somebody'}` : undefined;
  return (
    <tr>
      <td><time dateTime={row.created_at}>{formatDateTime(row.created_at)}</time></td>
      <td data-label="Who">
        {writer}
        {viewedAs && <span className="pg-sub">{viewedAs}</span>}
      </td>
      <td data-label="What happened">{actionWords(row.action)}</td>
      <td data-label="Object"><AuditObject row={row} /></td>
      <td data-label="How">
        {VIA_WORDS[row.via] ?? row.via}
        {row.token_name && <span className="pg-sub">{row.token_name}</span>}
      </td>
      <td className="ui-num" data-label="Changes">{row.changes > 1 ? row.changes : ''}</td>
    </tr>
  );
}

const uuid = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;
const deletedOrBulk = (action: string) => /\.(account_|folder_)?delete$/.test(action) || action.includes('bulk');

function AuditObject({ row }: { row: AuditLogRow }) {
  const fallback = row.object_id && !uuid.test(row.object_id) ? row.object_id : kindWords(row.object_kind);
  const name = row.object_name || fallback;
  if (!row.object_id || deletedOrBulk(row.action)) return <span>{name}</span>;
  const id = row.object_id;
  switch (row.object_kind) {
    case 'entry':
      return uuid.test(id) ? <Link to="/entries/$id" params={{ id }}>{name}</Link> : <span>{name}</span>;
    case 'media':
      return uuid.test(id) ? <Link to="/media" search={{ page: 1, file: id }}>{name}</Link> : <span>{name}</span>;
    case 'media_folder':
      return <Link to="/media" search={{ page: 1 }}>{name}</Link>;
    case 'menu':
      return uuid.test(id) ? <Link to="/menus/$id" params={{ id }}>{name}</Link> : <span>{name}</span>;
    case 'release':
      return uuid.test(id) ? <Link to="/releases/$id" params={{ id }}>{name}</Link> : <span>{name}</span>;
    case 'term':
      return <Link to="/terms" search={{ taxonomy: 'category', page: 1, q: row.object_name || undefined }}>{name}</Link>;
    case 'redirect':
      return <Link to="/redirects" search={{ tab: 'redirects', page: 1, q: row.object_name || undefined }}>{name}</Link>;
    case 'user':
      return <Link to="/users" search={{ tab: 'people', page: 1, q: row.object_name || undefined }}>{name}</Link>;
    case 'role':
      return <Link to="/users" search={{ tab: 'roles', page: 1 }}>{name}</Link>;
    case 'invite':
      return <Link to="/users" search={{ tab: 'invites', page: 1 }}>{name}</Link>;
    case 'token':
    case 'oauth_grant':
      return <Link to="/tokens" search={{ page: 1 }}>{name}</Link>;
    case 'webhook':
      return <Link to="/integrations/webhooks" search={{ view: 'endpoints', page: 1, endpoint: uuid.test(id) ? id : undefined }}>{name}</Link>;
    case 'backup':
      return <Link to="/tools" search={{ view: 'backups', page: 1 }}>{name}</Link>;
    case 'export':
      return <Link to="/tools" search={{ view: 'exports', page: 1 }}>{name}</Link>;
    case 'import':
      return <Link to="/tools" search={{ view: 'wordpress', page: 1, run: uuid.test(id) ? id : undefined }}>{name}</Link>;
    case 'global':
      return <Link to="/settings/globals">{name}</Link>;
    case 'language':
      return <Link to="/settings/languages">{name}</Link>;
    default:
      return <span>{name}</span>;
  }
}

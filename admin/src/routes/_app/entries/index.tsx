import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { createFileRoute, Link, useNavigate } from '@tanstack/react-router';
import { ChevronDown, ChevronUp, Columns3, Ellipsis, GripVertical, Plus, Search } from 'lucide-react';
import { type ReactNode, useEffect, useRef, useState, useSyncExternalStore } from 'react';
import { z } from 'zod';
import { errorText, type Profile, sessionQuery } from '../../../api';
import { type BulkRefusal, bulkRefusalText } from '../../../bulk';
import { can } from '../../../capabilities';
import { type ContentField, type ContentType, contentModelQuery, contentType, visibleFields } from '../../../content-model';
import { scheduleTimeZone } from '../../../calendar';
import { useCreatedEntry } from '../../../editor/created-entry';
import { defaultFieldValues, missingFields, newFields } from '../../../editor/custom-fields';
import { canPickTags, canPublish, canSetAuthor, reviewBadge } from '../../../editor/view';
import {
  bulkEntries,
  type BulkInput,
  createEntry,
  duplicateEntry,
  type Entry,
  entryKeys,
  entryListQuery,
  EntrySort,
  EntryTypeKey,
  type EntryPage,
  type EntryStatus,
  exportEntries,
  exportEntry,
  PAGE_SIZES,
  type PageSize,
  setStatus,
  STATUSES,
} from '../../../entries';
import {
  type BuiltInColumn,
  clampPage,
  Column,
  COLUMN_LABELS,
  completeColumns,
  defaultColumns,
  entersTrash,
  entryCount,
  entryLanguages,
  isBuiltIn,
  joinSort,
  moveColumn,
  moveColumnTo,
  purgeLabel,
  relativeTime,
  type SortField,
  sortedField,
  sortFields,
  sortWords,
  splitSort,
  STAGES,
  TRASH_NOTICE,
  untitledSlug,
} from '../../../entry-list';
import { exportErrorText, ImportMarkdown, saveFile } from '../../../entry-markdown';
import { fieldText, type FieldTextContext } from '../../../entry-field-text';
import { TrashDialog } from '../../../entry-references';
import { EntryViewsMenu } from '../../../entry-views-menu';
import {
  type ColumnScope,
  columnScope,
  effectiveFilters,
  entryColumnsQuery,
  entryViewKeys,
  entryViewsQuery,
  pickFilters,
  saveEntryColumns,
  startPlan,
  type EntryView,
  type ViewConfig,
} from '../../../entry-views';
import { formatDateTime } from '../../../format';
import { PageAction, useContentLanguage } from '../../../shell/Shell';
import { invalidateEntryWrites, siteQuery } from '../../../nav';
import { type AdminTerm, everyTermQuery, selectionLanguage } from '../../../terms';
import { showToast } from '../../../toast';
import { QuickEditDrawer } from '../../../QuickEdit';
import { canQuickEdit } from '../../../quick-edit';
import { authorPeopleQuery, type Person } from '../../../users';
import { AgentName, Avatar } from '../../../ui/Avatar';
import { Badge, FilterPill } from '../../../ui/Badge';
import { Button, IconButton } from '../../../ui/Button';
import { Checkbox, Segmented, Switch } from '../../../ui/Choice';
import { cx } from '../../../ui/cx';
import { Menu, MenuItem, MenuRadioGroup, MenuRadioItem, MenuSeparator } from '../../../ui/Menu';
import { Popover } from '../../../ui/Overlay';
import { Select } from '../../../ui/Select';
import { Pagination, SortHeader, Table } from '../../../ui/Table';
import '../../../entry-list.css';

const EntrySearch = z.object({
  page: z.number().int().positive().default(1).catch(1),
  type: EntryTypeKey.optional().catch(undefined),
  lang: z.string().min(1).optional().catch(undefined),
  status: z.enum(STATUSES).optional().catch(undefined),
  author: z.uuid().optional().catch(undefined),
  tag: z.uuid().optional().catch(undefined),
  category: z.uuid().optional().catch(undefined),
  q: z.string().min(1).optional().catch(undefined),
  sort: EntrySort.optional().catch(undefined),
  view: z.uuid().optional().catch(undefined),
  // The filters were changed after the view opened, so the address carries them all.
  modified: z.literal(true).optional().catch(undefined),
});

type Search = z.infer<typeof EntrySearch>;

export const Route = createFileRoute('/_app/entries/')({
  validateSearch: EntrySearch,
  component: EntriesPage,
});

// The most ids POST /entries/bulk takes in one request.
const BULK_MAX = 100;
const PHONE = '(max-width: 767px)';
const SAVE_COLUMNS = ['entry-columns', 'save'];
const NO_FILTERS = { status: undefined, author: undefined, tag: undefined, category: undefined, q: undefined };

function subscribePhone(onChange: () => void) {
  const query = window.matchMedia(PHONE);
  query.addEventListener('change', onChange);
  return () => query.removeEventListener('change', onChange);
}

function usePhone(): boolean {
  return useSyncExternalStore(subscribePhone, () => window.matchMedia(PHONE).matches);
}

function useStored<T>(key: string, parse: (raw: string | null) => T): [T, (next: T) => void] {
  const [value, setValue] = useState(() => parse(localStorage.getItem(key)));
  return [
    value,
    (next) => {
      localStorage.setItem(key, JSON.stringify(next));
      setValue(next);
    },
  ];
}

function parsePerPage(raw: string | null): PageSize {
  return PAGE_SIZES.find((n) => String(n) === raw) ?? 50;
}

// Columns chosen on declared types' lists, by type. The API stores choices for
// posts, pages and all entries only, so these stay in the browser.
function parseTypeColumns(raw: string | null): Record<string, Column[]> {
  try {
    return z.record(z.string(), z.array(Column)).catch({}).parse(JSON.parse(raw ?? '{}'));
  } catch {
    return {};
  }
}

function EntriesPage() {
  const search = Route.useSearch();
  const navigate = Route.useNavigate();
  const queryClient = useQueryClient();
  const phone = usePhone();
  const contentLanguage = useContentLanguage();
  const views = useQuery(entryViewsQuery);
  const activeView = views.data?.views.find((v) => v.id === search.view);
  const session = useQuery(sessionQuery);
  const model = useQuery(contentModelQuery);
  const saved = effectiveFilters(search, activeView);
  const type = contentType(model.data, saved.type);
  const fields = visibleFields(type, session.data);
  // A view in the address supplies the filters until the person changes one. A
  // sort by a field the type does not sort by, as in an old address, is dropped.
  const customSort = sortedField(saved.sort);
  const noSuchSort = customSort !== undefined && !fields.some((f) => f.key === customSort && f.sortable);
  const filters = noSuchSort ? { ...saved, sort: undefined } : saved;
  // Until the model and the account are here, a sort they offer looks like one they do not.
  const dropSort = noSuchSort && search.sort !== undefined && model.data !== undefined && session.data !== undefined;
  useEffect(() => {
    if (dropSort) void navigate({ search: (prev) => ({ ...prev, sort: undefined }), replace: true });
  }, [dropSort, navigate]);
  const languages = entryLanguages(contentLanguage, filters.lang);
  const scope = columnScope(filters.type);
  const savedColumns = useQuery({ ...entryColumnsQuery(scope ?? 'all'), enabled: scope !== undefined });
  const [typeColumns, setTypeColumns] = useStored('sill.entries.columns', parseTypeColumns);
  const [perPage, setPerPage] = useStored('sill.entries.perPage', parsePerPage);
  const [compact, setCompact] = useStored('sill.entries.compact', (raw) => raw === 'true');
  // Columns edited where they cannot be kept: in a view that saved columns, or
  // by someone who may not save preferences. Overwrite keeps them in the view.
  const [local, setLocal] = useState<{ key: string; columns: Column[] }>();
  // The key holds the view's saved columns, so a view saved again elsewhere
  // shows its new columns rather than an older edit.
  const localKey = activeView?.config.columns ? `view:${activeView.id}:${JSON.stringify(activeView.config.columns)}` : `type:${filters.type ?? 'all'}`;
  const canSave = views.data?.canSave ?? false;
  const chosenColumns = scope ? savedColumns.data : new Map(Object.entries(typeColumns)).get(filters.type ?? '');
  const columns = completeColumns(
    (local?.key === localKey ? local.columns : undefined) ?? activeView?.config.columns ?? chosenColumns ?? undefined,
    defaultColumns(type, fields),
  );
  // Column saves run one at a time, and each sends the newest choice for its
  // scope when it starts, so a slow earlier save can never land last. The
  // server copy is read back only once no save is left.
  const pendingColumns = useRef(new Map<ColumnScope, Column[]>());
  const saveColumns = useMutation({
    mutationKey: SAVE_COLUMNS,
    scope: { id: 'entry-columns' },
    mutationFn: async (target: ColumnScope) => {
      const next = pendingColumns.current.get(target);
      if (!next) return;
      pendingColumns.current.delete(target);
      await saveEntryColumns(target, next);
    },
    onSettled: async () => {
      // This save still counts as running here, so 1 means it is the last.
      if (queryClient.isMutating({ mutationKey: SAVE_COLUMNS }) <= 1) {
        await queryClient.invalidateQueries({ queryKey: entryViewKeys.columns });
      }
    },
  });
  function changeColumns(next: Column[]) {
    if (activeView?.config.columns || (scope && !canSave)) {
      setLocal({ key: localKey, columns: next });
      return;
    }
    if (!scope) {
      if (filters.type) setTypeColumns({ ...typeColumns, [filters.type]: next });
      return;
    }
    pendingColumns.current.set(scope, next);
    void queryClient.cancelQueries({ queryKey: entryColumnsQuery(scope).queryKey });
    queryClient.setQueryData(entryColumnsQuery(scope).queryKey, next);
    saveColumns.mutate(scope);
  }
  const waitingForView = Boolean(search.view) && views.isPending;
  // Only the model knows whether a custom sort is one the type takes, and which columns a declared type has.
  const waitingForSort = model.isPending && customSort !== undefined;
  const waitingForColumns = model.isPending && scope === undefined;
  const list = useQuery({
    ...entryListQuery({ ...filters, page: search.page, lang: languages.list, perPage }),
    // The rows before stay while the next ones load, but not under another
    // type's name and columns, and "none found" is no answer to the next question.
    placeholderData: (before, query) => (before?.data.length && query?.queryKey[2].type === filters.type ? before : undefined),
    enabled: languages.list !== undefined && !waitingForView && !waitingForSort,
  });
  const page = waitingForSort || waitingForColumns ? undefined : list.data;
  const rows = page?.data ?? [];
  const [picked, setSelected] = useState<string[]>([]);
  // A refetch can drop a picked entry from the list. Only rows on screen count
  // as selected, so a bulk action never reaches an entry nobody can see.
  const pickedRows = rows.filter((e) => picked.includes(e.id));
  const selected = pickedRows.map((e) => e.id);
  // Forget the others, or an entry that comes back would be selected unasked.
  if (!list.isPlaceholderData && selected.length < picked.length) setSelected(selected);
  const site = useQuery(siteQuery);
  const canTag = session.data ? canPickTags(session.data) : false;
  const canReassign = session.data ? can(session.data, 'entries:edit_any') : false;
  // In a mixed selection the API refuses the other entries one by one.
  const canSetStatus = pickedRows.some((e) => session.data !== undefined && canPublish(e, session.data));
  // Only a person who would take over at least one of the entries.
  const mayBeAuthor = (person: Person) =>
    pickedRows.some((e) => e.author_id !== person.id && session.data !== undefined && canSetAuthor(e, person, session.data));
  useEffect(() => {
    if (!list.data || list.isPlaceholderData) return;
    const clamped = clampPage(search.page, list.data.total, perPage);
    if (clamped === search.page) return;
    setSelected([]);
    void navigate({ search: (prev) => ({ ...prev, page: clamped }), replace: true });
  }, [list.data, list.isPlaceholderData, perPage, search.page, navigate]);
  const [bulkBusy, setBulkBusy] = useState(false);
  const defaultApplied = useRef(false);
  const [quickEdit, setQuickEdit] = useState<Entry | undefined>();
  // What the trash dialog asks about. It keeps the entries while it closes.
  const [trashing, setTrashing] = useState<{ open: boolean; bulk: boolean; entries: Entry[] }>({ open: false, bulk: false, entries: [] });
  const now = new Date();

  // Opening a view puts only its id in the address; the view supplies the
  // filters and columns. Passing none is "All entries": inside a view that
  // clears everything it saved, otherwise it keeps the content type and
  // language the page was opened for.
  function openView(view: EntryView | undefined, replace = false) {
    setSelected([]);
    // Unsaved column edits belong to the visit, not the view: opening or
    // leaving a view shows its saved columns again.
    setLocal(undefined);
    void navigate({
      search: (prev) => ({
        page: 1,
        ...(view ? { view: view.id } : prev.view ? {} : { type: prev.type, lang: prev.lang }),
      }),
      replace,
    });
  }

  // Opening Entries applies a view named in the address, else the user's
  // default view once, and drops a view that is gone.
  useEffect(() => {
    const plan = startPlan(search, views.data, defaultApplied.current);
    if (plan.kind === 'wait') return;
    defaultApplied.current = true;
    if (plan.kind === 'apply-default') openView(plan.view, true);
    if (plan.kind === 'drop-view') {
      showToast('That saved view is no longer available.');
      void navigate({ search: { page: 1 }, replace: true });
    }
  }, [views.data, search.view]);

  function setFilter(patch: Partial<Search>, replace = false) {
    setSelected([]);
    void navigate({
      search: (prev) => {
        // Changing a filter inside a view writes the view's filters out, so the
        // change applies to them, and marks the address as edited.
        const base =
          activeView && !prev.modified ? { ...pickFilters(activeView.config), view: activeView.id, modified: true as const } : prev;
        return { ...base, ...patch, page: 1 };
      },
      replace,
    });
  }

  const statusChange = useMutation({
    mutationFn: ({ id, status }: { id: string; status: Exclude<EntryStatus, 'scheduled'> }) => setStatus(id, status),
    onSuccess: (entry) => {
      queryClient.setQueryData(entryKeys.detail(entry.id), entry);
      invalidateEntryWrites(queryClient);
      if (entry.status === 'trash') showToast(TRASH_NOTICE);
    },
  });
  const duplicate = useMutation({
    mutationFn: duplicateEntry,
    onSuccess: (copy) => {
      showToast(`Created “${copy.title}” as a draft.`);
      invalidateEntryWrites(queryClient);
    },
  });

  const download = useMutation({ mutationFn: exportEntry, meta: { errorMessage: exportErrorText }, onSuccess: saveFile });
  // A page has at most 100 rows, which is also the most one export takes.
  const exportSelected = useMutation({
    mutationFn: exportEntries,
    meta: { errorMessage: exportErrorText },
    onSuccess: (zip) => {
      saveFile(zip);
      if (zip.skipped > 0) showToast(`The zip leaves out ${entryCount(zip.skipped)} you can no longer open.`);
    },
  });

  // Runs a bulk action over the selection, 100 ids per request, keeps the
  // entries the server refused selected and names them with their reasons.
  // Returns whether every entry went through.
  async function runBulk(action: Omit<BulkInput, 'ids'>, verb: string, denied: string): Promise<boolean> {
    setBulkBusy(true);
    const titles = new Map(rows.map((e) => [e.id, e.title]));
    const failed: string[] = [];
    const refused: BulkRefusal[] = [];
    const refuse = (id: string, reason: string) => {
      failed.push(id);
      refused.push({ title: titles.get(id) ?? '', reason });
    };
    try {
      for (let i = 0; i < selected.length; i += BULK_MAX) {
        const ids = selected.slice(i, i + BULK_MAX);
        try {
          for (const r of await bulkEntries({ ...action, ids })) if (!r.ok) refuse(r.id, r.error ?? 'internal error');
        } catch (err) {
          for (const id of ids) refuse(id, errorText(err));
        }
      }
      // An entry that left the list during the request stays forgotten.
      setSelected((now) => now.filter((id) => failed.includes(id)));
      if (refused.length > 0) showToast(bulkRefusalText(verb, denied, refused));
      return refused.length === 0;
    } finally {
      setBulkBusy(false);
      invalidateEntryWrites(queryClient, entryKeys.all);
    }
  }

  async function bulkPublish() {
    await runBulk({ action: 'status', status: 'published' }, 'publish', 'you can’t publish this entry');
  }

  async function bulkTrash() {
    const notice = entersTrash(selected, Object.fromEntries(rows.map((e) => [e.id, e.status])));
    if ((await runBulk({ action: 'status', status: 'trash' }, 'trash', 'you can’t move this entry to the trash')) && notice) {
      showToast(TRASH_NOTICE);
    }
  }

  function changeStatus(entry: Entry, status: Exclude<EntryStatus, 'scheduled'>) {
    if (status === 'trash') setTrashing({ open: true, bulk: false, entries: [entry] });
    else statusChange.mutate({ id: entry.id, status });
  }

  function askBulkTrash() {
    const entries = pickedRows.filter((e) => e.status !== 'trash');
    // Those already in the trash lose nothing by it.
    if (entries.length === 0) void bulkTrash();
    else setTrashing({ open: true, bulk: true, entries });
  }

  function confirmTrash() {
    setTrashing((now) => ({ ...now, open: false }));
    // The selection as it is by then, so an entry that left the list meanwhile stays as it is.
    if (trashing.bulk) void bulkTrash();
    else for (const entry of trashing.entries) statusChange.mutate({ id: entry.id, status: 'trash' });
  }

  function select(entries: readonly Pick<Entry, 'id'>[], on: boolean) {
    const ids = new Set(entries.map((e) => e.id));
    setSelected(on ? [...new Set([...selected, ...ids])] : selected.filter((id) => !ids.has(id)));
  }

  async function bulkTag(tag: AdminTerm) {
    const count = selected.length;
    if (await runBulk({ action: 'add_tag', term_id: tag.id }, `add “${tag.name}” to`, 'you can’t tag this entry')) {
      showToast(`Added “${tag.name}” to ${count === 1 ? '1 entry' : `${count} entries`}.`);
    }
  }

  async function bulkAuthor(person: Person) {
    const count = selected.length;
    if (await runBulk({ action: 'set_author', author_id: person.id }, 'change the author of', 'you can’t change this entry')) {
      showToast(`Gave ${count === 1 ? '1 entry' : `${count} entries`} to ${person.name}.`);
    }
  }

  const title = type?.label ?? (filters.type === 'page' ? 'Pages' : filters.type === 'post' ? 'Posts' : 'Entries');
  const filtered = Boolean(filters.status || filters.author || filters.tag || filters.category || filters.q);
  const currentView: ViewConfig = { ...filters, columns };
  const shown = columns.filter((c) => c.shown);
  const importMarkdown = can(session.data, 'entries:create') && <ImportMarkdown editing={quickEdit !== undefined} />;
  const empty = <Empty type={type} importMarkdown={importMarkdown} filtered={filtered} onClear={() => setFilter(NO_FILTERS)} />;
  const fieldOf = new Map(fields.map((f) => [f.key, f]));
  const labelOf = (id: string) => (isBuiltIn(id) ? COLUMN_LABELS[id] : (fieldOf.get(id)?.label ?? id));
  const context: FieldTextContext = {
    links: page?.links,
    files: page?.files,
    readsMedia: can(session.data, 'media:upload'),
    timeZone: scheduleTimeZone(site.data?.timezone, session.data?.time_zone),
  };
  const allOnPage = rows.length > 0 && rows.every((e) => selected.includes(e.id));
  const someOnPage = rows.some((e) => selected.includes(e.id));

  return (
    <section className="el" aria-labelledby="el-title">
      <NewEntryAction type={waitingForView ? undefined : (filters.type ?? 'post')} lang={languages.create} editing={quickEdit !== undefined} />
      <div className="el-ph">
        <h1 id="el-title">{title}</h1>
        <p className="ui-num">{page ? entryCount(page.total, type) : ' '}</p>
        <span className="el-grow" />
        {!phone && importMarkdown}
      </div>

      <div className="el-bar">
        <SearchBox
          value={filters.q}
          label={`Search ${title.toLowerCase()}`}
          placeholder={phone ? `Search ${title.toLowerCase()}` : 'Search title or slug'}
          onSearch={(q, replace) => setFilter({ q }, replace)}
        />
        <div className="el-pills">
          <StageFilter page={page} value={filters.status} onChange={(status) => setFilter({ status })} />
          <AuthorFilter page={page} value={filters.author} onChange={(author) => setFilter({ author })} />
          <CategoryFilter page={page} value={filters.category} onChange={(category) => setFilter({ category })} />
          <TagFilter page={page} value={filters.tag} onChange={(tag) => setFilter({ tag })} />
        </div>
        <span className="el-grow" />
        <EntryViewsMenu activeId={search.view} modified={Boolean(search.modified)} current={currentView} onOpen={openView} />
        {/* A phone hides the page header. */}
        {phone && importMarkdown}
        {!phone && (
          <ViewMenu
            sort={filters.sort}
            onSort={(sort) => setFilter({ sort })}
            columns={columns}
            fields={fields}
            labelOf={labelOf}
            onColumns={changeColumns}
            perPage={perPage}
            onPerPage={(n) => {
              setPerPage(n);
              setFilter({});
            }}
            compact={compact}
            onCompact={setCompact}
          />
        )}
      </div>

      {selected.length > 0 && (
        <div className="el-selbar" role="toolbar" aria-label="Bulk actions">
          <span className="ui-num">{selected.length} selected</span>
          <span className="el-grow" />
          {bulkBusy && <span aria-live="polite">Working…</span>}
          {canSetStatus && (
            <Button size="sm" busy={bulkBusy} onClick={() => void bulkPublish()}>
              Publish
            </Button>
          )}
          {canTag && <BulkAddTag lang={selectionLanguage(selected, Object.fromEntries(rows.map((e) => [e.id, e.lang])))} disabled={bulkBusy} onPick={(tag) => void bulkTag(tag)} />}
          {canReassign && <BulkChangeAuthor disabled={bulkBusy} mayPick={mayBeAuthor} onPick={(person) => void bulkAuthor(person)} />}
          {canSetStatus && (
            <Button size="sm" variant="danger" busy={bulkBusy} onClick={askBulkTrash}>
              Move to trash
            </Button>
          )}
          <Button size="sm" busy={bulkBusy || exportSelected.isPending} onClick={() => exportSelected.mutate(selected)}>
            {exportSelected.isPending ? 'Exporting…' : 'Export selected'}
          </Button>
          <Button size="sm" variant="ghost" busy={bulkBusy} onClick={() => setSelected([])}>
            Clear
          </Button>
        </div>
      )}

      {list.isError ? (
        <div className="el-state" role="alert">
          <p>Could not load {title.toLowerCase()}.</p>
          <Button size="sm" onClick={() => void list.refetch()}>
            Try again
          </Button>
        </div>
      ) : phone ? (
        <EntryCards
          rows={rows}
          loading={!page}
          stale={list.isPlaceholderData}
          now={now}
          empty={empty}
          fields={shown.flatMap((c) => fieldOf.get(c.id) ?? [])}
          context={context}
          profile={session.data}
          busy={statusChange.isPending || duplicate.isPending}
          onStatus={changeStatus}
          onDuplicate={(entry) => duplicate.mutate(entry.id)}
          onDownload={(entry) => download.mutate(entry.id)}
          onQuickEdit={setQuickEdit}
        />
      ) : (
        <div className={cx('el-tbl', compact && 'el-compact')} aria-busy={list.isPlaceholderData}>
          <Table label={title}>
            <thead>
              <tr>
                <th className="el-ck">
                  <Checkbox
                    checked={allOnPage}
                    indeterminate={someOnPage && !allOnPage}
                    disabled={rows.length === 0}
                    onCheckedChange={(on) => select(rows, on)}
                  >
                    <span className="ui-sr">Select all on this page</span>
                  </Checkbox>
                </th>
                <SortableHeader field="title" sort={filters.sort} onSort={(sort) => setFilter({ sort })}>
                  Name
                </SortableHeader>
                {shown.map((c) => {
                  const field = columnSort(c.id, fieldOf);
                  return field ? (
                    <SortableHeader key={c.id} field={field} sort={filters.sort} onSort={(sort) => setFilter({ sort })} end={isBuiltIn(c.id)}>
                      {labelOf(c.id)}
                    </SortableHeader>
                  ) : (
                    <th key={c.id}>{labelOf(c.id)}</th>
                  );
                })}
                <th className="el-act">
                  <span className="ui-sr">Actions</span>
                </th>
              </tr>
            </thead>
            <tbody>
              {!page &&
                Array.from({ length: 8 }, (_, i) => (
                  <tr key={i} className="el-skel" aria-hidden>
                    <td className="el-ck">
                      <span className="el-bone el-bone-ck" />
                    </td>
                    <td>
                      <span className="el-bone el-bone-title" />
                      <span className="el-bone el-bone-slug" />
                    </td>
                    {shown.map((c) => (
                      <td key={c.id}>
                        <span className="el-bone" />
                      </td>
                    ))}
                    <td className="el-act" />
                  </tr>
                ))}
              {page && rows.length === 0 && (
                <tr>
                  <td colSpan={shown.length + 3}>{empty}</td>
                </tr>
              )}
              {rows.map((entry) => (
                <tr key={entry.id} aria-selected={selected.includes(entry.id)}>
                  <td className="el-ck">
                    <Checkbox checked={selected.includes(entry.id)} onCheckedChange={(on) => select([entry], on)}>
                      <span className="ui-sr">Select {entry.title}</span>
                    </Checkbox>
                  </td>
                  <td className="el-name">
                    <Link to="/entries/$id" params={{ id: entry.id }} className="el-name-link">
                      <span className="el-title">{entry.title}</span>
                      <span className="el-slug">/{entry.slug}</span>
                    </Link>
                  </td>
                  {shown.map((c) => {
                    const field = fieldOf.get(c.id);
                    return field ? (
                      <FieldCell key={c.id} text={fieldText(field, entry.fields?.[field.key], context)} />
                    ) : (
                      isBuiltIn(c.id) && <Cell key={c.id} column={c.id} entry={entry} now={now} />
                    );
                  })}
                  <td className="el-act">
                    <RowMenu
                      entry={entry}
                      canQuickEdit={canQuickEdit(entry, session.data)}
                      canSetStatus={session.data !== undefined && canPublish(entry, session.data)}
                      canDuplicate={can(session.data, 'entries:create')}
                      busy={statusChange.isPending || duplicate.isPending}
                      onQuickEdit={() => setQuickEdit(entry)}
                      onStatus={(status) => changeStatus(entry, status)}
                      onDuplicate={() => duplicate.mutate(entry.id)}
                      onDownload={() => download.mutate(entry.id)}
                    />
                  </td>
                </tr>
              ))}
            </tbody>
          </Table>
        </div>
      )}

      {page && page.total > 0 && (
        <Pagination
          page={clampPage(search.page, page.total, perPage)}
          perPage={perPage}
          total={page.total}
          compact
          disabled={list.isPlaceholderData}
          onPageChange={(n) => {
            setSelected([]);
            void navigate({ search: (prev) => ({ ...prev, page: n }) });
          }}
        />
      )}
      {quickEdit && (
        <QuickEditDrawer entry={quickEdit} open profile={session.data} onOpenChange={(open) => { if (!open) setQuickEdit(undefined); }} />
      )}
      <TrashDialog
        open={trashing.open}
        entries={trashing.entries}
        onCancel={() => setTrashing((now) => ({ ...now, open: false }))}
        onConfirm={confirmTrash}
      />
    </section>
  );
}

// "Add tag…" in the bulk bar. Tags belong to one language, so the action is
// off while the selection spans languages.
function BulkAddTag({ lang, disabled, onPick }: { lang: string | undefined; disabled: boolean; onPick: (tag: AdminTerm) => void }) {
  const [open, setOpen] = useState(false);
  const [q, setQ] = useState('');
  const tags = useQuery({ ...everyTermQuery('tag', lang ?? ''), enabled: open && lang !== undefined });

  if (lang === undefined) {
    return (
      <span className="el-bulk-note">
        <Button size="sm" disabled aria-describedby="el-bulk-tag-note">
          Add tag…
        </Button>
        <span id="el-bulk-tag-note">Select entries in one language to add a tag.</span>
      </span>
    );
  }
  const needle = q.trim().toLowerCase();
  const options = (tags.data ?? []).filter((t) => t.name.toLowerCase().includes(needle)).slice(0, 8);

  return (
    <Popover
      label="Add a tag to the selected entries"
      open={open}
      onOpenChange={(next) => {
        if (next && disabled) return;
        setOpen(next);
        if (!next) setQ('');
      }}
      trigger={
        <Button size="sm" busy={disabled}>
          Add tag…
        </Button>
      }
    >
      <div className="el-tag-pop">
        <input className="ui-inp" aria-label="Find a tag" placeholder="Find a tag" value={q} onChange={(e) => setQ(e.target.value)} />
        {tags.isPending ? (
          <p>Loading…</p>
        ) : tags.isError ? (
          <p>Could not load tags.</p>
        ) : options.length === 0 ? (
          <p>{(tags.data ?? []).length === 0 ? 'No tags in this language yet.' : 'No matches.'}</p>
        ) : (
          <ul>
            {options.map((t) => (
              <li key={t.id}>
                <button
                  type="button"
                  className="ui-mi"
                  onClick={() => {
                    setOpen(false);
                    setQ('');
                    onPick(t);
                  }}
                >
                  {t.name}
                </button>
              </li>
            ))}
          </ul>
        )}
      </div>
    </Popover>
  );
}

// "Change author…" in the bulk bar, for roles that may edit anyone's entries.
function BulkChangeAuthor({
  disabled,
  mayPick,
  onPick,
}: {
  disabled: boolean;
  mayPick: (person: Person) => boolean;
  onPick: (person: Person) => void;
}) {
  const [open, setOpen] = useState(false);
  const [q, setQ] = useState('');
  const people = useQuery({ ...authorPeopleQuery(q.trim()), enabled: open });
  const options = (people.data ?? []).filter(mayPick);

  return (
    <Popover
      label="Change the author of the selected entries"
      open={open}
      onOpenChange={(next) => {
        if (next && disabled) return;
        setOpen(next);
        if (!next) setQ('');
      }}
      trigger={
        <Button size="sm" busy={disabled}>
          Change author…
        </Button>
      }
    >
      <div className="el-tag-pop">
        <input className="ui-inp" aria-label="Find a person" placeholder="Find a person" value={q} onChange={(e) => setQ(e.target.value)} />
        {people.isPending ? (
          <p>Loading…</p>
        ) : people.isError ? (
          <p>Could not load people.</p>
        ) : options.length === 0 ? (
          <p>No matches.</p>
        ) : (
          <ul>
            {options.map((p) => (
              <li key={p.id}>
                <button
                  type="button"
                  className="ui-mi"
                  onClick={() => {
                    setOpen(false);
                    setQ('');
                    onPick(p);
                  }}
                >
                  <span className="el-person">
                    <Avatar name={p.name} />
                    {p.name}
                  </span>
                </button>
              </li>
            ))}
          </ul>
        )}
      </div>
    </Popover>
  );
}

// The type is undefined until the saved view that decides it has loaded.
// `editing` is true while quick edit is open over the list, with text in it.
function NewEntryAction({ type, lang, editing }: { type: Entry['type'] | undefined; lang: string | undefined; editing: boolean }) {
  const navigate = useNavigate();
  const { here, sameUser, stillAt, offer } = useCreatedEntry();
  const queryClient = useQueryClient();
  const { data: session } = useQuery(sessionQuery);
  const { data: model } = useQuery(contentModelQuery);
  const declared = contentType(model, type);
  const fields = visibleFields(declared, session);
  // Nobody saw the defaults here, so the API fills in its own.
  const withoutDefault = fields.filter((f) => f.default === undefined);
  const initialFields = newFields(withoutDefault, defaultFieldValues(withoutDefault));
  const create = useMutation({
    mutationFn: ({ key, language }: { key: string; language: string }) =>
      createEntry({
        type: key,
        lang: language,
        slug: untitledSlug(),
        title: 'Untitled',
        body: [],
        seo: {},
        ...(Object.keys(initialFields).length > 0 && { fields: initialFields }),
      }),
    onMutate: here,
    onSuccess: (entry, _sent, from) => {
      if (!sameUser(from)) return;
      queryClient.setQueryData(entryKeys.detail(entry.id), entry);
      void queryClient.invalidateQueries({ queryKey: entryKeys.lists() });
      if (stillAt(from) && !editing) void navigate({ to: '/entries/$id', params: { id: entry.id } });
      else offer(entry);
    },
  });
  const label = `New ${declared?.singular ?? type ?? 'entry'}`;
  // The API stores no entry without its required fields, so those are asked for first.
  const asksFirst = missingFields(fields, defaultFieldValues(fields)).length > 0;
  const start = () => {
    if (!declared || !lang) return;
    if (asksFirst) void navigate({ to: '/entries/new', search: { type: declared.key } });
    else create.mutate({ key: declared.key, language: lang });
  };
  const disabled = !declared || !lang;
  if (!can(session, 'entries:create')) return null;
  return (
    <PageAction>
      <Button variant="primary" className="el-new-full" busy={create.isPending} disabled={disabled} onClick={start}>
        <Plus size={16} className="ui-icon" aria-hidden />
        {label}
      </Button>
      <IconButton label={label} bordered className="el-new-icon" busy={create.isPending} disabled={disabled} onClick={start}>
        <Plus size={16} className="ui-icon" aria-hidden />
      </IconButton>
    </PageAction>
  );
}

function SearchBox({
  value,
  label,
  placeholder,
  onSearch,
}: {
  value: string | undefined;
  label: string;
  placeholder: string;
  // replace is true for the debounced search, so typing leaves one history entry alone.
  onSearch: (q: string | undefined, replace: boolean) => void;
}) {
  const [text, setText] = useState(value ?? '');
  const committed = useRef(value);
  const timer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
  useEffect(() => {
    if (value !== committed.current) {
      clearTimeout(timer.current);
      setText(value ?? '');
    }
    committed.current = value;
  }, [value]);
  useEffect(() => () => clearTimeout(timer.current), []);

  function commit(raw: string, replace: boolean) {
    clearTimeout(timer.current);
    const q = raw.trim() || undefined;
    if (q === value) return;
    committed.current = q;
    onSearch(q, replace);
  }

  function schedule(raw: string) {
    clearTimeout(timer.current);
    timer.current = setTimeout(() => commit(raw, true), 300);
  }

  return (
    <label className="el-search">
      <Search size={16} className="ui-icon" aria-hidden />
      <input
        type="search"
        aria-label={label}
        placeholder={placeholder}
        value={text}
        maxLength={200}
        onChange={(e) => {
          setText(e.target.value);
          schedule(e.target.value);
        }}
        onKeyDown={(e) => {
          if (e.key === 'Enter') commit(e.currentTarget.value, false);
        }}
        onBlur={(e) => commit(e.currentTarget.value, false)}
      />
    </label>
  );
}

const ANY = '';

function StageFilter({
  page,
  value,
  onChange,
}: {
  page: EntryPage | undefined;
  value: EntryStatus | undefined;
  onChange: (status: EntryStatus | undefined) => void;
}) {
  return (
    <Menu label="Stage" trigger={<FilterPill label="Stage" {...(value && { value: STAGES[value].label })} />}>
      <MenuRadioGroup label="Stage" value={value ?? ANY} onValueChange={(next) => onChange(STATUSES.find((s) => s === next))}>
        <MenuRadioItem value={ANY}>Any stage</MenuRadioItem>
        {STATUSES.map((s) => (
          <MenuRadioItem key={s} value={s} meta={page?.status_counts[s]}>
            <StageBadge status={s} />
          </MenuRadioItem>
        ))}
      </MenuRadioGroup>
    </Menu>
  );
}

function AuthorFilter({
  page,
  value,
  onChange,
}: {
  page: EntryPage | undefined;
  value: string | undefined;
  onChange: (author: string | undefined) => void;
}) {
  // Entries whose author was deleted are counted but cannot be filtered by.
  const authors = (page?.author_counts ?? []).flatMap((a) => (a.id ? [{ id: a.id, name: a.name, count: a.count }] : []));
  const chosen = authors.find((a) => a.id === value);
  return (
    <Menu label="Author" trigger={<FilterPill label="Author" {...(value && { value: chosen?.name ?? 'Someone' })} />}>
      <MenuRadioGroup label="Author" value={value ?? ANY} onValueChange={(next) => onChange(next || undefined)}>
        <MenuRadioItem value={ANY}>Anyone</MenuRadioItem>
        {authors.map((a) => (
          <MenuRadioItem key={a.id} value={a.id} meta={a.count}>
            <span className="el-person">
              <Avatar name={a.name} />
              {a.name}
            </span>
          </MenuRadioItem>
        ))}
      </MenuRadioGroup>
    </Menu>
  );
}

function TagFilter({
  page,
  value,
  onChange,
}: {
  page: EntryPage | undefined;
  value: string | undefined;
  onChange: (tag: string | undefined) => void;
}) {
  const tags = page?.tag_counts ?? [];
  const chosen = tags.find((t) => t.id === value);
  return (
    <Menu label="Tag" trigger={<FilterPill label="Tag" {...(value && { value: chosen?.name ?? 'Tag' })} />}>
      <MenuRadioGroup label="Tag" value={value ?? ANY} onValueChange={(next) => onChange(next || undefined)}>
        <MenuRadioItem value={ANY}>Any tag</MenuRadioItem>
        {tags.map((t) => (
          <MenuRadioItem key={t.id} value={t.id} meta={t.count}>
            {t.name}
          </MenuRadioItem>
        ))}
      </MenuRadioGroup>
      {tags.length === 0 && <p className="el-menu-note">No tags on these entries.</p>}
    </Menu>
  );
}

function CategoryFilter({
  page,
  value,
  onChange,
}: {
  page: EntryPage | undefined;
  value: string | undefined;
  onChange: (category: string | undefined) => void;
}) {
  const categories = page?.category_counts ?? [];
  const chosen = categories.find((c) => c.id === value);
  return (
    <Menu label="Category" trigger={<FilterPill label="Category" {...(value && { value: chosen?.name ?? 'Category' })} />}>
      <MenuRadioGroup label="Category" value={value ?? ANY} onValueChange={(next) => onChange(next === ANY ? undefined : next)}>
        <MenuRadioItem value={ANY}>Any category</MenuRadioItem>
        {categories.map((c) => (
          <MenuRadioItem key={c.id} value={c.id} meta={c.count}>
            {c.name}
          </MenuRadioItem>
        ))}
      </MenuRadioGroup>
      {categories.length === 0 && <p className="el-menu-note">No categories on these entries.</p>}
    </Menu>
  );
}

function ViewMenu({
  sort,
  onSort,
  columns,
  fields,
  labelOf,
  onColumns,
  perPage,
  onPerPage,
  compact,
  onCompact,
}: {
  sort: Search['sort'];
  onSort: (sort: Search['sort']) => void;
  columns: Column[];
  fields: readonly ContentField[];
  labelOf: (id: string) => string;
  onColumns: (columns: Column[]) => void;
  perPage: PageSize;
  onPerPage: (perPage: PageSize) => void;
  compact: boolean;
  onCompact: (compact: boolean) => void;
}) {
  const { field, descending } = splitSort(sort);
  const sorts = sortFields(fields);
  const words = sortWords(field, fields.find((f) => f.key === sortedField(sort))?.kind);
  return (
    <Popover
      label="View options"
      align="end"
      className="el-view"
      trigger={
        <Button size="sm" className="el-view-btn">
          <Columns3 size={14} className="ui-icon" aria-hidden />
          View
        </Button>
      }
    >
      <div className="el-view-sort">
        <Select
          label="Sort by"
          options={sorts}
          value={field}
          onValueChange={(next) => {
            const f = sorts.find((s) => s.value === next)?.value;
            if (f) onSort(joinSort(f, descending));
          }}
        />
        <Segmented
          label="Sort direction"
          value={descending ? 'desc' : 'asc'}
          onValueChange={(next) => onSort(joinSort(field, next === 'desc'))}
          options={[
            { value: 'desc', label: words[0] },
            { value: 'asc', label: words[1] },
          ]}
        />
      </div>
      <div className="ui-msep" />
      <div className="ui-mh">Columns</div>
      <ul className="el-cols">
        <li className="el-col">
          <GripVertical size={14} className="ui-icon" aria-hidden />
          <span className="el-grow">Name</span>
          <span className="el-col-fixed">Always shown</span>
        </li>
        {columns.map((c, i) => (
          <li
            key={c.id}
            className="el-col"
            draggable
            onDragStart={(e) => e.dataTransfer.setData('text/plain', c.id)}
            onDragOver={(e) => e.preventDefault()}
            onDrop={(e) => {
              e.preventDefault();
              onColumns(moveColumnTo(columns, e.dataTransfer.getData('text/plain'), c.id));
            }}
          >
            <GripVertical size={14} className="ui-icon" aria-hidden />
            <span className="el-grow">{labelOf(c.id)}</span>
            <Switch checked={c.shown} onCheckedChange={(on) => onColumns(columns.map((x) => (x.id === c.id ? { ...x, shown: on } : x)))}>
              <span className="ui-sr">Show {labelOf(c.id)}</span>
            </Switch>
            <ColumnMover
              name={labelOf(c.id)}
              first={i === 0}
              last={i === columns.length - 1}
              onMove={(by) => onColumns(moveColumn(columns, c.id, by))}
            />
          </li>
        ))}
      </ul>
      <div className="ui-msep" />
      <div className="el-view-row">
        <span>Rows per page</span>
        <Segmented
          label="Rows per page"
          value={String(perPage)}
          onValueChange={(next) => onPerPage(PAGE_SIZES.find((n) => String(n) === next) ?? 50)}
          options={PAGE_SIZES.map((n) => ({ value: String(n), label: String(n) }))}
        />
      </div>
      <div className="el-view-row">
        <span>Compact rows</span>
        <Switch checked={compact} onCheckedChange={onCompact}>
          <span className="ui-sr">Compact rows</span>
        </Switch>
      </div>
      <p className="ui-help el-view-help">Drag a column, or use the arrows, to reorder.</p>
    </Popover>
  );
}

function ColumnMover({ name, first, last, onMove }: { name: string; first: boolean; last: boolean; onMove: (by: -1 | 1) => void }) {
  return (
    <span className="el-move">
      <IconButton label={`Move ${name} up`} disabled={first} onClick={() => onMove(-1)}>
        <ChevronUp size={13} className="ui-icon" aria-hidden />
      </IconButton>
      <IconButton label={`Move ${name} down`} disabled={last} onClick={() => onMove(1)}>
        <ChevronDown size={13} className="ui-icon" aria-hidden />
      </IconButton>
    </span>
  );
}

// What clicking a column's header sorts by, or undefined for a column without a sort.
function columnSort(id: string, fields: ReadonlyMap<string, ContentField>): SortField | undefined {
  if (id === 'updated') return 'updated_at';
  if (id === 'published') return 'publish_date';
  return fields.get(id)?.sortable ? `fields.${id}` : undefined;
}

function SortableHeader({
  field,
  sort,
  onSort,
  end = false,
  children,
}: {
  field: SortField;
  sort: Search['sort'];
  onSort: (sort: Search['sort']) => void;
  end?: boolean;
  children: ReactNode;
}) {
  const current = splitSort(sort);
  const on = current.field === field;
  // The built-in dates start newest first; names and custom fields start with the lowest.
  const firstDescending = field !== 'title' && !field.startsWith('fields.');
  const sorted = on ? (current.descending ? 'descending' : 'ascending') : undefined;
  return (
    <SortHeader
      {...(sorted && { sorted })}
      {...(end && { className: 'el-end' })}
      onSort={() => onSort(joinSort(field, on ? !current.descending : firstDescending))}
    >
      {children}
    </SortHeader>
  );
}

function FieldCell({ text }: { text: string }) {
  return (
    <td>
      <span className="el-field" title={text}>
        {text}
      </span>
    </td>
  );
}

function Cell({ column, entry, now }: { column: BuiltInColumn; entry: Entry; now: Date }) {
  switch (column) {
    case 'stage':
      return (
        <td>
          <StageBadge status={entry.status} />{' '}
          <UnpublishedChangesBadge entry={entry} />
          <EntryReviewBadge state={entry.review_state} />
          <PurgeNote entry={entry} now={now} className="el-time" />
        </td>
      );
    case 'note':
      return (
        <td className="el-note">
          {entry.revision_note}
          {entry.schedule_failure_reason && <div>Scheduler: not published, {entry.schedule_failure_reason}</div>}
        </td>
      );
    case 'author':
      return (
        <td>
          {entry.author && (
            <span className="el-person">
              <Avatar name={entry.author.name} {...(entry.author.avatar_url && { src: entry.author.avatar_url })} />
              {entry.author.name}
            </span>
          )}
        </td>
      );
    case 'by':
      return (
        <td>
          <UpdatedBy entry={entry} />
        </td>
      );
    case 'updated':
      return (
        <td className="ui-num el-time">
          <time dateTime={entry.updated_at} title={formatDateTime(entry.updated_at)}>
            {relativeTime(entry.updated_at, now)}
          </time>
        </td>
      );
    case 'tags':
      return <td className="el-note">{(entry.tags ?? []).map((t) => t.name).join(', ')}</td>;
    case 'categories':
      return <td className="el-note">{(entry.categories ?? []).map((t) => t.name).join(', ')}</td>;
    case 'lang':
      return <td className="el-lang">{entry.lang.toUpperCase()}</td>;
    case 'published': {
      const at = entry.published_at ?? entry.publish_at;
      return <td className="ui-num el-time">{at ? relativeTime(at, now) : ''}</td>;
    }
  }
}

function PurgeNote({ entry, now, className }: { entry: Entry; now: Date; className: string }) {
  if (!entry.purge_at) return null;
  return <span className={className}> {purgeLabel(entry.purge_at, now)}</span>;
}

function StageBadge({ status }: { status: EntryStatus }) {
  const stage = STAGES[status];
  return <span className={`ui-stage ui-stage-${stage.tone}`}>{stage.label}</span>;
}

function UnpublishedChangesBadge({ entry }: { entry: Entry }) {
  if (entry.status !== 'published' || !entry.has_draft) return null;
  return <Badge>Unpublished changes</Badge>;
}

function EntryReviewBadge({ state }: { state: Entry['review_state'] }) {
  const review = reviewBadge(state);
  return review && <span className={`ui-stage ui-stage-${review.tone}`}>{review.label}</span>;
}

function UpdatedBy({ entry }: { entry: Entry }) {
  const by = entry.updated_by;
  if (!by) return null;
  if (by.agent) {
    return (
      <span className="el-person" title={`${by.agent} for ${by.name}`}>
        <AgentName name={by.agent} />
      </span>
    );
  }
  return (
    <span className="el-person">
      <Avatar name={by.name} {...(by.avatar_url && { src: by.avatar_url })} />
      {by.name}
    </span>
  );
}

function RowMenu({
  entry,
  canQuickEdit,
  canSetStatus,
  canDuplicate,
  busy,
  onQuickEdit,
  onStatus,
  onDuplicate,
  onDownload,
}: {
  entry: Entry;
  canQuickEdit: boolean;
  // Trashing and restoring are status changes, which need the publish right.
  canSetStatus: boolean;
  canDuplicate: boolean;
  busy: boolean;
  onQuickEdit: () => void;
  onStatus: (status: Exclude<EntryStatus, 'scheduled'>) => void;
  onDuplicate: () => void;
  onDownload: () => void;
}) {
  const navigate = useNavigate();
  return (
    <Menu
      label={`Actions for ${entry.title}`}
      trigger={
        <IconButton label={`Actions for ${entry.title}`}>
          <Ellipsis size={16} className="ui-icon" aria-hidden />
        </IconButton>
      }
    >
      {canQuickEdit && <MenuItem onClick={onQuickEdit}>Quick edit</MenuItem>}
      <MenuItem onClick={() => void navigate({ to: '/entries/$id', params: { id: entry.id } })}>Edit</MenuItem>
      {canDuplicate && (
        <MenuItem disabled={busy} onClick={onDuplicate}>
          Duplicate
        </MenuItem>
      )}
      <MenuItem onClick={onDownload}>Download as Markdown</MenuItem>
      {canSetStatus && (
        <>
          <MenuSeparator />
          {entry.status === 'trash' ? (
            <MenuItem disabled={busy} onClick={() => onStatus('draft')}>
              Restore as draft
            </MenuItem>
          ) : (
            <MenuItem danger disabled={busy} onClick={() => onStatus('trash')}>
              Move to trash
            </MenuItem>
          )}
        </>
      )}
    </Menu>
  );
}

function EntryCards({
  rows,
  loading,
  stale,
  now,
  empty,
  fields,
  context,
  profile,
  busy,
  onQuickEdit,
  onStatus,
  onDuplicate,
  onDownload,
}: {
  rows: Entry[];
  loading: boolean;
  stale: boolean;
  now: Date;
  empty: ReactNode;
  // The custom fields among the shown columns.
  fields: readonly ContentField[];
  context: FieldTextContext;
  profile: Profile | undefined;
  busy: boolean;
  onQuickEdit: (entry: Entry) => void;
  onStatus: (entry: Entry, status: Exclude<EntryStatus, 'scheduled'>) => void;
  onDuplicate: (entry: Entry) => void;
  onDownload: (entry: Entry) => void;
}) {
  if (loading) {
    return (
      <ul className="el-cards" aria-hidden>
        {Array.from({ length: 6 }, (_, i) => (
          <li key={i} className="el-card el-skel">
            <span className="el-bone el-bone-title" />
            <span className="el-bone el-bone-slug" />
          </li>
        ))}
      </ul>
    );
  }
  if (rows.length === 0) return <div className="el-cards-empty">{empty}</div>;
  return (
    <ul className="el-cards" aria-busy={stale}>
      {rows.map((entry) => (
        <li key={entry.id} className="el-card-item">
          <Link to="/entries/$id" params={{ id: entry.id }} className="el-card">
            <span className="el-card-top">
              <span className="el-title">{entry.title}</span>
              <time className="el-card-time" dateTime={entry.updated_at}>
                {relativeTime(entry.updated_at, now)}
              </time>
            </span>
            <span className="el-card-meta">
              <StageBadge status={entry.status} />
              <UnpublishedChangesBadge entry={entry} />
              <EntryReviewBadge state={entry.review_state} />
              <PurgeNote entry={entry} now={now} className="el-card-time" />
              <span className="el-slug">/{entry.slug}</span>
            </span>
            <CardFields entry={entry} fields={fields} context={context} />
          </Link>
          <span className="el-card-actions">
            <RowMenu
              entry={entry}
              canQuickEdit={canQuickEdit(entry, profile)}
              canSetStatus={profile !== undefined && canPublish(entry, profile)}
              canDuplicate={can(profile, 'entries:create')}
              busy={busy}
              onQuickEdit={() => onQuickEdit(entry)}
              onStatus={(status) => onStatus(entry, status)}
              onDuplicate={() => onDuplicate(entry)}
              onDownload={() => onDownload(entry)}
            />
          </span>
        </li>
      ))}
    </ul>
  );
}

function CardFields({ entry, fields, context }: { entry: Entry; fields: readonly ContentField[]; context: FieldTextContext }) {
  const values = fields.map((f) => ({ field: f, text: fieldText(f, entry.fields?.[f.key], context) })).filter((v) => v.text !== '');
  if (values.length === 0) return null;
  return (
    <span className="el-card-fields">
      {values.map(({ field, text }) => (
        <span key={field.key}>
          {field.label}: {text}
        </span>
      ))}
    </span>
  );
}

function Empty({
  type,
  importMarkdown,
  filtered,
  onClear,
}: {
  type: ContentType | undefined;
  // False for a person who may not create entries.
  importMarkdown: ReactNode;
  filtered: boolean;
  onClear: () => void;
}) {
  const plural = type?.plural ?? 'entries';
  if (filtered) {
    return (
      <div className="el-state">
        <p>No {plural} match these filters.</p>
        <Button size="sm" onClick={onClear}>
          Clear filters
        </Button>
      </div>
    );
  }
  return (
    <div className="el-state">
      <p>
        No {plural} yet. {importMarkdown ? `“New ${type?.singular ?? 'post'}” starts your first one.` : 'They show up here once someone adds one.'}
      </p>
      {importMarkdown}
    </div>
  );
}

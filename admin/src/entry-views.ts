import { queryOptions } from '@tanstack/react-query';
import { z } from 'zod';
import { api, type Fetcher } from './api';
import { Column } from './entry-list';
import { EntrySort, EntryTypeKey, STATUSES } from './entries';

// What a view remembers about the entries list. Every field is optional, so a
// view saved before a filter existed still opens.
export const ViewConfig = z.object({
  type: EntryTypeKey.optional().catch(undefined),
  lang: z.string().min(1).optional().catch(undefined),
  status: z.enum(STATUSES).optional().catch(undefined),
  author: z.uuid().optional().catch(undefined),
  tag: z.uuid().optional().catch(undefined),
  category: z.uuid().optional().catch(undefined),
  q: z.string().min(1).optional().catch(undefined),
  sort: EntrySort.optional().catch(undefined),
  // Which columns exist depends on the type, so completeColumns drops one it does not have.
  columns: z.array(Column).optional().catch(undefined),
});

export type ViewConfig = z.infer<typeof ViewConfig>;

// The filters of the entries list: a view's config without its columns.
export type EntryFilters = Omit<ViewConfig, 'columns'>;

export function pickFilters(from: EntryFilters): EntryFilters {
  const { type, lang, status, author, tag, category, q, sort } = from;
  return { type, lang, status, author, tag, category, q, sort };
}

const EntryView = z.object({
  id: z.uuid(),
  name: z.string(),
  shared: z.boolean(),
  can_edit: z.boolean(),
  config: z.unknown().transform((raw) => ViewConfig.parse(raw ?? {})),
});

export type EntryView = z.infer<typeof EntryView>;

const ViewPage = z.object({
  data: z.object({
    views: z.array(EntryView),
    total: z.number(),
    default_view_id: z.uuid().nullable(),
    default_view: EntryView.nullable(),
    can_save: z.boolean(),
    can_share: z.boolean(),
  }),
});

// Every view the caller can see, the default among them, and what they may write.
export type ViewData = {
  views: EntryView[];
  defaultId: string | null;
  defaultView: EntryView | undefined;
  canSave: boolean;
  canShare: boolean;
};

export const VIEWS_PAGE = 100;

export const entryViewKeys = { all: ['entry-views'] as const, columns: ['entry-columns'] as const };

// The list is paged by the server; read every page so the picker reaches
// each view, and use the default the first page resolves.
export async function fetchEntryViews(signal?: AbortSignal, fetcher?: Fetcher): Promise<ViewData> {
  const views: EntryView[] = [];
  let first: z.infer<typeof ViewPage>['data'] | undefined;
  for (;;) {
    const q = new URLSearchParams({ limit: String(VIEWS_PAGE), offset: String(views.length) });
    const page = ViewPage.parse(await api<unknown>(`/entry-views?${q}`, signal ? { signal } : {}, fetcher)).data;
    first ??= page;
    views.push(...page.views);
    if (page.views.length === 0 || views.length >= page.total) break;
  }
  return {
    views,
    defaultId: first.default_view_id,
    defaultView: first.default_view ?? undefined,
    canSave: first.can_save,
    canShare: first.can_share,
  };
}

export const entryViewsQuery = queryOptions({
  queryKey: entryViewKeys.all,
  queryFn: ({ signal }) => fetchEntryViews(signal),
});

// The filters the list runs with. A view opened by its address (?view=<id>)
// supplies them, so the saved view is what a bookmark restores; once the
// person changes a filter the address carries them all and `modified`.
export type ListSearch = EntryFilters & { view?: string | undefined; modified?: boolean | undefined };

export function effectiveFilters(search: ListSearch, view: EntryView | undefined): EntryFilters {
  return pickFilters(view && !search.modified ? view.config : search);
}

export type StartPlan =
  | { kind: 'wait' }
  | { kind: 'stay' }
  | { kind: 'drop-view' }
  | { kind: 'apply-default'; view: EntryView };

// What opening Entries does about views. A view in the address wins over the
// default; the default applies only to an address with no filters, and only
// on the first visit of this page.
export function startPlan(search: ListSearch, data: ViewData | undefined, defaultApplied: boolean): StartPlan {
  if (!data) return { kind: 'wait' };
  if (search.view) return data.views.some((v) => v.id === search.view) ? { kind: 'stay' } : { kind: 'drop-view' };
  const untouched = !Object.values(pickFilters(search)).some(Boolean);
  const target = data.defaultView ?? data.views.find((v) => v.id === data.defaultId);
  if (!defaultApplied && untouched && target) return { kind: 'apply-default', view: target };
  return { kind: 'stay' };
}

export type ViewInput = { name: string; shared?: boolean; config: ViewConfig };

export async function createEntryView(input: ViewInput): Promise<EntryView> {
  const body = await api<unknown>('/entry-views', { method: 'POST', body: JSON.stringify(input) });
  return z.object({ data: EntryView }).parse(body).data;
}

// Without config the stored one stays, so a rename never drops a setting this
// version of the admin does not know.
export async function updateEntryView(id: string, input: { name: string; config?: ViewConfig }): Promise<void> {
  await api(`/entry-views/${id}`, { method: 'PUT', body: JSON.stringify(input) });
}

export async function deleteEntryView(id: string): Promise<void> {
  await api(`/entry-views/${id}`, { method: 'DELETE' });
}

export async function setDefaultEntryView(id: string | null): Promise<void> {
  await api('/entry-views/default', { method: 'PUT', body: JSON.stringify({ view_id: id }) });
}

// The columns a person chose, kept on the server per user and content type;
// null when they never chose any.
export type ColumnScope = 'all' | 'post' | 'page';

// Undefined for another declared type: the API keeps choices for posts, pages
// and all entries only.
export function columnScope(type: string | undefined): ColumnScope | undefined {
  if (type === undefined) return 'all';
  return type === 'post' || type === 'page' ? type : undefined;
}

export const entryColumnsQuery = (scope: ColumnScope) =>
  queryOptions({
    queryKey: [...entryViewKeys.columns, scope],
    queryFn: async ({ signal }): Promise<Column[] | null> => {
      const body = z
        .object({ data: z.object({ columns: z.array(Column) }) })
        .parse(await api<unknown>(`/entry-views/columns?type=${scope}`, { signal }));
      return body.data.columns.length === 0 ? null : body.data.columns;
    },
  });

export async function saveEntryColumns(scope: ColumnScope, columns: Column[]): Promise<void> {
  await api('/entry-views/columns', { method: 'PUT', body: JSON.stringify({ type: scope, columns }) });
}

import { zodResolver } from '@hookform/resolvers/zod';
import { keepPreviousData, noop, useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { createFileRoute, useBlocker } from '@tanstack/react-router';
import { Ban, MoreHorizontal, Pencil, Plus, Trash2 } from 'lucide-react';
import { useState } from 'react';
import { Controller, useForm } from 'react-hook-form';
import { z } from 'zod';
import { ApiError } from '../../api';
import { applyServerErrors } from '../../form-errors';
import { formatDateTime } from '../../format';
import {
  deleteRedirect,
  ignoreNotFound,
  isPatternSource,
  markNotFoundSeen,
  MATCH_KINDS,
  notFoundListQuery,
  PAGE_SIZE,
  type Redirect,
  REDIRECT_STATUSES,
  redirectCountsQuery,
  redirectKeys,
  redirectListQuery,
  saveRedirect,
} from '../../redirects';
import { showToast } from '../../toast';
import { Badge, FilterPill } from '../../ui/Badge';
import { Button, IconButton } from '../../ui/Button';
import { Checkbox } from '../../ui/Choice';
import { Field, FormAlert, Input } from '../../ui/Field';
import { rangeText } from '../../ui/helpers';
import { Menu, MenuItem, MenuRadioGroup, MenuRadioItem, MenuSeparator } from '../../ui/Menu';
import { Dialog, DialogClose } from '../../ui/Overlay';
import { EmptyState, NewAction, Page, PageHeader, PrevNext, SearchBox, SkeletonRows, Toolbar } from '../../ui/Page';
import { Select } from '../../ui/Select';
import { Table } from '../../ui/Table';
import { Tabs } from '../../ui/Tabs';
import '../../screens.css';

const RedirectSearch = z.object({
  tab: z.enum(['redirects', 'not-found']).default('redirects').catch('redirects'),
  page: z.number().int().positive().default(1).catch(1),
  q: z.string().min(1).optional().catch(undefined),
  match: z.enum(MATCH_KINDS).optional().catch(undefined),
  type: z.literal(REDIRECT_STATUSES).optional().catch(undefined),
  new: z.boolean().optional().catch(undefined),
  ignored: z.boolean().optional().catch(undefined),
  bots: z.boolean().optional().catch(undefined),
});
type Search = z.infer<typeof RedirectSearch>;

export const Route = createFileRoute('/_app/redirects')({
  validateSearch: RedirectSearch,
  loaderDeps: ({ search }) => search,
  loader: ({ context, deps }) => {
    void context.queryClient.query(redirectCountsQuery).catch(noop);
    if (deps.tab === 'redirects') void context.queryClient.query(redirectListQuery(deps)).catch(noop);
    else void context.queryClient.query(notFoundListQuery(deps)).catch(noop);
  },
  component: RedirectsPage,
});

const STATUS_LABELS: Record<Redirect['status'], string> = {
  301: '301 Moved permanently',
  302: '302 Found',
  307: '307 Temporary',
  410: '410 Gone',
  451: '451 Unavailable for legal reasons',
};
const STATUS_OPTIONS = REDIRECT_STATUSES.map((s) => ({ value: String(s), label: STATUS_LABELS[s] }));
const MATCH_LABELS: Record<Redirect['match_kind'], string> = { exact: 'Exact', pattern: 'Pattern' };

type FormTarget = { id?: string; values: RedirectFormValues };

function RedirectsPage() {
  const search = Route.useSearch();
  const navigate = Route.useNavigate();
  const counts = useQuery(redirectCountsQuery);
  const [editing, setEditing] = useState<FormTarget | null>(null);
  const create = (path = '') => setEditing({ values: { source_path: path, target: '', status: 301 } });

  return (
    <Page className="rd">
      <NewAction label="New redirect" onClick={() => create()} />
      <PageHeader
        title="Redirects"
        sub="Send visitors from an old address to a new one, and see which missing pages they hit."
      />
      <Tabs
        label="Redirect views"
        value={search.tab}
        onValueChange={(tab) => {
          const next = RedirectSearch.shape.tab.parse(tab);
          void navigate({ search: { tab: next, page: 1 } });
        }}
        tabs={[
          { value: 'redirects', label: 'Redirects', ...(counts.data && { count: counts.data.redirects }) },
          {
            value: 'not-found',
            label: '404 log',
            ...(counts.data?.not_found_new ? { count: counts.data.not_found_new } : {}),
          },
        ]}
      />

      {search.tab === 'redirects' ? (
        <RedirectList search={search} onEdit={setEditing} />
      ) : (
        <NotFoundList search={search} onCreate={create} />
      )}

      {editing && <RedirectForm target={editing} onDone={() => setEditing(null)} />}
    </Page>
  );
}

function loadError(error: Error | null, fallback: string): string {
  return error instanceof ApiError && error.status === 403 ? 'Your role cannot manage redirects.' : fallback;
}

function useSetFilter() {
  const navigate = Route.useNavigate();
  return (patch: Partial<Search>) => void navigate({ search: (prev) => ({ ...prev, ...patch, page: 1 }) });
}

function usePager() {
  const navigate = Route.useNavigate();
  return {
    onPrev: () => void navigate({ search: (prev) => ({ ...prev, page: prev.page - 1 }) }),
    onNext: () => void navigate({ search: (prev) => ({ ...prev, page: prev.page + 1 }) }),
  };
}

function RedirectList({ search, onEdit }: { search: Search; onEdit: (t: FormTarget) => void }) {
  const setFilter = useSetFilter();
  const pager = usePager();
  const queryClient = useQueryClient();
  const { data, error, isPending, isError, isPlaceholderData } = useQuery({
    ...redirectListQuery(search),
    placeholderData: keepPreviousData,
  });
  const [deleting, setDeleting] = useState<Redirect | null>(null);
  const remove = useMutation({
    mutationFn: (r: Redirect) => deleteRedirect(r.id),
    onSuccess: () => {
      setDeleting(null);
      void queryClient.invalidateQueries({ queryKey: redirectKeys.lists() });
      void queryClient.invalidateQueries({ queryKey: redirectKeys.counts() });
    },
  });
  const rows = data?.data ?? [];
  const total = data?.totals.total ?? 0;

  return (
    <>
      <Toolbar>
        <SearchBox label="Search redirects" placeholder="Search from or to" value={search.q} onCommit={(q) => setFilter({ q })} />
        <Menu
          label="Match"
          trigger={<FilterPill label="Match" {...(search.match && { value: MATCH_LABELS[search.match] })} />}
        >
          <MenuRadioGroup
            label="Match"
            value={search.match ?? ''}
            onValueChange={(v) => setFilter({ match: RedirectSearch.shape.match.parse(v || undefined) })}
          >
            <MenuRadioItem value="">Exact and pattern</MenuRadioItem>
            {MATCH_KINDS.map((m) => (
              <MenuRadioItem key={m} value={m}>
                {MATCH_LABELS[m]}
              </MenuRadioItem>
            ))}
          </MenuRadioGroup>
        </Menu>
        <Menu label="Status" trigger={<FilterPill label="Status" {...(search.type && { value: String(search.type) })} />}>
          <MenuRadioGroup
            label="Status"
            value={search.type ? String(search.type) : ''}
            onValueChange={(v) => setFilter({ type: RedirectSearch.shape.type.parse(v ? Number(v) : undefined) })}
          >
            <MenuRadioItem value="">Any status</MenuRadioItem>
            {REDIRECT_STATUSES.map((s) => (
              <MenuRadioItem key={s} value={String(s)}>
                {STATUS_LABELS[s]}
              </MenuRadioItem>
            ))}
          </MenuRadioGroup>
        </Menu>
      </Toolbar>

      {isError && !data ? (
        <div className="ui-tbl-wrap">
          <div className="pg-empty" role="alert">
            <p className="pg-empty-t">{loadError(error, 'Could not load redirects.')}</p>
          </div>
        </div>
      ) : (
        <div className="pg-tbl pg-wide pg-stack">
          <Table label="Redirects">
            <thead>
              <tr>
                <th scope="col">From</th>
                <th scope="col">To</th>
                <th scope="col">Status</th>
                <th scope="col" className="ui-num">
                  Hits (30 days)
                </th>
                <th scope="col" className="pg-act">
                  <span className="ui-sr">Actions</span>
                </th>
              </tr>
            </thead>
            <tbody aria-busy={isPlaceholderData}>
              {isPending && <SkeletonRows cols={5} />}
              {rows.map((r) => (
                <tr key={r.id}>
                  <td>
                    <span className="pg-mono rd-path">{r.source_path}</span>
                    <span className="pg-sub">
                      {MATCH_LABELS[r.match_kind]}
                      {r.entry_id && ' · auto: created when an entry moved'}
                      {r.only_when_missing && ' · imported: applies only while this address has no page'}
                    </span>
                  </td>
                  <td data-label="To">
                    <span className="pg-mono rd-path">{r.target}</span>
                  </td>
                  <td>
                    <Badge tone={r.status >= 400 ? 'warn' : 'default'}>{r.status}</Badge>
                  </td>
                  <td className="ui-num" data-label="Hits (30 days)">{r.hits_30d}</td>
                  <td className="pg-act">
                    <Menu
                      label={`Actions for ${r.source_path}`}
                      trigger={
                        <IconButton label={`Actions for ${r.source_path}`}>
                          <MoreHorizontal size={16} aria-hidden />
                        </IconButton>
                      }
                    >
                      <MenuItem
                        icon={<Pencil size={16} className="ui-icon" aria-hidden />}
                        onClick={() =>
                          onEdit({ id: r.id, values: { source_path: r.source_path, target: r.target, status: r.status } })
                        }
                      >
                        Edit
                      </MenuItem>
                      <MenuSeparator />
                      <MenuItem danger icon={<Trash2 size={16} className="ui-icon" aria-hidden />} onClick={() => setDeleting(r)}>
                        Delete…
                      </MenuItem>
                    </Menu>
                  </td>
                </tr>
              ))}
            </tbody>
          </Table>
          {!isPending && rows.length === 0 && <EmptyState title="No redirects match." />}
        </div>
      )}
      <PrevNext
        label={data ? rangeText(search.page, PAGE_SIZE, total) : `Page ${search.page}`}
        prevDisabled={search.page === 1}
        busy={isPlaceholderData}
        nextDisabled={!data || search.page * PAGE_SIZE >= total}
        {...pager}
      />

      <Dialog
        open={deleting !== null}
        onOpenChange={(open) => !open && setDeleting(null)}
        size="sm"
        title="Delete redirect?"
        description={
          deleting && (
            <>
              Visitors to <code>{deleting.source_path}</code> will no longer be sent to <code>{deleting.target}</code>.
            </>
          )
        }
        footer={
          <>
            <DialogClose>
              <Button>Cancel</Button>
            </DialogClose>
            <Button variant="danger" busy={remove.isPending} onClick={() => deleting && remove.mutate(deleting)}>
              Delete
            </Button>
          </>
        }
      />
    </>
  );
}

function NotFoundList({ search, onCreate }: { search: Search; onCreate: (path: string) => void }) {
  const setFilter = useSetFilter();
  const pager = usePager();
  const queryClient = useQueryClient();
  const { data, error, isPending, isError, isPlaceholderData } = useQuery({
    ...notFoundListQuery(search),
    placeholderData: keepPreviousData,
  });
  const refresh = () => {
    void queryClient.invalidateQueries({ queryKey: redirectKeys.notFound() });
    void queryClient.invalidateQueries({ queryKey: redirectKeys.counts() });
  };
  const [confirm, setConfirm] = useState<{ ignore: string } | 'seen' | null>(null);
  const done = () => {
    setConfirm(null);
    refresh();
  };
  const ignore = useMutation({ mutationFn: (path: string) => ignoreNotFound(path), onSuccess: done });
  const markSeen = useMutation({ mutationFn: () => markNotFoundSeen(), onSuccess: done });
  const rows = data ?? [];

  return (
    <>
      <Toolbar>
        <SearchBox label="Search the 404 log" placeholder="Search paths" value={search.q} onCommit={(q) => setFilter({ q })} />
        <div className="rd-checks">
          <Checkbox checked={search.new ?? false} onCheckedChange={(on) => setFilter({ new: on || undefined })}>
            New only
          </Checkbox>
          <Checkbox checked={search.ignored ?? false} onCheckedChange={(on) => setFilter({ ignored: on || undefined })}>
            Ignored instead
          </Checkbox>
          <Checkbox checked={search.bots ?? false} onCheckedChange={(on) => setFilter({ bots: on || undefined })}>
            Include crawler-only paths
          </Checkbox>
        </div>
        <span className="pg-grow" />
        <Button size="sm" busy={markSeen.isPending} onClick={() => setConfirm('seen')}>
          Mark all as seen
        </Button>
      </Toolbar>

      {isError && !data ? (
        <div className="ui-tbl-wrap">
          <div className="pg-empty" role="alert">
            <p className="pg-empty-t">{loadError(error, 'Could not load the 404 log.')}</p>
          </div>
        </div>
      ) : (
        <div className="pg-tbl pg-wide pg-stack">
          <Table label="404 log">
            <thead>
              <tr>
                <th scope="col">Path</th>
                <th scope="col" className="ui-num">
                  Hits
                </th>
                <th scope="col" className="ui-num">
                  Hits (30 days)
                </th>
                <th scope="col">Last seen</th>
                <th scope="col">Referrer</th>
                <th scope="col" className="pg-act">
                  <span className="ui-sr">Actions</span>
                </th>
              </tr>
            </thead>
            <tbody aria-busy={isPlaceholderData}>
              {isPending && <SkeletonRows cols={6} />}
              {rows.map((nf) => (
                <tr key={nf.path}>
                  <td>
                    <span className="pg-mono rd-path">{nf.path}</span>
                    <span className="pg-sub">
                      {nf.seen_at === null ? (
                        <Badge tone="info">New</Badge>
                      ) : (
                        'Seen'
                      )}
                      {nf.bot && ' · crawlers only'}
                      {nf.ignored_at && ' · ignored'}
                    </span>
                  </td>
                  <td className="ui-num" data-label="Hits">{nf.hits}</td>
                  <td className="ui-num" data-label="30 days">{nf.hits_30d}</td>
                  <td className="pg-mut" data-label="Last seen">{formatDateTime(nf.last_seen)}</td>
                  <td className="pg-mut rd-ref" data-label="From">{nf.referrer || '—'}</td>
                  <td className="pg-act">
                    <Menu
                      label={`Actions for ${nf.path}`}
                      trigger={
                        <IconButton label={`Actions for ${nf.path}`}>
                          <MoreHorizontal size={16} aria-hidden />
                        </IconButton>
                      }
                    >
                      <MenuItem icon={<Plus size={16} className="ui-icon" aria-hidden />} onClick={() => onCreate(nf.path)}>
                        Create redirect
                      </MenuItem>
                      {!nf.ignored_at && (
                        <MenuItem
                          icon={<Ban size={16} className="ui-icon" aria-hidden />}
                          disabled={ignore.isPending}
                          onClick={() => setConfirm({ ignore: nf.path })}
                        >
                          Ignore…
                        </MenuItem>
                      )}
                    </Menu>
                  </td>
                </tr>
              ))}
            </tbody>
          </Table>
          {!isPending && rows.length === 0 && <EmptyState title="No missing pages match." />}
        </div>
      )}
      <PrevNext
        label={`Page ${search.page}`}
        prevDisabled={search.page === 1}
        busy={isPlaceholderData}
        nextDisabled={rows.length < PAGE_SIZE}
        {...pager}
      />

      <Dialog
        open={confirm !== null}
        onOpenChange={(open) => !open && setConfirm(null)}
        size="sm"
        title={confirm === 'seen' ? 'Mark every 404 as seen?' : 'Ignore this path?'}
        description={
          confirm === 'seen' ? (
            'Every new path in the log, including those outside the current filter, stops counting as new. This cannot be undone.'
          ) : (
            <>
              <code>{confirm?.ignore}</code> leaves the list and the new count. There is no way to unignore it yet.
            </>
          )
        }
        footer={
          <>
            <DialogClose>
              <Button>Cancel</Button>
            </DialogClose>
            <Button
              variant="primary"
              busy={ignore.isPending || markSeen.isPending}
              onClick={() => confirm && (confirm === 'seen' ? markSeen.mutate() : ignore.mutate(confirm.ignore))}
            >
              {confirm === 'seen' ? 'Mark all as seen' : 'Ignore'}
            </Button>
          </>
        }
      />
    </>
  );
}

const RedirectFormSchema = z.object({
  source_path: z.string().trim().min(1, 'Enter the path to redirect from.'),
  target: z.string().trim().min(1, 'Enter where visitors should go.'),
  status: z.literal(REDIRECT_STATUSES),
});
type RedirectFormValues = z.infer<typeof RedirectFormSchema>;
const redirectFields = ['source_path', 'target', 'status'] as const;

function RedirectForm({ target, onDone }: { target: FormTarget; onDone: () => void }) {
  const queryClient = useQueryClient();
  const {
    register,
    control,
    handleSubmit,
    setError,
    watch,
    formState: { errors, isDirty },
  } = useForm<RedirectFormValues>({ resolver: zodResolver(RedirectFormSchema), defaultValues: target.values });
  const [confirmDiscard, setConfirmDiscard] = useState(false);
  const save = useMutation({
    mutationFn: (values: RedirectFormValues) => saveRedirect(target.id, values),
    meta: { errorToast: false },
    onSuccess: ({ check }) => {
      void queryClient.invalidateQueries({ queryKey: redirectKeys.lists() });
      void queryClient.invalidateQueries({ queryKey: redirectKeys.counts() });
      showToast(
        check.target_entry && !check.target_entry.published
          ? 'Redirect saved. Its target entry is not published, so visitors will land on a 404.'
          : 'Redirect saved.',
      );
      onDone();
    },
    onError: (err) => applyServerErrors(err, setError, redirectFields),
  });
  const unsaved = isDirty || save.isPending;
  const blocker = useBlocker({
    shouldBlockFn: ({ current, next }) => unsaved && next.pathname !== current.pathname,
    enableBeforeUnload: () => unsaved,
    withResolver: true,
  });
  const requestClose = () => (isDirty ? setConfirmDiscard(true) : onDone());
  const formId = 'redirect-form';

  return (
    <Dialog
      open
      onOpenChange={(open) => !open && requestClose()}
      title={target.id ? 'Edit redirect' : 'New redirect'}
      footer={
        confirmDiscard ? (
          <div role="alert" className="pg-row rd-discard">
            <span>Discard your changes?</span>
            <Button onClick={() => setConfirmDiscard(false)}>Keep editing</Button>
            <Button variant="danger" onClick={onDone}>
              Discard
            </Button>
          </div>
        ) : (
          <>
            <Button onClick={requestClose}>Cancel</Button>
            <Button type="submit" form={formId} variant="primary" busy={save.isPending}>
              {save.isPending ? 'Saving…' : 'Save'}
            </Button>
          </>
        )
      }
    >
      <form id={formId} className="rd-form" onSubmit={handleSubmit((values) => save.mutate(values))} noValidate>
        <FormAlert errors={errors} />
        <Field
          label="From"
          error={errors.source_path?.message}
          {...(isPatternSource(watch('source_path')) && {
            description: 'This is a pattern: :name segments and a final /* also match other paths.',
          })}
        >
          <Input placeholder="/old-path or /blog/:slug" {...register('source_path')} />
        </Field>
        <Field label="To" error={errors.target?.message}>
          <Input placeholder="/new-path or https://example.com/" {...register('target')} />
        </Field>
        <Controller
          control={control}
          name="status"
          render={({ field }) => (
            <Select
              label="Status"
              options={STATUS_OPTIONS}
              value={String(field.value)}
              onValueChange={(v) => field.onChange(Number(v))}
              {...(errors.status?.message && { description: errors.status.message })}
            />
          )}
        />
      </form>
      <Dialog
        open={blocker.status === 'blocked'}
        onOpenChange={(open) => !open && blocker.reset?.()}
        size="sm"
        title="Leave without saving?"
        description={save.isPending ? 'A save is still running.' : 'This redirect has changes that are not saved yet.'}
        footer={
          <>
            <Button onClick={() => blocker.proceed?.()}>Leave</Button>
            <Button variant="primary" onClick={() => blocker.reset?.()}>
              Stay
            </Button>
          </>
        }
      />
    </Dialog>
  );
}

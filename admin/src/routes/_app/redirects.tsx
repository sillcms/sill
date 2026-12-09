import { zodResolver } from '@hookform/resolvers/zod';
import { keepPreviousData, noop, useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { createFileRoute, Link, useBlocker } from '@tanstack/react-router';
import { useState } from 'react';
import { useForm } from 'react-hook-form';
import { z } from 'zod';
import { Dialog } from '../../editor/Dialog';
import { ApiError } from '../../api';
import { applyServerErrors } from '../../form-errors';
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

type FormTarget = { id?: string; values: RedirectFormValues };

function RedirectsPage() {
  const search = Route.useSearch();
  const counts = useQuery(redirectCountsQuery);
  const [editing, setEditing] = useState<FormTarget | null>(null);

  return (
    <section className="redirects">
      <h1>Redirects</h1>
      <nav className="filters" aria-label="Redirect views">
        <Link from={Route.fullPath} to="." search={{ tab: 'redirects', page: 1 }} aria-current={search.tab === 'redirects' ? 'page' : undefined}>
          Redirects{counts.data ? ` (${counts.data.redirects})` : ''}
        </Link>
        <Link from={Route.fullPath} to="." search={{ tab: 'not-found', page: 1 }} aria-current={search.tab === 'not-found' ? 'page' : undefined}>
          404 log{counts.data?.not_found_new ? ` (${counts.data.not_found_new} new)` : ''}
        </Link>
        <button type="button" onClick={() => setEditing({ values: { source_path: '', target: '', status: 301 } })}>
          New redirect
        </button>
      </nav>

      {search.tab === 'redirects' ? (
        <RedirectList search={search} onEdit={setEditing} />
      ) : (
        <NotFoundList search={search} onCreate={(path) => setEditing({ values: { source_path: path, target: '', status: 301 } })} />
      )}

      {editing && <RedirectForm target={editing} onDone={() => setEditing(null)} />}
    </section>
  );
}

function loadError(error: Error | null, fallback: string): string {
  return error instanceof ApiError && error.status === 403 ? 'Your role cannot manage redirects.' : fallback;
}

function SearchBox({ value, onChange }: { value: string | undefined; onChange: (q: string | undefined) => void }) {
  return (
    <label>
      Search
      <input
        type="search"
        defaultValue={value ?? ''}
        key={value ?? ''}
        onKeyDown={(e) => {
          if (e.key === 'Enter') onChange(e.currentTarget.value.trim() || undefined);
        }}
        onBlur={(e) => {
          const q = e.currentTarget.value.trim() || undefined;
          if (q !== value) onChange(q);
        }}
      />
    </label>
  );
}

function Pager({ page, hasNext }: { page: number; hasNext: boolean }) {
  return (
    <nav className="pager" aria-label="Pages">
      <Link from={Route.fullPath} to="." search={(prev) => ({ ...prev, page: prev.page - 1 })} disabled={page === 1}>
        Previous
      </Link>
      <span>Page {page}</span>
      <Link from={Route.fullPath} to="." search={(prev) => ({ ...prev, page: prev.page + 1 })} disabled={!hasNext}>
        Next
      </Link>
    </nav>
  );
}

function useSetFilter() {
  const navigate = Route.useNavigate();
  return (patch: Partial<Search>) => void navigate({ search: (prev) => ({ ...prev, ...patch, page: 1 }) });
}

function RedirectList({ search, onEdit }: { search: Search; onEdit: (t: FormTarget) => void }) {
  const setFilter = useSetFilter();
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

  return (
    <>
      <form className="filters" role="search" aria-label="Filter redirects" onSubmit={(e) => e.preventDefault()}>
        <label>
          Match
          <select value={search.match ?? ''} onChange={(e) => setFilter({ match: RedirectSearch.shape.match.parse(e.target.value || undefined) })}>
            <option value="">Exact and pattern</option>
            {MATCH_KINDS.map((m) => (
              <option key={m} value={m}>
                {m}
              </option>
            ))}
          </select>
        </label>
        <label>
          Status
          <select
            value={search.type ?? ''}
            onChange={(e) => setFilter({ type: RedirectSearch.shape.type.parse(e.target.value ? Number(e.target.value) : undefined) })}
          >
            <option value="">Any status</option>
            {REDIRECT_STATUSES.map((s) => (
              <option key={s} value={s}>
                {STATUS_LABELS[s]}
              </option>
            ))}
          </select>
        </label>
        <SearchBox value={search.q} onChange={(q) => setFilter({ q })} />
      </form>

      {isPending ? (
        <p>Loading…</p>
      ) : isError ? (
        <p role="alert">{loadError(error, 'Could not load redirects.')}</p>
      ) : (
        <table aria-busy={isPlaceholderData}>
          <thead>
            <tr>
              <th scope="col">From</th>
              <th scope="col">To</th>
              <th scope="col">Status</th>
              <th scope="col">Hits (30 days)</th>
              <th scope="col">Actions</th>
            </tr>
          </thead>
          <tbody>
            {rows.length === 0 && (
              <tr>
                <td colSpan={5}>No redirects match.</td>
              </tr>
            )}
            {rows.map((r) => (
              <tr key={r.id}>
                <td>
                  <code>{r.source_path}</code>
                  <div className="hint">
                    {r.match_kind}
                    {r.entry_id && ' · auto: created when an entry moved'}
                  </div>
                </td>
                <td>
                  <code>{r.target}</code>
                </td>
                <td>{r.status}</td>
                <td>{r.hits_30d}</td>
                <td className="row-actions">
                  <button
                    type="button"
                    onClick={() => onEdit({ id: r.id, values: { source_path: r.source_path, target: r.target, status: r.status } })}
                  >
                    Edit
                  </button>
                  <button type="button" onClick={() => setDeleting(r)}>
                    Delete
                  </button>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
      <Pager page={search.page} hasNext={!isPlaceholderData && !!data && search.page * PAGE_SIZE < data.totals.total} />

      <Dialog open={deleting !== null} role="alertdialog" title="Delete redirect?" onClose={() => setDeleting(null)}>
        {deleting && (
          <>
            <p>
              Visitors to <code>{deleting.source_path}</code> will no longer be sent to <code>{deleting.target}</code>.
            </p>
            <div className="dialog-actions">
              <button type="button" disabled={remove.isPending} onClick={() => remove.mutate(deleting)}>
                Delete
              </button>
              <button type="button" className="secondary" onClick={() => setDeleting(null)}>
                Cancel
              </button>
            </div>
          </>
        )}
      </Dialog>
    </>
  );
}

function NotFoundList({ search, onCreate }: { search: Search; onCreate: (path: string) => void }) {
  const setFilter = useSetFilter();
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
      <form className="filters" role="search" aria-label="Filter the 404 log" onSubmit={(e) => e.preventDefault()}>
        <SearchBox value={search.q} onChange={(q) => setFilter({ q })} />
        <label>
          <input type="checkbox" checked={search.new ?? false} onChange={(e) => setFilter({ new: e.target.checked || undefined })} />
          New only
        </label>
        <label>
          <input
            type="checkbox"
            checked={search.ignored ?? false}
            onChange={(e) => setFilter({ ignored: e.target.checked || undefined })}
          />
          Ignored instead
        </label>
        <label>
          <input type="checkbox" checked={search.bots ?? false} onChange={(e) => setFilter({ bots: e.target.checked || undefined })} />
          Include crawler-only paths
        </label>
        <button type="button" className="secondary" disabled={markSeen.isPending} onClick={() => setConfirm('seen')}>
          Mark all as seen
        </button>
      </form>

      {isPending ? (
        <p>Loading…</p>
      ) : isError ? (
        <p role="alert">{loadError(error, 'Could not load the 404 log.')}</p>
      ) : (
        <table aria-busy={isPlaceholderData}>
          <thead>
            <tr>
              <th scope="col">Path</th>
              <th scope="col">Hits</th>
              <th scope="col">Hits (30 days)</th>
              <th scope="col">Last seen</th>
              <th scope="col">Referrer</th>
              <th scope="col">Actions</th>
            </tr>
          </thead>
          <tbody>
            {rows.length === 0 && (
              <tr>
                <td colSpan={6}>No missing pages match.</td>
              </tr>
            )}
            {rows.map((nf) => (
              <tr key={nf.path}>
                <td>
                  <code>{nf.path}</code>
                  <div className="hint">
                    {nf.seen_at === null ? 'new' : 'seen'}
                    {nf.bot && ' · crawlers only'}
                    {nf.ignored_at && ' · ignored'}
                  </div>
                </td>
                <td>{nf.hits}</td>
                <td>{nf.hits_30d}</td>
                <td>{new Date(nf.last_seen).toLocaleString()}</td>
                <td>{nf.referrer || '—'}</td>
                <td className="row-actions">
                  <button type="button" onClick={() => onCreate(nf.path)}>
                    Create redirect
                  </button>
                  {!nf.ignored_at && (
                    <button type="button" disabled={ignore.isPending} onClick={() => setConfirm({ ignore: nf.path })}>
                      Ignore
                    </button>
                  )}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
      <Pager page={search.page} hasNext={!isPlaceholderData && rows.length === PAGE_SIZE} />

      <Dialog
        open={confirm !== null}
        role="alertdialog"
        title={confirm === 'seen' ? 'Mark every 404 as seen?' : 'Ignore this path?'}
        onClose={() => setConfirm(null)}
      >
        {confirm !== null && (
          <>
            <p>
              {confirm === 'seen' ? (
                'Every new path in the log, including those outside the current filter, stops counting as new. This cannot be undone.'
              ) : (
                <>
                  <code>{confirm.ignore}</code> leaves the list and the new count. There is no way to unignore it yet.
                </>
              )}
            </p>
            <div className="dialog-actions">
              <button
                type="button"
                disabled={ignore.isPending || markSeen.isPending}
                onClick={() => (confirm === 'seen' ? markSeen.mutate() : ignore.mutate(confirm.ignore))}
              >
                {confirm === 'seen' ? 'Mark all as seen' : 'Ignore'}
              </button>
              <button type="button" className="secondary" onClick={() => setConfirm(null)}>
                Cancel
              </button>
            </div>
          </>
        )}
      </Dialog>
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

  return (
    <Dialog open title={target.id ? 'Edit redirect' : 'New redirect'} onClose={requestClose}>
      <form onSubmit={handleSubmit((values) => save.mutate(values))} noValidate>
        <div role="alert" className="form-error">
          {errors.root?.server?.message}
        </div>
        <label htmlFor="redirect-source">From</label>
        <input
          id="redirect-source"
          placeholder="/old-path or /blog/:slug"
          {...register('source_path')}
          aria-invalid={errors.source_path ? true : undefined}
          aria-describedby="redirect-source-error"
        />
        <p id="redirect-source-error" className="form-error">
          {errors.source_path?.message}
        </p>
        {isPatternSource(watch('source_path')) && (
          <p className="hint">This is a pattern: :name segments and a final /* also match other paths.</p>
        )}
        <label htmlFor="redirect-target">To</label>
        <input
          id="redirect-target"
          placeholder="/new-path or https://example.com/"
          {...register('target')}
          aria-invalid={errors.target ? true : undefined}
          aria-describedby="redirect-target-error"
        />
        <p id="redirect-target-error" className="form-error">
          {errors.target?.message}
        </p>
        <label htmlFor="redirect-status">Status</label>
        <select
          id="redirect-status"
          {...register('status', { valueAsNumber: true })}
          aria-invalid={errors.status ? true : undefined}
          aria-describedby="redirect-status-error"
        >
          {REDIRECT_STATUSES.map((s) => (
            <option key={s} value={s}>
              {STATUS_LABELS[s]}
            </option>
          ))}
        </select>
        <p id="redirect-status-error" className="form-error">
          {errors.status?.message}
        </p>
        {confirmDiscard ? (
          <div role="alert" className="dialog-actions">
            <span>Discard your changes?</span>
            <button type="button" onClick={onDone}>
              Discard
            </button>
            <button type="button" className="secondary" onClick={() => setConfirmDiscard(false)}>
              Keep editing
            </button>
          </div>
        ) : (
          <div className="dialog-actions">
            <button type="submit" disabled={save.isPending}>
              {save.isPending ? 'Saving…' : 'Save'}
            </button>
            <button type="button" className="secondary" onClick={requestClose}>
              Cancel
            </button>
          </div>
        )}
      </form>
      <Dialog open={blocker.status === 'blocked'} role="alertdialog" title="Leave without saving?" onClose={() => blocker.reset?.()}>
        <p>{save.isPending ? 'A save is still running.' : 'This redirect has changes that are not saved yet.'}</p>
        <div className="dialog-actions">
          <button type="button" onClick={() => blocker.reset?.()}>
            Stay
          </button>
          <button type="button" className="secondary" onClick={() => blocker.proceed?.()}>
            Leave
          </button>
        </div>
      </Dialog>
    </Dialog>
  );
}

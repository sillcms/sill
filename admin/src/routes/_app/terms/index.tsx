import { zodResolver } from '@hookform/resolvers/zod';
import { keepPreviousData, noop, useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { createFileRoute, Link } from '@tanstack/react-router';
import { useId, useState } from 'react';
import { useForm } from 'react-hook-form';
import { z } from 'zod';
import { Dialog } from '../../../editor/Dialog';
import { applyServerErrors } from '../../../form-errors';
import { defaultLanguage, languageList, languagesQuery } from '../../../languages';
import { slugify } from '../../../slug';
import {
  type AdminTerm,
  createTerm,
  deleteTerm,
  everyTermQuery,
  mergeTerm,
  type Taxonomy,
  TAXONOMIES,
  TERM_PAGE_SIZE,
  termKeys,
  termListQuery,
  termTree,
  type TermRedirect,
  updateTerm,
} from '../../../terms';
import { showToast } from '../../../toast';

const TermSearch = z.object({
  taxonomy: z.enum(TAXONOMIES).default('category').catch('category'),
  page: z.number().int().positive().default(1).catch(1),
  lang: z.string().min(1).optional().catch(undefined),
  q: z.string().min(1).max(200).optional().catch(undefined),
});

export const Route = createFileRoute('/_app/terms/')({
  validateSearch: TermSearch,
  loaderDeps: ({ search }) => search,
  loader: ({ context, deps }) => {
    void context.queryClient.query(termListQuery(deps)).catch(noop);
  },
  component: TermsPage,
});

const LABELS: Record<Taxonomy, { plural: string; one: string }> = {
  category: { plural: 'Categories', one: 'category' },
  tag: { plural: 'Tags', one: 'tag' },
};

type Open = { kind: 'create' } | { kind: 'edit' | 'merge' | 'delete'; term: AdminTerm } | null;

function TermsPage() {
  const search = Route.useSearch();
  const navigate = Route.useNavigate();
  const { data, isPending, isError, isPlaceholderData } = useQuery({
    ...termListQuery(search),
    placeholderData: keepPreviousData,
  });
  const known = useQuery(languagesQuery);
  const [open, setOpen] = useState<Open>(null);

  const rows = data?.data ?? [];
  const languages = languageList(known.data, rows.map((t) => t.lang).concat(search.lang ?? []));
  const label = LABELS[search.taxonomy];
  const tree = search.taxonomy === 'category' ? termTree(rows) : rows.map((term) => ({ term, depth: 0 }));

  function setFilter(patch: Partial<typeof search>) {
    void navigate({ search: (prev) => ({ ...prev, ...patch, page: 1 }) });
  }

  return (
    <section className="entries">
      <h1>Categories and tags</h1>
      <nav className="tabs" aria-label="Taxonomy">
        {TAXONOMIES.map((t) => (
          <Link
            key={t}
            from={Route.fullPath}
            to="."
            search={(prev) => ({ ...prev, taxonomy: t, page: 1 })}
            aria-current={t === search.taxonomy ? 'page' : undefined}
          >
            {LABELS[t].plural}
          </Link>
        ))}
      </nav>
      <form className="filters" role="search" aria-label={`Filter ${label.plural.toLowerCase()}`} onSubmit={(e) => e.preventDefault()}>
        <label>
          Language
          <select value={search.lang ?? ''} onChange={(e) => setFilter({ lang: e.target.value || undefined })}>
            <option value="">All languages</option>
            {languages.map((l) => (
              <option key={l} value={l}>
                {l}
              </option>
            ))}
          </select>
        </label>
        <label>
          Search
          <input
            type="search"
            maxLength={200}
            defaultValue={search.q ?? ''}
            key={search.q ?? ''}
            onKeyDown={(e) => {
              if (e.key === 'Enter') setFilter({ q: e.currentTarget.value.trim() || undefined });
            }}
            onBlur={(e) => {
              const q = e.currentTarget.value.trim() || undefined;
              if (q !== search.q) setFilter({ q });
            }}
          />
        </label>
        <button type="button" onClick={() => setOpen({ kind: 'create' })}>
          New {label.one}
        </button>
      </form>

      {isPending ? (
        <p>Loading…</p>
      ) : isError ? (
        <p role="alert">Could not load {label.plural.toLowerCase()}.</p>
      ) : (
        <table aria-busy={isPlaceholderData}>
          <thead>
            <tr>
              <th scope="col">Name</th>
              <th scope="col">Slug</th>
              <th scope="col">Language</th>
              <th scope="col">Entries</th>
              <th scope="col">Actions</th>
            </tr>
          </thead>
          <tbody>
            {tree.length === 0 && (
              <tr>
                <td colSpan={5}>No {label.plural.toLowerCase()} match.</td>
              </tr>
            )}
            {tree.map(({ term, depth }) => (
              <tr key={term.id}>
                <td className={`depth-${Math.min(depth, 3)}`}>
                  {depth > 0 && <span aria-hidden="true">— </span>}
                  {term.name}
                </td>
                <td>{term.slug}</td>
                <td>{term.lang}</td>
                <td>{term.entry_count}</td>
                <td className="row-actions">
                  <button type="button" onClick={() => setOpen({ kind: 'edit', term })}>
                    Edit
                  </button>
                  <button type="button" onClick={() => setOpen({ kind: 'merge', term })}>
                    Merge
                  </button>
                  <button type="button" onClick={() => setOpen({ kind: 'delete', term })}>
                    Delete
                  </button>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      )}

      <nav className="pager" aria-label="Pages">
        <Link from={Route.fullPath} to="." search={(prev) => ({ ...prev, page: prev.page - 1 })} disabled={search.page === 1}>
          Previous
        </Link>
        <span>Page {search.page}</span>
        <Link
          from={Route.fullPath}
          to="."
          search={(prev) => ({ ...prev, page: prev.page + 1 })}
          disabled={isPlaceholderData || !data || search.page * TERM_PAGE_SIZE >= data.total}
        >
          Next
        </Link>
      </nav>

      <Dialog
        open={open?.kind === 'create' || open?.kind === 'edit'}
        title={open?.kind === 'edit' ? `Edit ${label.one}` : `New ${label.one}`}
        onClose={() => setOpen(null)}
      >
        {(open?.kind === 'create' || open?.kind === 'edit') && (
          <TermForm
            taxonomy={search.taxonomy}
            term={open.kind === 'edit' ? open.term : undefined}
            languages={languages}
            defaultLang={search.lang ?? defaultLanguage(known.data) ?? languages[0] ?? ''}
            onDone={() => setOpen(null)}
          />
        )}
      </Dialog>
      <Dialog open={open?.kind === 'merge'} title={`Merge ${label.one}`} onClose={() => setOpen(null)}>
        {open?.kind === 'merge' && <MergeForm term={open.term} onDone={() => setOpen(null)} />}
      </Dialog>
      <Dialog open={open?.kind === 'delete'} role="alertdialog" title={`Delete ${label.one}`} onClose={() => setOpen(null)}>
        {open?.kind === 'delete' && <DeleteConfirm term={open.term} onDone={() => setOpen(null)} />}
      </Dialog>
    </section>
  );
}

const SLUG_RE = /^[a-z0-9]+(-[a-z0-9]+)*$/;

const TermFormSchema = z.object({
  name: z.string().trim().min(1, 'Enter a name.').max(200, 'Use at most 200 characters.'),
  slug: z.string().max(200, 'Use at most 200 characters.').regex(SLUG_RE, 'Use lowercase letters, digits and single dashes.'),
  lang: z.string().trim().min(1, 'Choose a language.'),
  parent_id: z.string(),
  description: z.string(),
});
type TermFormValues = z.infer<typeof TermFormSchema>;
const termFields = ['name', 'slug', 'lang', 'parent_id', 'description'] as const;

function redirectNote(redirect: TermRedirect | null | undefined): string {
  return redirect ? ` The old address ${redirect.source_path} now redirects.` : '';
}

function TermForm({
  taxonomy,
  term,
  languages,
  defaultLang,
  onDone,
}: {
  taxonomy: Taxonomy;
  term: AdminTerm | undefined;
  languages: string[];
  defaultLang: string;
  onDone: () => void;
}) {
  const queryClient = useQueryClient();
  const id = useId();
  const {
    register,
    handleSubmit,
    setError,
    setValue,
    watch,
    formState: { errors, dirtyFields },
  } = useForm<TermFormValues>({
    resolver: zodResolver(TermFormSchema),
    defaultValues: {
      name: term?.name ?? '',
      slug: term?.slug ?? '',
      lang: term?.lang ?? defaultLang,
      parent_id: term?.parent_id ?? '',
      description: term?.description ?? '',
    },
  });
  const lang = watch('lang');
  const needsParents = taxonomy === 'category' && lang !== '';
  const parents = useQuery({ ...everyTermQuery('category', lang), enabled: needsParents });

  const save = useMutation({
    mutationFn: (values: TermFormValues) => {
      const input = {
        taxonomy,
        lang: values.lang,
        slug: values.slug,
        name: values.name,
        description: values.description,
        ...(values.parent_id ? { parent_id: values.parent_id } : {}),
        ...(term ? { seo: term.seo, translation_group: term.translation_group } : {}),
      };
      return term ? updateTerm(term.id, input) : createTerm(input).then((data) => ({ data, redirect: null }));
    },
    meta: { errorToast: false },
    onSuccess: ({ data, redirect }) => {
      void queryClient.invalidateQueries({ queryKey: termKeys.lists() });
      showToast(`Saved “${data.name}”.${redirectNote(redirect)}`);
      onDone();
    },
    onError: (err) => applyServerErrors(err, setError, termFields),
  });

  const field = (name: (typeof termFields)[number]) => ({
    id: `${id}-${name}`,
    'aria-invalid': errors[name] ? true : undefined,
    'aria-describedby': errors[name] ? `${id}-${name}-error` : undefined,
  });
  const fieldError = (name: (typeof termFields)[number]) =>
    errors[name] && (
      <p id={`${id}-${name}-error`} className="form-error">
        {errors[name].message}
      </p>
    );

  return (
    <form noValidate onSubmit={handleSubmit((values) => save.mutate(values))}>
      <div role="alert" className="form-error">
        {errors.root?.server?.message}
      </div>
      <label htmlFor={`${id}-name`}>Name</label>
      <input
        {...field('name')}
        {...register('name', {
          onChange: (e) => {
            const next = slugify(e.target.value);
            if (!term && !dirtyFields.slug && next) setValue('slug', next);
          },
        })}
      />
      {fieldError('name')}
      <label htmlFor={`${id}-slug`}>Slug</label>
      <input {...field('slug')} {...register('slug')} />
      {fieldError('slug')}
      <label htmlFor={`${id}-lang`}>Language</label>
      <input {...field('lang')} list={`${id}-langs`} {...register('lang')} />
      <datalist id={`${id}-langs`}>
        {languages.map((l) => (
          <option key={l} value={l} />
        ))}
      </datalist>
      {fieldError('lang')}
      {needsParents && !parents.isSuccess && (
        <p className={parents.isError ? 'form-error' : 'hint'}>
          {parents.isError ? 'Could not load the categories to choose a parent from.' : 'Loading parent categories…'}
        </p>
      )}
      {/* The select mounts only with its options, or it would show the saved parent as top level. */}
      {needsParents && parents.isSuccess && (
        <>
          <label htmlFor={`${id}-parent_id`}>Parent</label>
          <select {...field('parent_id')} {...register('parent_id')}>
            <option value="">None (top level)</option>
            {(parents.data ?? [])
              .filter((p) => p.id !== term?.id)
              .map((p) => (
                <option key={p.id} value={p.id}>
                  {p.name}
                </option>
              ))}
          </select>
          {fieldError('parent_id')}
        </>
      )}
      <label htmlFor={`${id}-description`}>Description</label>
      <textarea rows={3} {...field('description')} {...register('description')} />
      {fieldError('description')}
      <div className="dialog-actions">
        <button type="submit" disabled={save.isPending || (needsParents && !parents.isSuccess)}>
          {term ? 'Save' : 'Create'}
        </button>
        <button type="button" className="secondary" onClick={onDone}>
          Cancel
        </button>
      </div>
    </form>
  );
}

const MergeSchema = z.object({ into_id: z.string().min(1, 'Choose where to merge it.') });
type MergeValues = z.infer<typeof MergeSchema>;

function MergeForm({ term, onDone }: { term: AdminTerm; onDone: () => void }) {
  const queryClient = useQueryClient();
  const id = useId();
  const targets = useQuery(everyTermQuery(term.taxonomy, term.lang));
  const {
    register,
    handleSubmit,
    setError,
    formState: { errors },
  } = useForm<MergeValues>({ resolver: zodResolver(MergeSchema), defaultValues: { into_id: '' } });
  const merge = useMutation({
    mutationFn: (values: MergeValues) => mergeTerm(term.id, values.into_id),
    meta: { errorToast: false },
    onSuccess: (result) => {
      void queryClient.invalidateQueries({ queryKey: termKeys.lists() });
      showToast(`Merged “${term.name}” into “${result.term.name}”: ${result.entries_moved} entries moved.${redirectNote(result.redirect)}`);
      onDone();
    },
    onError: (err) => applyServerErrors(err, setError, ['into_id']),
  });

  return (
    <form noValidate onSubmit={handleSubmit((values) => merge.mutate(values))}>
      <p>
        Moves every entry from “{term.name}” to the term you choose, then deletes “{term.name}”.
      </p>
      <div role="alert" className="form-error">
        {errors.root?.server?.message}
      </div>
      {!targets.isSuccess && (
        <p className={targets.isError ? 'form-error' : 'hint'}>
          {targets.isError ? 'Could not load the terms to merge into.' : 'Loading terms…'}
        </p>
      )}
      <label htmlFor={`${id}-into`}>Merge into</label>
      <select
        id={`${id}-into`}
        aria-invalid={errors.into_id ? true : undefined}
        aria-describedby={errors.into_id ? `${id}-into-error` : undefined}
        {...register('into_id')}
      >
        <option value="">Choose…</option>
        {(targets.data ?? [])
          .filter((t) => t.id !== term.id)
          .map((t) => (
            <option key={t.id} value={t.id}>
              {t.name}
            </option>
          ))}
      </select>
      {errors.into_id && (
        <p id={`${id}-into-error`} className="form-error">
          {errors.into_id.message}
        </p>
      )}
      <div className="dialog-actions">
        <button type="submit" disabled={merge.isPending || !targets.isSuccess}>
          Merge
        </button>
        <button type="button" className="secondary" onClick={onDone}>
          Cancel
        </button>
      </div>
    </form>
  );
}

function DeleteConfirm({ term, onDone }: { term: AdminTerm; onDone: () => void }) {
  const queryClient = useQueryClient();
  const remove = useMutation({
    mutationFn: () => deleteTerm(term.id),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: termKeys.lists() });
      showToast(`Deleted “${term.name}”.`);
      onDone();
    },
  });
  return (
    <>
      <p>
        Delete “{term.name}”? {term.entry_count} entries lose it
        {term.taxonomy === 'category' ? ', and its child categories move to the top level' : ''}.
      </p>
      <div className="dialog-actions">
        <button type="button" disabled={remove.isPending} onClick={() => remove.mutate()}>
          Delete
        </button>
        <button type="button" className="secondary" onClick={onDone}>
          Cancel
        </button>
      </div>
    </>
  );
}

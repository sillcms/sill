import { zodResolver } from '@hookform/resolvers/zod';
import { keepPreviousData, noop, useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { createFileRoute } from '@tanstack/react-router';
import { GitMerge, MoreHorizontal, Pencil, Trash2 } from 'lucide-react';
import { useId, useState } from 'react';
import { Controller, useForm } from 'react-hook-form';
import { z } from 'zod';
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
import { Badge, FilterPill } from '../../../ui/Badge';
import { Button, IconButton } from '../../../ui/Button';
import { Field, Input, Textarea } from '../../../ui/Field';
import { Menu as ActionMenu, MenuItem, MenuRadioGroup, MenuRadioItem, MenuSeparator } from '../../../ui/Menu';
import { Dialog, DialogClose } from '../../../ui/Overlay';
import { EmptyState, LoadError, NewAction, Page, PageHeader, SearchBox, SkeletonRows, Toolbar } from '../../../ui/Page';
import { Select } from '../../../ui/Select';
import { Pagination, Table } from '../../../ui/Table';
import { Tabs } from '../../../ui/Tabs';
import '../../../screens.css';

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
  const { data, isPending, isError, isPlaceholderData, refetch } = useQuery({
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

  const langOptions = [{ value: '', label: 'All languages' }, ...languages.map((l) => ({ value: l, label: l }))];
  const close = () => setOpen(null);

  return (
    <Page>
      <NewAction label={`New ${label.one}`} onClick={() => setOpen({ kind: 'create' })} />
      <PageHeader
        title="Categories and tags"
        sub={data ? `${data.total} ${data.total === 1 ? label.one : label.plural.toLowerCase()}` : undefined}
      />
      <Tabs
        label="Taxonomy"
        value={search.taxonomy}
        onValueChange={(t) =>
          void navigate({ search: (prev) => ({ ...prev, taxonomy: TermSearch.shape.taxonomy.parse(t), page: 1 }) })
        }
        tabs={TAXONOMIES.map((t) => ({ value: t, label: LABELS[t].plural }))}
      />
      <Toolbar>
        <SearchBox
          label={`Search ${label.plural.toLowerCase()}`}
          placeholder="Search name or slug"
          value={search.q}
          maxLength={200}
          onCommit={(q) => setFilter({ q })}
        />
        <ActionMenu
          label="Language"
          trigger={<FilterPill label="Language" {...(search.lang && { value: search.lang })} />}
        >
          <MenuRadioGroup label="Language" value={search.lang ?? ''} onValueChange={(v) => setFilter({ lang: v || undefined })}>
            {langOptions.map((o) => (
              <MenuRadioItem key={o.value} value={o.value}>
                {o.label}
              </MenuRadioItem>
            ))}
          </MenuRadioGroup>
        </ActionMenu>
      </Toolbar>

      {isError && !data ? (
        <div className="ui-tbl-wrap">
          <LoadError what={label.plural.toLowerCase()} onRetry={() => void refetch()} />
        </div>
      ) : (
        <div className="pg-tbl pg-wide pg-stack">
          <Table label={label.plural}>
            <thead>
              <tr>
                <th scope="col">Name</th>
                <th scope="col">Slug</th>
                <th scope="col">Language</th>
                <th scope="col" className="ui-num">
                  Entries
                </th>
                <th scope="col" className="pg-act">
                  <span className="ui-sr">Actions</span>
                </th>
              </tr>
            </thead>
            <tbody aria-disabled={isPlaceholderData}>
              {isPending && <SkeletonRows cols={5} />}
              {tree.map(({ term, depth }) => (
                <tr key={term.id}>
                  <td className={`tm-d${Math.min(depth, 3)}`}>
                    {depth > 0 && (
                      <span aria-hidden="true" className="pg-mut">
                        —{' '}
                      </span>
                    )}
                    {term.name}
                  </td>
                  <td>
                    <span className="pg-mono">{term.slug}</span>
                  </td>
                  <td>
                    <Badge>{term.lang.toUpperCase()}</Badge>
                  </td>
                  <td className="ui-num" data-label="Entries">{term.entry_count}</td>
                  <td className="pg-act">
                    <ActionMenu
                      label={`Actions for ${term.name}`}
                      trigger={
                        <IconButton label={`Actions for ${term.name}`}>
                          <MoreHorizontal size={16} aria-hidden />
                        </IconButton>
                      }
                    >
                      <MenuItem
                        icon={<Pencil size={16} className="ui-icon" aria-hidden />}
                        onClick={() => setOpen({ kind: 'edit', term })}
                      >
                        Edit
                      </MenuItem>
                      <MenuItem
                        icon={<GitMerge size={16} className="ui-icon" aria-hidden />}
                        onClick={() => setOpen({ kind: 'merge', term })}
                      >
                        Merge…
                      </MenuItem>
                      <MenuSeparator />
                      <MenuItem
                        danger
                        icon={<Trash2 size={16} className="ui-icon" aria-hidden />}
                        onClick={() => setOpen({ kind: 'delete', term })}
                      >
                        Delete…
                      </MenuItem>
                    </ActionMenu>
                  </td>
                </tr>
              ))}
            </tbody>
          </Table>
          {!isPending && tree.length === 0 && <EmptyState title={`No ${label.plural.toLowerCase()} match.`} />}
        </div>
      )}

      {data ? (
        <Pagination
          compact
          page={search.page}
          perPage={TERM_PAGE_SIZE}
          total={data.total}
          disabled={isPlaceholderData}
          onPageChange={(page) => void navigate({ search: (prev) => ({ ...prev, page }) })}
        />
      ) : null}

      {(open?.kind === 'create' || open?.kind === 'edit') && (
        <TermForm
          taxonomy={search.taxonomy}
          term={open.kind === 'edit' ? open.term : undefined}
          title={open.kind === 'edit' ? `Edit ${label.one}` : `New ${label.one}`}
          languages={languages}
          defaultLang={search.lang ?? defaultLanguage(known.data) ?? languages[0] ?? ''}
          onDone={close}
        />
      )}
      {open?.kind === 'merge' && <MergeForm term={open.term} title={`Merge ${label.one}`} onDone={close} />}
      {open?.kind === 'delete' && <DeleteConfirm term={open.term} title={`Delete ${label.one}`} onDone={close} />}
    </Page>
  );
}

function FormFooter({ form, label, busy }: { form: string; label: string; busy: boolean }) {
  return (
    <>
      <DialogClose>
        <Button>Cancel</Button>
      </DialogClose>
      <Button type="submit" form={form} variant="primary" disabled={busy}>
        {label}
      </Button>
    </>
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
  title,
  languages,
  defaultLang,
  onDone,
}: {
  taxonomy: Taxonomy;
  term: AdminTerm | undefined;
  title: string;
  languages: string[];
  defaultLang: string;
  onDone: () => void;
}) {
  const queryClient = useQueryClient();
  const id = useId();
  const {
    register,
    control,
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

  return (
    <Dialog
      open
      onOpenChange={(open) => !open && onDone()}
      title={title}
      footer={
        <FormFooter form={id} label={term ? 'Save' : 'Create'} busy={save.isPending || (needsParents && !parents.isSuccess)} />
      }
    >
      <form id={id} className="rd-form" noValidate onSubmit={handleSubmit((values) => save.mutate(values))}>
        {errors.root?.server?.message && (
          <p role="alert" className="pg-alert">
            {errors.root.server.message}
          </p>
        )}
        <Field label="Name" error={errors.name?.message}>
          <Input
            {...register('name', {
              onChange: (e) => {
                const next = slugify(e.target.value);
                if (!term && !dirtyFields.slug && next) setValue('slug', next);
              },
            })}
          />
        </Field>
        <div className="pg-grid">
          <Field label="Slug" error={errors.slug?.message}>
            <Input className="pg-mono" {...register('slug')} />
          </Field>
          <Field label="Language" error={errors.lang?.message}>
            <Input list={`${id}-langs`} {...register('lang')} />
          </Field>
        </div>
        <datalist id={`${id}-langs`}>
          {languages.map((l) => (
            <option key={l} value={l} />
          ))}
        </datalist>
        {needsParents && !parents.isSuccess && (
          <p className={parents.isError ? 'pg-alert' : 'pg-note'}>
            {parents.isError ? 'Could not load the categories to choose a parent from.' : 'Loading parent categories…'}
          </p>
        )}
        {/* The select mounts only with its options, or it would show the saved parent as top level. */}
        {needsParents && parents.isSuccess && (
          <Controller
            control={control}
            name="parent_id"
            render={({ field }) => (
              <Select
                label="Parent"
                value={field.value}
                onValueChange={field.onChange}
                {...(errors.parent_id?.message && { description: errors.parent_id.message })}
                options={[
                  { value: '', label: 'None (top level)' },
                  ...(parents.data ?? []).filter((p) => p.id !== term?.id).map((p) => ({ value: p.id, label: p.name })),
                ]}
              />
            )}
          />
        )}
        <Field label="Description" error={errors.description?.message}>
          <Textarea rows={3} {...register('description')} />
        </Field>
      </form>
    </Dialog>
  );
}

const MergeSchema = z.object({ into_id: z.string().min(1, 'Choose where to merge it.') });
type MergeValues = z.infer<typeof MergeSchema>;

function MergeForm({ term, title, onDone }: { term: AdminTerm; title: string; onDone: () => void }) {
  const queryClient = useQueryClient();
  const id = useId();
  const targets = useQuery(everyTermQuery(term.taxonomy, term.lang));
  const {
    control,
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
    <Dialog
      open
      onOpenChange={(open) => !open && onDone()}
      title={title}
      description={`Moves every entry from “${term.name}” to the term you choose, then deletes “${term.name}”.`}
      footer={<FormFooter form={id} label="Merge" busy={merge.isPending || !targets.isSuccess} />}
    >
      <form id={id} className="rd-form" noValidate onSubmit={handleSubmit((values) => merge.mutate(values))}>
        {errors.root?.server?.message && (
          <p role="alert" className="pg-alert">
            {errors.root.server.message}
          </p>
        )}
        {!targets.isSuccess && (
          <p className={targets.isError ? 'pg-alert' : 'pg-note'}>
            {targets.isError ? 'Could not load the terms to merge into.' : 'Loading terms…'}
          </p>
        )}
        <Controller
          control={control}
          name="into_id"
          render={({ field }) => (
            <Select
              label="Merge into"
              placeholder="Choose…"
              value={field.value}
              onValueChange={field.onChange}
              {...(errors.into_id?.message && { description: errors.into_id.message })}
              options={(targets.data ?? []).filter((t) => t.id !== term.id).map((t) => ({ value: t.id, label: t.name }))}
            />
          )}
        />
      </form>
    </Dialog>
  );
}

function DeleteConfirm({ term, title, onDone }: { term: AdminTerm; title: string; onDone: () => void }) {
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
    <Dialog
      open
      onOpenChange={(open) => !open && onDone()}
      size="sm"
      title={title}
      description={`Delete “${term.name}”? ${term.entry_count} entries lose it${term.taxonomy === 'category' ? ', and its child categories move to the top level' : ''}.`}
      footer={
        <>
          <DialogClose>
            <Button>Cancel</Button>
          </DialogClose>
          <Button variant="danger" disabled={remove.isPending} onClick={() => remove.mutate()}>
            Delete
          </Button>
        </>
      }
    />
  );
}

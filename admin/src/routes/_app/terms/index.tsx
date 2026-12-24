import { zodResolver } from '@hookform/resolvers/zod';
import { keepPreviousData, noop, useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { createFileRoute } from '@tanstack/react-router';
import { ArrowDown, ArrowUp, GitMerge, Languages, MoreHorizontal, Pencil, Trash2 } from 'lucide-react';
import { useEffect, useId, useState } from 'react';
import { Controller, useForm } from 'react-hook-form';
import { z } from 'zod';
import { whileOwnedBy } from '../../../api';
import { applyServerErrors } from '../../../form-errors';
import { defaultLanguage, languageList, languagesQuery } from '../../../languages';
import { siteQuery } from '../../../nav';
import { pageOwner } from '../../../session-expiry';
import { slugify } from '../../../slug';
import {
  type AdminTerm,
  bulkDeleteTerms,
  bulkTranslateTerms,
  createTerm,
  deleteTerm,
  everyTermQuery,
  isNoindex,
  mayRestoreFocus,
  mergeTerm,
  moveTerms,
  presentIds,
  reorderTerms,
  seoText,
  type Taxonomy,
  TAXONOMIES,
  TERM_PAGE_SIZE,
  termKeys,
  termListQuery,
  termSeo,
  termTree,
  type TermRedirect,
  translateTargets,
  updateTerm,
} from '../../../terms';
import { showToast } from '../../../toast';
import { Badge, FilterPill } from '../../../ui/Badge';
import { Button, IconButton } from '../../../ui/Button';
import { Checkbox, Switch } from '../../../ui/Choice';
import { Field, FormAlert, Input, Textarea } from '../../../ui/Field';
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

type Open =
  | { kind: 'create' }
  | { kind: 'edit' | 'merge' | 'delete'; term: AdminTerm }
  | { kind: 'bulk-delete'; ids: string[] }
  | null;

function count(n: number, label: { plural: string; one: string }) {
  return `${n} ${n === 1 ? label.one : label.plural.toLowerCase()}`;
}

function TermsPage() {
  const search = Route.useSearch();
  const navigate = Route.useNavigate();
  const { data, isPending, isError, isPlaceholderData, refetch } = useQuery({
    ...termListQuery(search),
    placeholderData: keepPreviousData,
  });
  const known = useQuery(languagesQuery);
  const site = useQuery(siteQuery);
  const queryClient = useQueryClient();
  const [open, setOpen] = useState<Open>(null);
  // Selection belongs to the page on screen; a bulk request takes at most 100 ids.
  const [picked, setSelected] = useState<string[]>([]);

  const rows = data?.data ?? [];
  const selected = presentIds(picked, rows);
  const chosen = new Set(selected);
  // GET /languages is settings:manage only, so the targets come from the site's active languages.
  const targets = translateTargets(
    site.data?.languages.map((l) => l.code) ?? [],
    rows.filter((t) => chosen.has(t.id)).map((t) => t.lang),
  );
  const languages = languageList(known.data, rows.map((t) => t.lang).concat(search.lang ?? []));
  const label = LABELS[search.taxonomy];
  const tree = search.taxonomy === 'category' ? termTree(rows) : rows.map((term) => ({ term, depth: 0 }));
  // `move` orders one taxonomy and language, and a search shows only part of it.
  const moveLang = search.q ? undefined : search.lang;
  const allOnPage = rows.length > 0 && rows.every((t) => chosen.has(t.id));
  const someOnPage = rows.some((t) => chosen.has(t.id));

  function setFilter(patch: Partial<typeof search>) {
    setSelected([]);
    void navigate({ search: (prev) => ({ ...prev, ...patch, page: 1 }) });
  }

  const move = useMutation({
    mutationFn: async ({ id, direction, lang }: { id: string; direction: 'up' | 'down'; lang: string }) => {
      const owner = pageOwner.get();
      const every = await queryClient.fetchQuery({ ...everyTermQuery(search.taxonomy, lang), staleTime: 0 }).finally(() => whileOwnedBy(owner));
      const order = reorderTerms(every, id, direction);
      if (order) await moveTerms(order);
    },
    meta: { errorMessage: 'Could not change the order. Try again.' },
    onSettled: () => queryClient.invalidateQueries({ queryKey: termKeys.lists() }),
  });
  // The Move buttons are disabled while a move runs, which drops focus to the
  // page; once the list is back, focus returns to the moved row unless the
  // editor has moved on.
  const moved = move.isPending ? undefined : move.variables;
  useEffect(() => {
    if (moved) focusMoved(moved.id, moved.direction);
  }, [moved]);

  const translate = useMutation({
    mutationFn: ({ ids, lang }: { ids: string[]; lang: string }) => bulkTranslateTerms(ids, lang),
    onSuccess: (created, { ids, lang }) => {
      void queryClient.invalidateQueries({ queryKey: termKeys.lists() });
      const skipped = ids.length - created.length;
      showToast(
        `Created ${count(created.length, label)} in ${lang.toUpperCase()}.` +
          (skipped > 0 ? ` ${count(skipped, label)} already had a ${lang.toUpperCase()} version.` : ''),
      );
      setSelected([]);
    },
  });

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
        onValueChange={(t) => {
          setSelected([]);
          void navigate({ search: (prev) => ({ ...prev, taxonomy: TermSearch.shape.taxonomy.parse(t), page: 1 }) });
        }}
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

      {selected.length > 0 && (
        <div className="tm-selbar" role="toolbar" aria-label="Bulk actions">
          <span className="ui-num">{selected.length} selected</span>
          <span className="tm-grow" />
          {translate.isPending && <span aria-live="polite">Working…</span>}
          <ActionMenu
            label="Translate into"
            trigger={
              <Button
                size="sm"
                disabled={translate.isPending || targets.length === 0}
                {...(targets.length === 0 && { title: 'No other language to translate into' })}
              >
                <Languages size={14} className="ui-icon" aria-hidden />
                Translate…
              </Button>
            }
          >
            {targets.map((l) => (
              <MenuItem key={l} onClick={() => translate.mutate({ ids: selected, lang: l })}>
                {l.toUpperCase()}
              </MenuItem>
            ))}
          </ActionMenu>
          <Button
            size="sm"
            variant="danger"
            disabled={translate.isPending}
            onClick={() => setOpen({ kind: 'bulk-delete', ids: selected })}
          >
            Delete…
          </Button>
          <Button size="sm" variant="ghost" disabled={translate.isPending} onClick={() => setSelected([])}>
            Clear
          </Button>
        </div>
      )}

      {isError && !data ? (
        <div className="ui-tbl-wrap">
          <LoadError what={label.plural.toLowerCase()} onRetry={() => void refetch()} />
        </div>
      ) : (
        <div className="pg-tbl pg-wide pg-stack">
          <Table label={label.plural}>
            <thead>
              <tr>
                <th scope="col" className="tm-ck">
                  <Checkbox
                    checked={allOnPage}
                    indeterminate={someOnPage && !allOnPage}
                    disabled={rows.length === 0}
                    onCheckedChange={(on) => setSelected(on ? rows.map((t) => t.id) : [])}
                  >
                    <span className="ui-sr">Select all on this page</span>
                  </Checkbox>
                </th>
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
              {isPending && <SkeletonRows cols={6} />}
              {tree.map(({ term, depth }) => (
                <tr key={term.id} aria-selected={chosen.has(term.id)}>
                  <td className="tm-ck">
                    <Checkbox
                      checked={chosen.has(term.id)}
                      onCheckedChange={(on) =>
                        setSelected(on ? [...selected, term.id] : selected.filter((id) => id !== term.id))
                      }
                    >
                      <span className="ui-sr">Select {term.name}</span>
                    </Checkbox>
                  </td>
                  <td className={`tm-name tm-d${Math.min(depth, 3)}`}>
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
                  <td className="pg-act tm-act">
                    {moveLang && (
                      <>
                        <IconButton
                          label={`Move ${term.name} up`}
                          data-move={`${term.id}:up`}
                          disabled={move.isPending || !reorderTerms(rows, term.id, 'up')}
                          onClick={() => move.mutate({ id: term.id, direction: 'up', lang: moveLang })}
                        >
                          <ArrowUp size={16} aria-hidden />
                        </IconButton>
                        <IconButton
                          label={`Move ${term.name} down`}
                          data-move={`${term.id}:down`}
                          disabled={move.isPending || !reorderTerms(rows, term.id, 'down')}
                          onClick={() => move.mutate({ id: term.id, direction: 'down', lang: moveLang })}
                        >
                          <ArrowDown size={16} aria-hidden />
                        </IconButton>
                      </>
                    )}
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
      {!moveLang && tree.length > 1 && (
        <p className="pg-note">To change the order, filter to one language and clear the search.</p>
      )}

      {data ? (
        <Pagination
          compact
          page={search.page}
          perPage={TERM_PAGE_SIZE}
          total={data.total}
          disabled={isPlaceholderData}
          onPageChange={(page) => {
            setSelected([]);
            void navigate({ search: (prev) => ({ ...prev, page }) });
          }}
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
      {open?.kind === 'bulk-delete' && (
        <BulkDeleteConfirm
          ids={open.ids}
          label={label}
          taxonomy={search.taxonomy}
          onDeleted={() => setSelected([])}
          onDone={close}
        />
      )}
    </Page>
  );
}

// Focuses the same Move button on the moved row, or its other Move button
// when the row reached the end.
function focusMoved(id: string, direction: 'up' | 'down') {
  const active = document.activeElement;
  const focus = {
    onBody: active === null || active === document.body,
    move: active instanceof HTMLElement ? active.dataset['move'] : undefined,
    dialogOpen: document.querySelector('[role="dialog"], [role="alertdialog"]') !== null,
  };
  if (!mayRestoreFocus(focus, `${id}:${direction}`)) return;
  const other = direction === 'up' ? 'down' : 'up';
  for (const d of [direction, other]) {
    const button = document.querySelector<HTMLButtonElement>(`[data-move="${id}:${d}"]`);
    if (button && !button.disabled) return button.focus();
  }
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
  seo_title: z.string(),
  seo_description: z.string(),
  noindex: z.boolean(),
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
      seo_title: seoText(term?.seo.title),
      seo_description: seoText(term?.seo.description),
      noindex: term ? isNoindex(term.seo) : false,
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
        seo: termSeo(term?.seo ?? {}, {
          title: values.seo_title,
          description: values.seo_description,
          noindex: values.noindex,
        }),
        ...(term ? { translation_group: term.translation_group } : {}),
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
        <FormAlert errors={errors} />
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
        <section className="rd-form" aria-labelledby={`${id}-search`}>
          <h3 id={`${id}-search`} className="tm-h3">
            Search
          </h3>
          <Field label="Search title" description="Leave empty to use the archive title template.">
            <Input {...register('seo_title')} />
          </Field>
          <Field label="Search description" description="Leave empty to use the archive description template.">
            <Textarea rows={2} {...register('seo_description')} />
          </Field>
          <Controller
            control={control}
            name="noindex"
            render={({ field }) => (
              <Switch checked={field.value} onCheckedChange={field.onChange}>
                Hide from search engines
              </Switch>
            )}
          />
        </section>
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
        <FormAlert errors={errors} />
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

function BulkDeleteConfirm({
  ids,
  label,
  taxonomy,
  onDeleted,
  onDone,
}: {
  ids: string[];
  label: { plural: string; one: string };
  taxonomy: Taxonomy;
  onDeleted: () => void;
  onDone: () => void;
}) {
  const queryClient = useQueryClient();
  const what = count(ids.length, label);
  const remove = useMutation({
    mutationFn: () => bulkDeleteTerms(ids),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: termKeys.lists() });
      showToast(`Deleted ${what}.`);
      onDeleted();
      onDone();
    },
  });
  return (
    <Dialog
      open
      onOpenChange={(open) => !open && onDone()}
      size="sm"
      title={`Delete ${what}?`}
      description={`${ids.length === 1 ? 'It is' : 'They are'} removed from every entry that uses ${ids.length === 1 ? 'it' : 'them'}${taxonomy === 'category' ? ', and child categories move to the top level' : ''}. This can't be undone.`}
      footer={
        <>
          <DialogClose>
            <Button>Cancel</Button>
          </DialogClose>
          <Button variant="danger" disabled={remove.isPending} onClick={() => remove.mutate()}>
            Delete {what}
          </Button>
        </>
      }
    />
  );
}

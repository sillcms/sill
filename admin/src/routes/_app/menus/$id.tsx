import { zodResolver } from '@hookform/resolvers/zod';
import { useMutation, useQuery, useQueryClient, useSuspenseQuery } from '@tanstack/react-query';
import { createFileRoute, Link, useBlocker } from '@tanstack/react-router';
import { useState } from 'react';
import { useFieldArray, useForm } from 'react-hook-form';
import { z } from 'zod';
import { Dialog } from '../../../editor/Dialog';
import { applyServerErrors } from '../../../form-errors';
import {
  depths,
  entrySearchQuery,
  type FlatItem,
  flatten,
  MAX_ITEMS,
  type Menu,
  menuKeys,
  menuQuery,
  moveItem,
  newKey,
  parentOptions,
  putMenu,
  removeItem,
  setParent,
  subtreeEnd,
  toTree,
} from '../../../menus';

export const Route = createFileRoute('/_app/menus/$id')({
  loader: ({ context, params }) => context.queryClient.query({ ...menuQuery(params.id), staleTime: 'static' }),
  component: MenuPage,
});

function MenuPage() {
  const { id } = Route.useParams();
  const { data: menu } = useSuspenseQuery(menuQuery(id));
  return <MenuEditor key={id} menu={menu} />;
}

const ItemSchema = z
  .object({
    key: z.string(),
    parent: z.string(),
    kind: z.enum(['entry', 'url', 'heading']),
    label: z.string().trim().min(1, 'Enter a label.').max(200, 'Use at most 200 characters.'),
    entry_id: z.string().optional(),
    url: z.string().trim().max(2000, 'Use at most 2000 characters.'),
    new_tab: z.boolean(),
    entry: z.object({ title: z.string(), status: z.string(), lang: z.string() }).optional(),
    entry_deleted: z.boolean().optional(),
  })
  .refine((item) => item.kind !== 'url' || item.url !== '', {
    message: 'Enter a site path such as /about, or an http(s) address.',
    path: ['url'],
  });

const MenuFormSchema = z.object({
  name: z.string().trim().min(1, 'Enter a name.').max(200, 'Use at most 200 characters.'),
  description: z.string().max(500, 'Use at most 500 characters.'),
  items: z.array(ItemSchema).max(MAX_ITEMS, `A menu holds at most ${MAX_ITEMS} items.`),
});
type MenuFormValues = z.infer<typeof MenuFormSchema>;
const menuFields = ['name', 'description', 'items'] as const;

function formValues(menu: Menu): MenuFormValues {
  return { name: menu.name, description: menu.description ?? '', items: flatten(menu.items) };
}

function MenuEditor({ menu }: { menu: Menu }) {
  const queryClient = useQueryClient();
  const {
    register,
    control,
    handleSubmit,
    getValues,
    setError,
    reset,
    watch,
    formState: { errors, isDirty },
  } = useForm<MenuFormValues>({ resolver: zodResolver(MenuFormSchema), defaultValues: formValues(menu) });
  const { fields, append, replace } = useFieldArray({ control, name: 'items' });
  const items = watch('items');
  const depth = depths(fields);
  const labelOf = (key: string) => items.find((i) => i.key === key)?.label || '(no label)';

  const save = useMutation({
    mutationFn: (values: MenuFormValues) =>
      putMenu(menu.location, menu.lang, { name: values.name, description: values.description, items: toTree(values.items) }),
    meta: { errorToast: false },
    onSuccess: (saved) => {
      if (saved.id) queryClient.setQueryData(menuKeys.detail(saved.id), saved);
      void queryClient.invalidateQueries({ queryKey: menuKeys.lists() });
      reset(formValues(saved));
      setStatus(`Saved at ${new Date().toLocaleTimeString()}.`);
    },
    onError: (err) => {
      setStatus('Not saved.');
      applyServerErrors(err, setError, menuFields);
    },
  });
  const [status, setStatus] = useState('');

  const unsaved = isDirty || save.isPending;
  const blocker = useBlocker({
    shouldBlockFn: ({ current, next }) => unsaved && next.pathname !== current.pathname,
    enableBeforeUnload: () => unsaved,
    withResolver: true,
  });

  function restructure(change: (flat: FlatItem[]) => FlatItem[]) {
    replace(change(getValues('items')));
  }

  function add(item: Omit<FlatItem, 'key' | 'parent' | 'url' | 'new_tab'>, focus = true) {
    append({ key: newKey(), parent: '', url: '', new_tab: false, ...item }, { shouldFocus: focus });
  }

  const full = fields.length >= MAX_ITEMS;
  const itemsError = errors.items?.message ?? errors.items?.root?.message;

  return (
    <section className="menu-editor">
      <p>
        <Link to="/menus">← All menus</Link>
      </p>
      <h1>
        Menu: {menu.location} <span className="hint">({menu.lang})</span>
      </h1>
      <form className="entry-form" noValidate onSubmit={handleSubmit((values) => save.mutate(values))}>
        <div role="alert" className="form-error">
          {errors.root?.server?.message}
        </div>
        <label htmlFor="menu-name">Name</label>
        <input
          id="menu-name"
          {...register('name')}
          aria-invalid={errors.name ? true : undefined}
          aria-describedby={errors.name ? 'menu-name-error' : undefined}
        />
        {errors.name && (
          <p id="menu-name-error" className="form-error">
            {errors.name.message}
          </p>
        )}
        <label htmlFor="menu-description">Description</label>
        <textarea
          id="menu-description"
          rows={2}
          {...register('description')}
          aria-invalid={errors.description ? true : undefined}
          aria-describedby={`menu-description-help${errors.description ? ' menu-description-error' : ''}`}
        />
        <p id="menu-description-help" className="hint">
          Help text for editors about where this menu shows.
        </p>
        {errors.description && (
          <p id="menu-description-error" className="form-error">
            {errors.description.message}
          </p>
        )}

        <h2 id="items-title">Items</h2>
        {itemsError && (
          <p role="alert" className="form-error">
            {itemsError}
          </p>
        )}
        {fields.length === 0 && <p className="hint">No items yet. Add a page, a link or a heading below.</p>}
        <ol className="menu-items" aria-labelledby="items-title">
          {fields.map((field, i) => {
            const d = depth[i] ?? 1;
            const label = labelOf(field.key);
            const itemErrors = errors.items?.[i];
            const siblings = fields.filter((f) => f.parent === field.parent);
            const at = siblings.findIndex((f) => f.key === field.key);
            return (
              <li key={field.id} className={`menu-item depth-${d}`}>
                <div className="menu-item-row">
                  <label>
                    Label
                    <input
                      {...register(`items.${i}.label`)}
                      aria-invalid={itemErrors?.label ? true : undefined}
                    />
                  </label>
                  {field.kind === 'url' && (
                    <label>
                      Address
                      <input
                        {...register(`items.${i}.url`)}
                        placeholder="/about or https://…"
                        aria-invalid={itemErrors?.url ? true : undefined}
                      />
                    </label>
                  )}
                  {field.kind === 'entry' && (
                    <span className={field.entry_deleted || !field.entry_id ? 'form-error' : 'hint'}>
                      {field.entry_deleted || !field.entry_id
                        ? 'The linked entry was deleted. Remove this item or turn it into a link.'
                        : `Entry: ${field.entry?.title ?? field.entry_id}${field.entry && field.entry.status !== 'published' ? ` (${field.entry.status}, hidden on the site)` : ''}`}
                    </span>
                  )}
                  {field.kind === 'heading' && <span className="hint">Heading, not a link</span>}
                  {field.kind !== 'heading' && (
                    <label className="inline">
                      <input type="checkbox" {...register(`items.${i}.new_tab`)} />
                      New tab
                    </label>
                  )}
                </div>
                {(itemErrors?.label || itemErrors?.url) && (
                  <p className="form-error">{itemErrors.label?.message ?? itemErrors.url?.message}</p>
                )}
                <div className="row-actions">
                  <label>
                    Parent
                    <select
                      value={field.parent}
                      onChange={(e) => restructure((flat) => setParent(flat, i, e.target.value))}
                    >
                      {parentOptions(fields, i).map((key) => (
                        <option key={key} value={key}>
                          {key === '' ? 'Top level' : labelOf(key)}
                        </option>
                      ))}
                    </select>
                  </label>
                  <button
                    type="button"
                    className="secondary"
                    disabled={at <= 0}
                    aria-label={`Move ${label} up`}
                    onClick={() => restructure((flat) => moveItem(flat, i, -1))}
                  >
                    Up
                  </button>
                  <button
                    type="button"
                    className="secondary"
                    disabled={at === siblings.length - 1}
                    aria-label={`Move ${label} down`}
                    onClick={() => restructure((flat) => moveItem(flat, i, 1))}
                  >
                    Down
                  </button>
                  {field.kind === 'entry' && (field.entry_deleted || !field.entry_id) && (
                    <button
                      type="button"
                      className="secondary"
                      onClick={() =>
                        restructure((flat) => flat.map((f, j) => (j === i ? { ...f, kind: 'url', entry_id: undefined } : f)))
                      }
                    >
                      Turn into link
                    </button>
                  )}
                  <button
                    type="button"
                    className="secondary"
                    aria-label={`Remove ${label}${subtreeEnd(fields, i) > i + 1 ? ' and its sub-items' : ''}`}
                    onClick={() => restructure((flat) => removeItem(flat, i))}
                  >
                    Remove
                  </button>
                </div>
              </li>
            );
          })}
        </ol>

        <div className="save-bar">
          <button type="submit" disabled={save.isPending}>
            {save.isPending ? 'Saving…' : 'Save menu'}
          </button>
          <span aria-live="polite" className="hint">
            {save.isPending ? 'Saving…' : isDirty ? 'Unsaved changes.' : status}
          </span>
        </div>
      </form>

      <section className="panel menu-add" aria-labelledby="add-title">
        <h2 id="add-title">Add items</h2>
        {full && <p className="hint">This menu has the most items a menu can hold.</p>}
        <div className="row-actions">
          <button type="button" disabled={full} onClick={() => add({ kind: 'url', label: '' })}>
            Add link
          </button>
          <button type="button" disabled={full} onClick={() => add({ kind: 'heading', label: '' })}>
            Add heading
          </button>
        </div>
        <EntryPicker
          lang={menu.lang}
          disabled={full}
          onPick={(entry) =>
            add(
              { kind: 'entry', label: entry.title, entry_id: entry.id, entry: { title: entry.title, status: entry.status, lang: entry.lang } },
              false,
            )
          }
        />
      </section>

      <Dialog open={blocker.status === 'blocked'} role="alertdialog" title="Leave without saving?" onClose={() => blocker.reset?.()}>
        <p>{save.isPending ? 'A save is still running.' : 'You have changes to this menu that are not saved yet.'}</p>
        <div className="dialog-actions">
          <button type="button" onClick={() => blocker.reset?.()}>
            Stay
          </button>
          <button type="button" className="secondary" onClick={() => blocker.proceed?.()}>
            Leave
          </button>
        </div>
      </Dialog>
    </section>
  );
}

function EntryPicker({
  lang,
  disabled,
  onPick,
}: {
  lang: string;
  disabled: boolean;
  onPick: (entry: { id: string; title: string; status: string; lang: string }) => void;
}) {
  const [q, setQ] = useState('');
  const results = useQuery(entrySearchQuery(lang, q));
  return (
    <div className="entry-picker">
      <label htmlFor="entry-search">Add a page or post ({lang})</label>
      <input
        id="entry-search"
        type="search"
        maxLength={200}
        defaultValue={q}
        onKeyDown={(e) => {
          if (e.key === 'Enter') setQ(e.currentTarget.value.trim());
        }}
        onBlur={(e) => setQ(e.currentTarget.value.trim())}
        aria-describedby="entry-search-help"
      />
      <p id="entry-search-help" className="hint">
        Press Enter to search titles and slugs. The item follows the entry when its address changes.
      </p>
      {results.isPending ? (
        <p>Loading…</p>
      ) : results.isError ? (
        <p role="alert">Could not search entries.</p>
      ) : results.data.length === 0 ? (
        <p className="hint">No entries match.</p>
      ) : (
        <ul className="picker-results">
          {results.data.map((entry) => (
            <li key={entry.id}>
              <span>
                {entry.title} <span className="hint">/{entry.slug} · {entry.status}</span>
              </span>
              <button type="button" className="secondary" disabled={disabled} onClick={() => onPick(entry)}>
                Add
              </button>
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}

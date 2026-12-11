import { zodResolver } from '@hookform/resolvers/zod';
import { useMutation, useQuery, useQueryClient, useSuspenseQuery } from '@tanstack/react-query';
import { createFileRoute, Link, useBlocker } from '@tanstack/react-router';
import { ArrowDown, ArrowUp, Heading, Link2, Trash2 } from 'lucide-react';
import { useState } from 'react';
import { Controller, useFieldArray, useForm } from 'react-hook-form';
import { z } from 'zod';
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
import { Badge } from '../../../ui/Badge';
import { Button, IconButton } from '../../../ui/Button';
import { Checkbox } from '../../../ui/Choice';
import { Field, Input, Textarea } from '../../../ui/Field';
import { Dialog } from '../../../ui/Overlay';
import { Card, Page, PageHeader } from '../../../ui/Page';
import { Select } from '../../../ui/Select';
import '../../../screens.css';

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
    <Page className="mn-edit">
      <PageHeader
        title={
          <>
            Menu: <span className="pg-mono mn-loc">{menu.location}</span>
          </>
        }
        sub={
          <>
            <Link to="/menus">All menus</Link> · {menu.lang.toUpperCase()}
          </>
        }
      />
      <div className="mn-cols">
        <form className="mn-main" noValidate onSubmit={handleSubmit((values) => save.mutate(values))}>
          <Card
            title="Details"
            footer={
              <>
                <span aria-live="polite" className="pg-note mn-status">
                  {save.isPending ? 'Saving…' : isDirty ? 'Unsaved changes.' : status}
                </span>
                <Button type="submit" variant="primary" disabled={save.isPending}>
                  {save.isPending ? 'Saving…' : 'Save menu'}
                </Button>
              </>
            }
          >
            {errors.root?.server?.message && (
              <p role="alert" className="pg-alert">
                {errors.root.server.message}
              </p>
            )}
            <Field label="Name" error={errors.name?.message}>
              <Input {...register('name')} />
            </Field>
            <Field
              label="Description"
              error={errors.description?.message}
              description="Help text for editors about where this menu shows."
            >
              <Textarea rows={2} {...register('description')} />
            </Field>

            <h2 id="items-title" className="mn-h2">
              Items
            </h2>
            {itemsError && (
              <p role="alert" className="pg-alert">
                {itemsError}
              </p>
            )}
            {fields.length === 0 && <p className="pg-note">No items yet. Add a page, a link or a heading.</p>}
            <ol className="mn-items" aria-labelledby="items-title">
              {fields.map((field, i) => {
                const d = depth[i] ?? 1;
                const label = labelOf(field.key);
                const itemErrors = errors.items?.[i];
                const siblings = fields.filter((f) => f.parent === field.parent);
                const at = siblings.findIndex((f) => f.key === field.key);
                const broken = field.kind === 'entry' && (field.entry_deleted || !field.entry_id);
                return (
                  <li key={field.id} className={`mn-item mn-d${d}`}>
                    <div className="mn-item-row">
                      <Field label="Label" error={itemErrors?.label?.message} className="mn-grow">
                        <Input {...register(`items.${i}.label`)} />
                      </Field>
                      {field.kind === 'url' && (
                        <Field label="Address" error={itemErrors?.url?.message} className="mn-grow">
                          <Input {...register(`items.${i}.url`)} placeholder="/about or https://…" />
                        </Field>
                      )}
                      <Select
                        label="Parent"
                        className="mn-parent"
                        value={field.parent}
                        onValueChange={(v) => restructure((flat) => setParent(flat, i, v))}
                        options={parentOptions(fields, i).map((key) => ({
                          value: key,
                          label: key === '' ? 'Top level' : labelOf(key),
                        }))}
                      />
                    </div>
                    <div className="mn-item-row mn-item-meta">
                      {field.kind === 'entry' &&
                        (broken ? (
                          <span className="ui-error">The linked entry was deleted. Remove this item or turn it into a link.</span>
                        ) : (
                          <span className="pg-note">
                            <Badge tone="info">Entry</Badge> {field.entry?.title ?? field.entry_id}
                            {field.entry && field.entry.status !== 'published' && ` (${field.entry.status}, hidden on the site)`}
                          </span>
                        ))}
                      {field.kind === 'url' && <Badge>Link</Badge>}
                      {field.kind === 'heading' && <Badge>Heading, not a link</Badge>}
                      {field.kind !== 'heading' && (
                        <Controller
                          control={control}
                          name={`items.${i}.new_tab`}
                          render={({ field: f }) => (
                            <Checkbox checked={f.value} onCheckedChange={f.onChange}>
                              New tab
                            </Checkbox>
                          )}
                        />
                      )}
                      <span className="pg-grow" />
                      {broken && (
                        <Button
                          size="sm"
                          onClick={() =>
                            restructure((flat) => flat.map((f, j) => (j === i ? { ...f, kind: 'url', entry_id: undefined } : f)))
                          }
                        >
                          Turn into link
                        </Button>
                      )}
                      <IconButton
                        bordered
                        label={`Move ${label} up`}
                        disabled={at <= 0}
                        onClick={() => restructure((flat) => moveItem(flat, i, -1))}
                      >
                        <ArrowUp size={14} aria-hidden />
                      </IconButton>
                      <IconButton
                        bordered
                        label={`Move ${label} down`}
                        disabled={at === siblings.length - 1}
                        onClick={() => restructure((flat) => moveItem(flat, i, 1))}
                      >
                        <ArrowDown size={14} aria-hidden />
                      </IconButton>
                      <IconButton
                        bordered
                        label={`Remove ${label}${subtreeEnd(fields, i) > i + 1 ? ' and its sub-items' : ''}`}
                        onClick={() => restructure((flat) => removeItem(flat, i))}
                      >
                        <Trash2 size={14} aria-hidden />
                      </IconButton>
                    </div>
                  </li>
                );
              })}
            </ol>
          </Card>
        </form>

        <section className="mn-side" aria-labelledby="add-title">
          <Card title={<span id="add-title">Add items</span>}>
            {full && <p className="pg-note">This menu has the most items a menu can hold.</p>}
            <div className="pg-row">
              <Button size="sm" disabled={full} onClick={() => add({ kind: 'url', label: '' })}>
                <Link2 size={14} className="ui-icon" aria-hidden />
                Add link
              </Button>
              <Button size="sm" disabled={full} onClick={() => add({ kind: 'heading', label: '' })}>
                <Heading size={14} className="ui-icon" aria-hidden />
                Add heading
              </Button>
            </div>
            <EntryPicker
              lang={menu.lang}
              disabled={full}
              onPick={(entry) =>
                add(
                  {
                    kind: 'entry',
                    label: entry.title,
                    entry_id: entry.id,
                    entry: { title: entry.title, status: entry.status, lang: entry.lang },
                  },
                  false,
                )
              }
            />
          </Card>
        </section>
      </div>

      <Dialog
        open={blocker.status === 'blocked'}
        onOpenChange={(open) => !open && blocker.reset?.()}
        size="sm"
        title="Leave without saving?"
        description={save.isPending ? 'A save is still running.' : 'You have changes to this menu that are not saved yet.'}
        footer={
          <>
            <Button onClick={() => blocker.proceed?.()}>Leave</Button>
            <Button variant="primary" onClick={() => blocker.reset?.()}>
              Stay
            </Button>
          </>
        }
      />
    </Page>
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
    <div className="mn-picker">
      <Field
        label={`Add a page or post (${lang})`}
        description="Press Enter to search titles and slugs. The item follows the entry when its address changes."
      >
        <Input
          type="search"
          maxLength={200}
          defaultValue={q}
          onKeyDown={(e) => {
            if (e.key === 'Enter') setQ(e.currentTarget.value.trim());
          }}
          onBlur={(e) => setQ(e.currentTarget.value.trim())}
        />
      </Field>
      {results.isPending ? (
        <p className="pg-note">Loading…</p>
      ) : results.isError ? (
        <p role="alert" className="pg-alert">
          Could not search entries.
        </p>
      ) : results.data.length === 0 ? (
        <p className="pg-note">No entries match.</p>
      ) : (
        <ul className="mn-results">
          {results.data.map((entry) => (
            <li key={entry.id}>
              <span className="mn-result-text">
                <span>{entry.title}</span>
                <span className="pg-mono">
                  /{entry.slug} · {entry.status}
                </span>
              </span>
              <Button size="sm" disabled={disabled} onClick={() => onPick(entry)}>
                Add
              </Button>
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}

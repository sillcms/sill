import { zodResolver } from '@hookform/resolvers/zod';
import { noop, useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { createFileRoute, Link, useNavigate } from '@tanstack/react-router';
import { useId, useState } from 'react';
import { useForm } from 'react-hook-form';
import { z } from 'zod';
import { Dialog } from '../../../editor/Dialog';
import { applyServerErrors } from '../../../form-errors';
import { defaultLanguage, languageList, languagesQuery } from '../../../languages';
import { ApiError } from '../../../api';
import { copyMenu, createMenu, deleteMenu, type Menu, menuKeys, menuListQuery } from '../../../menus';
import { showToast } from '../../../toast';

export const Route = createFileRoute('/_app/menus/')({
  loader: ({ context }) => {
    void context.queryClient.query(menuListQuery).catch(noop);
  },
  component: MenusPage,
});

type Open = { kind: 'create' } | { kind: 'copy' | 'delete'; menu: Menu } | null;

function MenusPage() {
  const { data, isPending, isError, isSuccess } = useQuery(menuListQuery);
  const known = useQuery(languagesQuery);
  const [open, setOpen] = useState<Open>(null);
  const menus = data ?? [];
  const languages = languageList(known.data, menus.map((m) => m.lang));

  return (
    <section className="entries">
      <h1>Menus</h1>
      <div className="filters">
        <button type="button" disabled={!isSuccess} onClick={() => setOpen({ kind: 'create' })}>
          New menu
        </button>
      </div>
      {isPending ? (
        <p>Loading…</p>
      ) : isError ? (
        <p role="alert">Could not load menus.</p>
      ) : (
        <table>
          <thead>
            <tr>
              <th scope="col">Name</th>
              <th scope="col">Location</th>
              <th scope="col">Language</th>
              <th scope="col">Updated</th>
              <th scope="col">Actions</th>
            </tr>
          </thead>
          <tbody>
            {menus.length === 0 && (
              <tr>
                <td colSpan={5}>No menus yet.</td>
              </tr>
            )}
            {menus.map((menu) =>
              menu.id ? (
                <tr key={menu.id}>
                  <td>
                    <Link to="/menus/$id" params={{ id: menu.id }}>
                      {menu.name}
                    </Link>
                    {menu.description && <div className="hint">{menu.description}</div>}
                  </td>
                  <td>{menu.location}</td>
                  <td>{menu.lang}</td>
                  <td>{menu.updated_at && new Date(menu.updated_at).toLocaleString()}</td>
                  <td className="row-actions">
                    <button type="button" onClick={() => setOpen({ kind: 'copy', menu })}>
                      Copy to language
                    </button>
                    <button type="button" onClick={() => setOpen({ kind: 'delete', menu })}>
                      Delete
                    </button>
                  </td>
                </tr>
              ) : null,
            )}
          </tbody>
        </table>
      )}

      <Dialog open={open?.kind === 'create'} title="New menu" onClose={() => setOpen(null)}>
        {open?.kind === 'create' && (
          <CreateMenuForm
            menus={menus}
            languages={languages}
            defaultLang={defaultLanguage(known.data) ?? languages[0] ?? ''}
            onDone={() => setOpen(null)}
          />
        )}
      </Dialog>
      <Dialog open={open?.kind === 'copy'} title="Copy menu to another language" onClose={() => setOpen(null)}>
        {open?.kind === 'copy' && (
          <CopyMenuForm menu={open.menu} menus={menus} languages={languages} onDone={() => setOpen(null)} />
        )}
      </Dialog>
      <Dialog open={open?.kind === 'delete'} role="alertdialog" title="Delete menu" onClose={() => setOpen(null)}>
        {open?.kind === 'delete' && <DeleteMenu menu={open.menu} onDone={() => setOpen(null)} />}
      </Dialog>
    </section>
  );
}

const LOCATION_RE = /^[a-z0-9]+(-[a-z0-9]+)*$/;

const CreateSchema = z.object({
  name: z.string().trim().min(1, 'Enter a name.').max(200, 'Use at most 200 characters.'),
  location: z
    .string()
    .max(100, 'Use at most 100 characters.')
    .regex(LOCATION_RE, 'Use lowercase letters, digits and single dashes, such as main or footer.'),
  lang: z.string().trim().min(1, 'Choose a language.'),
});
type CreateValues = z.infer<typeof CreateSchema>;
const createFields = ['name', 'location', 'lang'] as const;

function CreateMenuForm({
  menus,
  languages,
  defaultLang,
  onDone,
}: {
  menus: Menu[];
  languages: string[];
  defaultLang: string;
  onDone: () => void;
}) {
  const queryClient = useQueryClient();
  const navigate = useNavigate();
  const id = useId();
  const {
    register,
    handleSubmit,
    setError,
    formState: { errors },
  } = useForm<CreateValues>({
    resolver: zodResolver(CreateSchema),
    defaultValues: { name: '', location: '', lang: defaultLang },
  });
  const create = useMutation({
    mutationFn: (values: CreateValues) => createMenu(values.location, values.lang, { name: values.name, items: [] }),
    meta: { errorToast: false },
    onSuccess: (menu) => {
      void queryClient.invalidateQueries({ queryKey: menuKeys.lists() });
      onDone();
      if (menu.id) {
        queryClient.setQueryData(menuKeys.detail(menu.id), menu);
        void navigate({ to: '/menus/$id', params: { id: menu.id } });
      }
    },
    onError: (err, values) => {
      if (err instanceof ApiError && err.status === 409) {
        void queryClient.invalidateQueries({ queryKey: menuKeys.lists() });
        setError('location', { message: existsMessage(values.lang) }, { shouldFocus: true });
        return;
      }
      applyServerErrors(err, setError, createFields);
    },
  });

  function submit(values: CreateValues) {
    if (menus.some((m) => m.location === values.location && m.lang === values.lang)) {
      setError('location', { message: existsMessage(values.lang) }, { shouldFocus: true });
      return;
    }
    create.mutate(values);
  }

  const field = (name: (typeof createFields)[number]) => ({
    id: `${id}-${name}`,
    'aria-invalid': errors[name] ? true : undefined,
    'aria-describedby': errors[name] ? `${id}-${name}-error` : undefined,
  });
  const fieldError = (name: (typeof createFields)[number]) =>
    errors[name] && (
      <p id={`${id}-${name}-error`} className="form-error">
        {errors[name].message}
      </p>
    );

  return (
    <form noValidate onSubmit={handleSubmit(submit)}>
      <div role="alert" className="form-error">
        {errors.root?.server?.message}
      </div>
      <label htmlFor={`${id}-name`}>Name</label>
      <input {...field('name')} {...register('name')} />
      {fieldError('name')}
      <label htmlFor={`${id}-location`}>Location</label>
      <input {...field('location')} {...register('location')} />
      <p className="hint">The theme places a menu by its location, such as main or footer.</p>
      {fieldError('location')}
      <label htmlFor={`${id}-lang`}>Language</label>
      <input {...field('lang')} list={`${id}-langs`} {...register('lang')} />
      <datalist id={`${id}-langs`}>
        {languages.map((l) => (
          <option key={l} value={l} />
        ))}
      </datalist>
      {fieldError('lang')}
      <div className="dialog-actions">
        <button type="submit" disabled={create.isPending}>
          Create
        </button>
        <button type="button" className="secondary" onClick={onDone}>
          Cancel
        </button>
      </div>
    </form>
  );
}

function existsMessage(lang: string) {
  return `This location already has a menu in ${lang}. Open it from the list.`;
}

const CopySchema = z.object({ lang: z.string().trim().min(1, 'Choose a language.') });
type CopyValues = z.infer<typeof CopySchema>;

function CopyMenuForm({
  menu,
  menus,
  languages,
  onDone,
}: {
  menu: Menu;
  menus: Menu[];
  languages: string[];
  onDone: () => void;
}) {
  const queryClient = useQueryClient();
  const navigate = useNavigate();
  const id = useId();
  const taken = new Set(menus.filter((m) => m.location === menu.location).map((m) => m.lang));
  const free = languages.filter((l) => !taken.has(l));
  const {
    register,
    handleSubmit,
    setError,
    formState: { errors },
  } = useForm<CopyValues>({ resolver: zodResolver(CopySchema), defaultValues: { lang: free[0] ?? '' } });
  const copy = useMutation({
    mutationFn: (values: CopyValues) => copyMenu(menu.location, values.lang, menu.lang),
    meta: { errorToast: false },
    onSuccess: (created) => {
      void queryClient.invalidateQueries({ queryKey: menuKeys.lists() });
      onDone();
      if (created.id) {
        queryClient.setQueryData(menuKeys.detail(created.id), created);
        void navigate({ to: '/menus/$id', params: { id: created.id } });
      }
    },
    onError: (err) => applyServerErrors(err, setError, ['lang']),
  });

  return (
    <form noValidate onSubmit={handleSubmit((values) => copy.mutate(values))}>
      <p>
        Creates the {menu.location} menu in another language from the {menu.lang} one. Links to entries point at their
        translations where one exists.
      </p>
      <div role="alert" className="form-error">
        {errors.root?.server?.message}
      </div>
      <label htmlFor={`${id}-lang`}>Language</label>
      <input
        id={`${id}-lang`}
        list={`${id}-langs`}
        aria-invalid={errors.lang ? true : undefined}
        aria-describedby={errors.lang ? `${id}-lang-error` : undefined}
        {...register('lang')}
      />
      <datalist id={`${id}-langs`}>
        {free.map((l) => (
          <option key={l} value={l} />
        ))}
      </datalist>
      {errors.lang && (
        <p id={`${id}-lang-error`} className="form-error">
          {errors.lang.message}
        </p>
      )}
      <div className="dialog-actions">
        <button type="submit" disabled={copy.isPending}>
          Copy
        </button>
        <button type="button" className="secondary" onClick={onDone}>
          Cancel
        </button>
      </div>
    </form>
  );
}

function DeleteMenu({ menu, onDone }: { menu: Menu; onDone: () => void }) {
  const queryClient = useQueryClient();
  const remove = useMutation({
    mutationFn: (id: string) => deleteMenu(id),
    onSuccess: (_, id) => {
      queryClient.removeQueries({ queryKey: menuKeys.detail(id) });
      void queryClient.invalidateQueries({ queryKey: menuKeys.lists() });
      showToast(`Deleted the menu “${menu.name}”.`);
      onDone();
    },
  });
  return (
    <>
      <p>
        Delete “{menu.name}” ({menu.location}, {menu.lang}) and all its items? The site stops showing it.
      </p>
      <div className="dialog-actions">
        <button type="button" disabled={remove.isPending || !menu.id} onClick={() => menu.id && remove.mutate(menu.id)}>
          Delete
        </button>
        <button type="button" className="secondary" onClick={onDone}>
          Cancel
        </button>
      </div>
    </>
  );
}

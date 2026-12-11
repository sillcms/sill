import { zodResolver } from '@hookform/resolvers/zod';
import { noop, useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { createFileRoute, Link, useNavigate } from '@tanstack/react-router';
import { Copy, MoreHorizontal, Pencil, Trash2 } from 'lucide-react';
import { useId, useState } from 'react';
import { useForm } from 'react-hook-form';
import { z } from 'zod';
import { ApiError } from '../../../api';
import { applyServerErrors } from '../../../form-errors';
import { defaultLanguage, languageList, languagesQuery } from '../../../languages';
import { copyMenu, createMenu, deleteMenu, type Menu, menuKeys, menuListQuery } from '../../../menus';
import { showToast } from '../../../toast';
import { Badge } from '../../../ui/Badge';
import { Button, IconButton } from '../../../ui/Button';
import { Field, Input } from '../../../ui/Field';
import { Menu as ActionMenu, MenuItem, MenuSeparator } from '../../../ui/Menu';
import { Dialog, DialogClose } from '../../../ui/Overlay';
import { EmptyState, LoadError, NewAction, Page, PageHeader, SkeletonRows } from '../../../ui/Page';
import { Table } from '../../../ui/Table';
import '../../../screens.css';

export const Route = createFileRoute('/_app/menus/')({
  loader: ({ context }) => {
    void context.queryClient.query(menuListQuery).catch(noop);
  },
  component: MenusPage,
});

type Open = { kind: 'create' } | { kind: 'copy' | 'delete'; menu: Menu } | null;

function MenusPage() {
  const { data, isPending, isError, isSuccess, refetch } = useQuery(menuListQuery);
  const known = useQuery(languagesQuery);
  const navigate = useNavigate();
  const [open, setOpen] = useState<Open>(null);
  const menus = data ?? [];
  const languages = languageList(known.data, menus.map((m) => m.lang));
  const close = () => setOpen(null);
  const count = menus.filter((m) => m.id).length;

  return (
    <Page>
      <NewAction label="New menu" disabled={!isSuccess} onClick={() => setOpen({ kind: 'create' })} />
      <PageHeader title="Menus" sub={isSuccess ? `${count} ${count === 1 ? 'menu' : 'menus'}` : undefined} />
      {isError && !data ? (
        <div className="ui-tbl-wrap">
          <LoadError what="menus" onRetry={() => void refetch()} />
        </div>
      ) : (
        <div className="pg-tbl pg-wide pg-stack">
          <Table label="Menus">
            <thead>
              <tr>
                <th scope="col">Name</th>
                <th scope="col">Location</th>
                <th scope="col">Language</th>
                <th scope="col" className="ui-num">
                  Updated
                </th>
                <th scope="col" className="pg-act">
                  <span className="ui-sr">Actions</span>
                </th>
              </tr>
            </thead>
            <tbody>
              {isPending && <SkeletonRows cols={5} rows={3} />}
              {menus.map((menu) => {
                const id = menu.id;
                if (!id) return null;
                return (
                  <tr key={id}>
                    <td>
                      <Link className="mn-name" to="/menus/$id" params={{ id }}>
                        {menu.name}
                      </Link>
                      {menu.description && <span className="pg-sub">{menu.description}</span>}
                    </td>
                    <td>
                      <span className="pg-mono">{menu.location}</span>
                    </td>
                    <td>
                      <Badge>{menu.lang.toUpperCase()}</Badge>
                    </td>
                    <td className="ui-num pg-mut" data-label="Updated">{menu.updated_at && new Date(menu.updated_at).toLocaleString()}</td>
                    <td className="pg-act">
                      <ActionMenu
                        label={`Actions for ${menu.name}`}
                        trigger={
                          <IconButton label={`Actions for ${menu.name}`}>
                            <MoreHorizontal size={16} aria-hidden />
                          </IconButton>
                        }
                      >
                        <MenuItem
                          icon={<Pencil size={16} className="ui-icon" aria-hidden />}
                          onClick={() => void navigate({ to: '/menus/$id', params: { id } })}
                        >
                          Edit
                        </MenuItem>
                        <MenuItem
                          icon={<Copy size={16} className="ui-icon" aria-hidden />}
                          onClick={() => setOpen({ kind: 'copy', menu })}
                        >
                          Copy to language…
                        </MenuItem>
                        <MenuSeparator />
                        <MenuItem
                          danger
                          icon={<Trash2 size={16} className="ui-icon" aria-hidden />}
                          onClick={() => setOpen({ kind: 'delete', menu })}
                        >
                          Delete…
                        </MenuItem>
                      </ActionMenu>
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </Table>
          {isSuccess && count === 0 && <EmptyState title="No menus yet." />}
        </div>
      )}

      {open?.kind === 'create' && (
        <CreateMenuForm
          menus={menus}
          languages={languages}
          defaultLang={defaultLanguage(known.data) ?? languages[0] ?? ''}
          onDone={close}
        />
      )}
      {open?.kind === 'copy' && <CopyMenuForm menu={open.menu} menus={menus} languages={languages} onDone={close} />}
      {open?.kind === 'delete' && <DeleteMenu menu={open.menu} onDone={close} />}
    </Page>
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

  return (
    <Dialog
      open
      onOpenChange={(open) => !open && onDone()}
      title="New menu"
      footer={<FormFooter form={id} label="Create" busy={create.isPending} />}
    >
      <form id={id} className="rd-form" noValidate onSubmit={handleSubmit(submit)}>
        {errors.root?.server?.message && (
          <p role="alert" className="pg-alert">
            {errors.root.server.message}
          </p>
        )}
        <Field label="Name" error={errors.name?.message}>
          <Input {...register('name')} />
        </Field>
        <Field
          label="Location"
          error={errors.location?.message}
          description="The theme places a menu by its location, such as main or footer."
        >
          <Input className="pg-mono" {...register('location')} />
        </Field>
        <Field label="Language" error={errors.lang?.message}>
          <Input list={`${id}-langs`} {...register('lang')} />
        </Field>
        <datalist id={`${id}-langs`}>
          {languages.map((l) => (
            <option key={l} value={l} />
          ))}
        </datalist>
      </form>
    </Dialog>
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
    <Dialog
      open
      onOpenChange={(open) => !open && onDone()}
      title="Copy menu to another language"
      description={`Creates the ${menu.location} menu in another language from the ${menu.lang} one. Links to entries point at their translations where one exists.`}
      footer={<FormFooter form={id} label="Copy" busy={copy.isPending} />}
    >
      <form id={id} className="rd-form" noValidate onSubmit={handleSubmit((values) => copy.mutate(values))}>
        {errors.root?.server?.message && (
          <p role="alert" className="pg-alert">
            {errors.root.server.message}
          </p>
        )}
        <Field label="Language" error={errors.lang?.message}>
          <Input list={`${id}-langs`} {...register('lang')} />
        </Field>
        <datalist id={`${id}-langs`}>
          {free.map((l) => (
            <option key={l} value={l} />
          ))}
        </datalist>
      </form>
    </Dialog>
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
    <Dialog
      open
      onOpenChange={(open) => !open && onDone()}
      size="sm"
      title="Delete menu"
      description={`Delete “${menu.name}” (${menu.location}, ${menu.lang}) and all its items? The site stops showing it.`}
      footer={
        <>
          <DialogClose>
            <Button>Cancel</Button>
          </DialogClose>
          <Button
            variant="danger"
            disabled={remove.isPending || !menu.id}
            onClick={() => menu.id && remove.mutate(menu.id)}
          >
            Delete
          </Button>
        </>
      }
    />
  );
}

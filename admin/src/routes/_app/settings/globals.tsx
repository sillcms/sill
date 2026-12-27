import { zodResolver } from '@hookform/resolvers/zod';
import { noop, useMutation, useQuery, useQueryClient, useSuspenseQuery } from '@tanstack/react-query';
import { createFileRoute, Link, useBlocker } from '@tanstack/react-router';
import { MoreHorizontal, Pencil, Trash2 } from 'lucide-react';
import { useState } from 'react';
import { Controller, useForm } from 'react-hook-form';
import { z } from 'zod';
import { ApiError, errorText, sessionQuery } from '../../../api';
import { can } from '../../../capabilities';
import { applyServerErrors } from '../../../form-errors';
import {
  createGlobal,
  deleteGlobal,
  type Global,
  type GlobalInput,
  globalKeys,
  globalsQuery,
  globalTypes,
  globalUsageQuery,
  textToValue,
  updateGlobal,
  valueSummary,
  valueToText,
} from '../../../globals';
import { type AdminLanguage, languagesQuery } from '../../../languages';
import { SettingsLayout } from '../../../settings-layout';
import { showToast } from '../../../toast';
import { Badge } from '../../../ui/Badge';
import { Button, IconButton } from '../../../ui/Button';
import { Switch } from '../../../ui/Choice';
import { Field, FormAlert, Input, Textarea } from '../../../ui/Field';
import { Menu, MenuItem } from '../../../ui/Menu';
import { Dialog, DialogClose } from '../../../ui/Overlay';
import { LoadError, NewAction, Page, PageHeader, SkeletonRows } from '../../../ui/Page';
import { Select } from '../../../ui/Select';
import { Table } from '../../../ui/Table';
import '../../../screens.css';

export const Route = createFileRoute('/_app/settings/globals')({
  loader: ({ context }) => {
    const me = context.queryClient.getQueryData(sessionQuery.queryKey);
    if (me && can(me, 'settings:manage')) {
      void context.queryClient.query(globalsQuery).catch(noop);
      void context.queryClient.query(languagesQuery).catch(noop);
    }
  },
  component: GlobalsPage,
});

// Fields the bundled themes show in their footers, so deleting one changes every page.
const THEME_KEYS = new Set(['address', 'phone', 'email', 'social_links', 'footer_text']);

function GlobalsPage() {
  const { data: me } = useSuspenseQuery(sessionQuery);
  const allowed = can(me, 'settings:manage');
  const queryClient = useQueryClient();
  const { data, isPending, isError, refetch } = useQuery({ ...globalsQuery, enabled: allowed });
  const { data: languages } = useQuery({ ...languagesQuery, enabled: allowed });
  const [adding, setAdding] = useState(false);
  const [editing, setEditing] = useState<Global | null>(null);
  const [deleting, setDeleting] = useState<Global | null>(null);

  if (!allowed) {
    return (
      <Page>
        <PageHeader title="Globals" />
        <p className="pg-alert" role="alert">
          Only administrators can manage globals. You can still insert a global value in a text block from the editor.
        </p>
      </Page>
    );
  }

  const refresh = () => void queryClient.invalidateQueries({ queryKey: globalKeys.all });
  const rows = data ?? [];
  const langs = (languages ?? []).filter((language) => language.active);
  const defaultLang = langs.find((language) => language.is_default)?.code;

  return (
    <SettingsLayout active="globals">
      <Page>
        <NewAction label="Add global" onClick={() => setAdding(true)} />
        <PageHeader
          title="Globals"
          sub="Site-wide fields that themes show and text blocks insert. A language without its own value shows the default language's."
        />
        {isError && !data ? (
          <div className="ui-tbl-wrap">
            <LoadError what="globals" onRetry={() => void refetch()} />
          </div>
        ) : (
          <div className="pg-tbl pg-wide pg-stack">
            <Table label="Globals">
              <thead>
                <tr>
                  <th scope="col">Global</th>
                  <th scope="col">Type</th>
                  <th scope="col">Value</th>
                  <th scope="col">Languages</th>
                  <th scope="col" className="pg-act">
                    <span className="ui-sr">Actions</span>
                  </th>
                </tr>
              </thead>
              <tbody>
                {isPending && <SkeletonRows cols={5} />}
                {rows.map((global) => {
                  const summary = valueSummary(defaultLang ? global.values[defaultLang] : undefined);
                  const count = Object.keys(global.values).length;
                  return (
                    <tr key={global.id}>
                      <td>
                        <span className="pg-row">
                          {global.label}
                          {!global.public && <Badge>Hidden</Badge>}
                        </span>
                        <span className="pg-sub pg-mono">{global.key}</span>
                      </td>
                      <td data-label="Type">{globalTypes.find((t) => t.value === global.type)?.label ?? global.type}</td>
                      <td data-label="Value">{summary ? summary : <span className="pg-mut">No value</span>}</td>
                      <td data-label="Languages">{count === 0 ? <span className="pg-mut">None</span> : `${count} of ${langs.length || count}`}</td>
                      <td className="pg-act">
                        <Menu
                          label={`Actions for ${global.label}`}
                          trigger={
                            <IconButton label={`Actions for ${global.label}`}>
                              <MoreHorizontal size={16} aria-hidden />
                            </IconButton>
                          }
                        >
                          <MenuItem icon={<Pencil size={16} className="ui-icon" aria-hidden />} onClick={() => setEditing(global)}>
                            Edit
                          </MenuItem>
                          <MenuItem icon={<Trash2 size={16} className="ui-icon" aria-hidden />} onClick={() => setDeleting(global)}>
                            Delete…
                          </MenuItem>
                        </Menu>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </Table>
          </div>
        )}
        {adding && <GlobalForm languages={langs} onDone={() => setAdding(false)} onSaved={refresh} />}
        {editing && <GlobalForm global={editing} languages={langs} onDone={() => setEditing(null)} onSaved={refresh} />}
        {deleting && <DeleteGlobal global={deleting} onDone={() => setDeleting(null)} onDeleted={refresh} />}
      </Page>
    </SettingsLayout>
  );
}

export function DeleteGlobal({ global, onDone, onDeleted }: { global: Global; onDone: () => void; onDeleted: () => void }) {
  const usage = useQuery(globalUsageQuery(global.id));
  const remove = useMutation({
    mutationFn: () => deleteGlobal(global.id),
    meta: { errorToast: false },
    onSuccess: () => {
      onDeleted();
      showToast(`${global.label} deleted.`);
      onDone();
    },
  });
  const uses = usage.data ?? [];
  // The warning must show before a delete: a lookup that failed or is still
  // refreshing a cached list leaves the delete button inert.
  const checked = usage.isSuccess && !usage.isFetching;
  return (
    <Dialog
      open
      onOpenChange={(open) => !open && !remove.isPending && onDone()}
      size="sm"
      role="alertdialog"
      title={`Delete ${global.label}?`}
      description="Pages that insert it show nothing in its place. This cannot be undone."
      footer={
        <>
          <DialogClose>
            <Button>Cancel</Button>
          </DialogClose>
          <Button variant="danger" busy={remove.isPending || usage.isFetching} disabled={!usage.isSuccess} onClick={() => remove.mutate()}>
            {remove.isPending ? 'Deleting…' : 'Delete global'}
          </Button>
        </>
      }
    >
      {usage.isFetching && <p className="pg-mut">Checking which pages use it…</p>}
      {usage.isError && !usage.isFetching && (
        <div role="alert" className="pg-alert">
          <p>Could not check which pages use it: {errorText(usage.error)}</p>
          <Button onClick={() => void usage.refetch()}>Check again</Button>
        </div>
      )}
      {checked &&
        (uses.length === 0 ? (
          <p>No page inserts this global in its text.</p>
        ) : (
          <div role="alert">
            <p>
              {uses.length === 1 ? 'This page uses it' : `These ${uses.length} pages use it`}
              {uses.length >= 100 ? ' (first 100 shown)' : ''}:
            </p>
            <ul>
              {uses.map((use) => (
                <li key={use.id}>
                  <Link to="/entries/$id" params={{ id: use.id }}>
                    {use.title || 'Untitled'}
                  </Link>{' '}
                  <span className="pg-mut">
                    ({use.lang}, {use.status})
                  </span>
                </li>
              ))}
            </ul>
          </div>
        ))}
      {THEME_KEYS.has(global.key) && <p>The bundled themes also show {global.label.toLowerCase()} in the footer of every page.</p>}
      {remove.isError && (
        <p role="alert" className="pg-alert">
          {errorText(remove.error)}
        </p>
      )}
    </Dialog>
  );
}

const GlobalFormSchema = z.object({
  key: z.string().trim(),
  label: z.string().trim().min(1, 'Enter a label.').max(100, 'Labels are at most 100 characters.'),
  type: z.enum(['text', 'long_text', 'link', 'image', 'links']),
  public: z.boolean(),
  values: z.record(z.string(), z.string()),
});
type GlobalFormValues = z.infer<typeof GlobalFormSchema>;
const globalFields = ['key', 'label', 'type', 'public'] as const;

const VALUE_HELP: Record<GlobalFormValues['type'], string> = {
  text: '',
  long_text: 'Line breaks are kept.',
  link: 'Write the label and the address as: label | https://example.com',
  image: 'Write a /media/ path, then optionally | and the alt text.',
  links: 'One link per line, as: label | https://example.com',
};

function GlobalForm({
  global,
  languages,
  onDone,
  onSaved,
}: {
  global?: Global;
  languages: AdminLanguage[];
  onDone: () => void;
  onSaved: () => void;
}) {
  const {
    register,
    control,
    handleSubmit,
    setError,
    watch,
    formState: { errors, isDirty },
  } = useForm<GlobalFormValues>({
    resolver: zodResolver(GlobalFormSchema),
    defaultValues: {
      key: global?.key ?? '',
      label: global?.label ?? '',
      type: global?.type ?? 'text',
      public: global?.public ?? true,
      values: Object.fromEntries(languages.map((language) => [language.code, global ? valueToText(global.type, global.values[language.code]) : ''])),
    },
  });
  const type = watch('type');
  const [confirmDiscard, setConfirmDiscard] = useState(false);
  const save = useMutation({
    mutationFn: (values: GlobalFormValues) => {
      const input: GlobalInput = {
        label: values.label,
        type: values.type,
        public: values.public,
        // Languages not on the form (inactive ones) keep their stored value.
        values: {
          ...(global?.values ?? {}),
          ...Object.fromEntries(Object.entries(values.values).map(([code, text]) => [code, textToValue(values.type, text)])),
        },
      };
      if (!global) input.key = values.key;
      return global ? updateGlobal(global.id, input) : createGlobal(input);
    },
    meta: { errorToast: false },
    onSuccess: (saved) => {
      onSaved();
      showToast(global ? `${saved.label} saved. Pages show it after the cache clears.` : `${saved.label} added.`);
      onDone();
    },
    onError: (err) => {
      if (!global && err instanceof ApiError && err.status === 409) {
        setError('key', { type: 'server', message: err.message }, { shouldFocus: true });
        return;
      }
      applyServerErrors(err, setError, [...globalFields, ...languages.map((language) => `values.${language.code}` as const)]);
    },
  });
  const unsaved = isDirty || save.isPending;
  const blocker = useBlocker({
    shouldBlockFn: ({ current, next }) => unsaved && next.pathname !== current.pathname,
    enableBeforeUnload: () => unsaved,
    withResolver: true,
  });
  const requestClose = () => (isDirty ? setConfirmDiscard(true) : onDone());
  const formId = global ? `global-form-${global.id}` : 'global-form-new';
  const multiline = type !== 'text' && type !== 'link';

  return (
    <Dialog
      open
      onOpenChange={(open) => !open && requestClose()}
      title={global ? `Edit ${global.label}` : 'Add global'}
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
              {save.isPending ? 'Saving…' : global ? 'Save' : 'Add global'}
            </Button>
          </>
        )
      }
    >
      <form id={formId} className="rd-form" onSubmit={handleSubmit((values) => save.mutate(values))} noValidate>
        <FormAlert errors={errors} />
        <Field label="Label" error={errors.label?.message}>
          <Input autoComplete="off" placeholder="Opening hours" maxLength={100} {...register('label')} />
        </Field>
        {global ? (
          <p className="pg-note">
            Key <span className="pg-mono">{global.key}</span>. Themes read it as <span className="pg-mono">globals.{global.key}</span>; it cannot change.
          </p>
        ) : (
          <Field
            label="Key"
            description="What themes and text blocks use to find it: lower-case letters, digits and _, such as opening_hours. It cannot change later."
            error={errors.key?.message}
          >
            <Input autoComplete="off" placeholder="opening_hours" maxLength={63} {...register('key')} />
          </Field>
        )}
        <Controller
          control={control}
          name="type"
          render={({ field }) => (
            <Select
              label="Type"
              value={field.value}
              options={globalTypes}
              onValueChange={(value) => {
                const next = globalTypes.find((t) => t.value === value);
                if (next) field.onChange(next.value);
              }}
            />
          )}
        />
        <Controller
          control={control}
          name="public"
          render={({ field }) => (
            <div className="ui-field">
              <span className="ui-label">Visibility</span>
              <Switch checked={field.value} onCheckedChange={field.onChange}>
                Show on the public site and in the public API
              </Switch>
            </div>
          )}
        />
        {languages.map((language) => (
          <Field
            key={language.code}
            label={`Value in ${language.name}${language.is_default ? ' (default)' : ''}`}
            description={language.is_default ? VALUE_HELP[type] || undefined : `Leave empty to show the default language's value. ${VALUE_HELP[type]}`.trim()}
            error={errors.values?.[language.code]?.message}
          >
            {multiline ? (
              <Textarea dir={language.direction} rows={type === 'links' ? 4 : 3} {...register(`values.${language.code}`)} />
            ) : (
              <Input dir={language.direction} autoComplete="off" {...register(`values.${language.code}`)} />
            )}
          </Field>
        ))}
      </form>
      <Dialog
        open={blocker.status === 'blocked'}
        onOpenChange={(open) => !open && blocker.reset?.()}
        size="sm"
        title="Leave without saving?"
        description={save.isPending ? 'A save is still running.' : 'This global has changes that are not saved yet.'}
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

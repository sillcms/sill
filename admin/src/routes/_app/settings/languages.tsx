import { zodResolver } from '@hookform/resolvers/zod';
import { noop, useMutation, useQuery, useQueryClient, useSuspenseQuery } from '@tanstack/react-query';
import { createFileRoute, Link, useBlocker } from '@tanstack/react-router';
import { MoreHorizontal, Pencil, Star } from 'lucide-react';
import { useState } from 'react';
import { Controller, useForm } from 'react-hook-form';
import { z } from 'zod';
import { ApiError, errorText, sessionQuery } from '../../../api';
import { can } from '../../../capabilities';
import { applyServerErrors } from '../../../form-errors';
import {
  type AdminLanguage,
  createLanguage,
  type LanguageInput,
  languagesQuery,
  type LanguageUpdate,
  updateLanguage,
} from '../../../languages';
import { shellKeys } from '../../../nav';
import { SettingsLayout } from '../../../settings-layout';
import { showToast } from '../../../toast';
import { Badge } from '../../../ui/Badge';
import { Button, IconButton } from '../../../ui/Button';
import { Radio, RadioGroup, Switch } from '../../../ui/Choice';
import { Field, FormAlert, Input } from '../../../ui/Field';
import { Menu, MenuItem } from '../../../ui/Menu';
import { Dialog, DialogClose } from '../../../ui/Overlay';
import { LoadError, NewAction, Page, PageHeader, SkeletonRows } from '../../../ui/Page';
import { Select } from '../../../ui/Select';
import { Table } from '../../../ui/Table';
import '../../../screens.css';

export const Route = createFileRoute('/_app/settings/languages')({
  loader: ({ context }) => {
    const me = context.queryClient.getQueryData(sessionQuery.queryKey);
    if (me && can(me.role, 'settings:manage')) void context.queryClient.query(languagesQuery).catch(noop);
  },
  component: LanguagesPage,
});

type DefaultMove = { language: AdminLanguage; current: AdminLanguage };

function LanguagesPage() {
  const { data: me } = useSuspenseQuery(sessionQuery);
  const allowed = can(me.role, 'settings:manage');
  const queryClient = useQueryClient();
  const { data, isPending, isError, refetch } = useQuery({ ...languagesQuery, enabled: allowed });
  const [adding, setAdding] = useState(false);
  const [editing, setEditing] = useState<AdminLanguage | null>(null);
  const [defaultMove, setDefaultMove] = useState<DefaultMove | null>(null);

  const refresh = () => {
    void queryClient.invalidateQueries({ queryKey: languagesQuery.queryKey });
    void queryClient.invalidateQueries({ queryKey: shellKeys.site });
  };
  const activeChange = useMutation({
    mutationFn: ({ code, active }: { code: string; active: boolean }) => updateLanguage(code, { active }),
    onSuccess: refresh,
  });
  const makeDefault = useMutation({
    mutationFn: (code: string) => updateLanguage(code, { is_default: true }),
    meta: { errorToast: false },
    onSuccess: (saved) => {
      setDefaultMove(null);
      refresh();
      showToast(`${saved.name} is now the default language.`);
    },
  });

  if (!allowed) {
    return (
      <Page>
        <PageHeader title="Languages" />
        <p className="pg-alert" role="alert">
          Only administrators can manage languages.
        </p>
      </Page>
    );
  }

  const rows = data ?? [];
  const currentDefault = rows.find((l) => l.is_default);
  const askDefault = (language: AdminLanguage) => {
    if (currentDefault) {
      makeDefault.reset();
      setDefaultMove({ language, current: currentDefault });
    }
  };
  const closeDefault = () => {
    setDefaultMove(null);
    makeDefault.reset();
  };

  return (
    <SettingsLayout active="languages">
    <Page>
      <NewAction label="Add language" onClick={() => setAdding(true)} />
      <PageHeader title="Languages" sub="The languages the public site serves, their addresses and the default language." />
      {currentDefault && (
        <div className="st-language-default">
          <Select
            label="Default language"
            description="New entries start in this language. Changing it moves public addresses and asks for confirmation."
            value={currentDefault.code}
            options={rows.filter((language) => language.active).map((language) => ({ value: language.code, label: language.name }))}
            disabled={makeDefault.isPending || activeChange.isPending}
            onValueChange={(code) => {
              const language = rows.find((item) => item.code === code);
              if (language && !language.is_default) askDefault(language);
            }}
          />
        </div>
      )}
      {isError && !data ? (
        <div className="ui-tbl-wrap">
          <LoadError what="languages" onRetry={() => void refetch()} />
        </div>
      ) : (
        <div className="pg-tbl pg-wide pg-stack">
          <Table label="Languages">
            <thead>
              <tr>
                <th scope="col">Language</th>
                <th scope="col">Code</th>
                <th scope="col">URL prefix</th>
                <th scope="col">Direction</th>
                <th scope="col">Active</th>
                <th scope="col" className="pg-act">
                  <span className="ui-sr">Actions</span>
                </th>
              </tr>
            </thead>
            <tbody>
              {isPending && <SkeletonRows cols={6} />}
              {rows.map((language) => (
                <tr key={language.code}>
                  <td>
                    <span className="pg-row">
                      {language.name}
                      {language.is_default && <Badge tone="info">Default</Badge>}
                    </span>
                  </td>
                  <td data-label="Code">
                    <span className="pg-mono">{language.code}</span>
                  </td>
                  <td data-label="URL prefix">
                    {language.is_default ? (
                      <span className="pg-mut">No prefix</span>
                    ) : (
                      <span className="pg-mono">/{language.url_prefix}/</span>
                    )}
                  </td>
                  <td data-label="Direction">{language.direction === 'ltr' ? 'Left to right' : 'Right to left'}</td>
                  <td data-label="Active">
                    <Switch
                      checked={language.active}
                      disabled={language.is_default || activeChange.isPending}
                      onCheckedChange={(active) => activeChange.mutate({ code: language.code, active })}
                    >
                      <span aria-hidden="true">{language.active ? 'Active' : 'Inactive'}</span>
                      <span className="ui-sr">Active for {language.name}</span>
                    </Switch>
                    {language.is_default && <span className="pg-sub">The default language is always active.</span>}
                  </td>
                  <td className="pg-act">
                    <Menu
                      label={`Actions for ${language.name}`}
                      trigger={
                        <IconButton label={`Actions for ${language.name}`}>
                          <MoreHorizontal size={16} aria-hidden />
                        </IconButton>
                      }
                    >
                      <MenuItem icon={<Pencil size={16} className="ui-icon" aria-hidden />} onClick={() => setEditing(language)}>
                        Edit
                      </MenuItem>
                      {!language.is_default && language.active && (
                        <MenuItem icon={<Star size={16} className="ui-icon" aria-hidden />} onClick={() => askDefault(language)}>
                          Make default…
                        </MenuItem>
                      )}
                    </Menu>
                  </td>
                </tr>
              ))}
            </tbody>
          </Table>
        </div>
      )}

      <div className="st-language-default pg-row">
        <span className="pg-note">Entry translations are managed in Translations.</span>
        <Link to="/translations" className="ui-btn ui-btn-sm">Go to Translations</Link>
      </div>

      {adding && <LanguageForm onDone={() => setAdding(false)} onSaved={refresh} />}
      {editing && <LanguageForm language={editing} onDone={() => setEditing(null)} onSaved={refresh} />}
      <Dialog
        open={defaultMove !== null}
        onOpenChange={(open) => !open && !makeDefault.isPending && closeDefault()}
        size="sm"
        role="alertdialog"
        title={defaultMove ? `Make ${defaultMove.language.name} the default?` : 'Make default?'}
        description={
          defaultMove && (
            <>
              Every address moves: {defaultMove.language.name} loses its <code>/{defaultMove.language.url_prefix}/</code>{' '}
              prefix, {defaultMove.current.name} moves under <code>/{defaultMove.current.code.toLowerCase()}/</code>, and the
              old addresses redirect to the new ones.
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
              disabled={makeDefault.isPending}
              onClick={() => defaultMove && makeDefault.mutate(defaultMove.language.code)}
            >
              {makeDefault.isPending ? 'Changing…' : 'Make default'}
            </Button>
          </>
        }
      >
        {makeDefault.isError && (
          <p role="alert" className="pg-alert">
            {errorText(makeDefault.error)}
          </p>
        )}
      </Dialog>
    </Page>
    </SettingsLayout>
  );
}

const LanguageFormSchema = z.object({
  code: z.string().trim().min(1, 'Enter a language code.'),
  name: z.string().trim().min(1, 'Enter a name.').max(100, 'Names are at most 100 characters.'),
  url_prefix: z.string().trim(),
  direction: z.enum(['ltr', 'rtl']),
  active: z.boolean(),
});
type LanguageFormValues = z.infer<typeof LanguageFormSchema>;
const languageFields = ['code', 'name', 'url_prefix', 'direction', 'active'] as const;

function languageInput(values: LanguageFormValues): LanguageInput {
  const input: LanguageInput = {
    code: values.code,
    name: values.name,
    direction: values.direction,
    active: values.active,
  };
  if (values.url_prefix) input.url_prefix = values.url_prefix;
  return input;
}

function languageUpdate(language: AdminLanguage, values: LanguageFormValues): LanguageUpdate {
  const input: LanguageUpdate = { name: values.name, direction: values.direction };
  if (!language.is_default) input.url_prefix = values.url_prefix;
  return input;
}

function LanguageForm({
  language,
  onDone,
  onSaved,
}: {
  language?: AdminLanguage;
  onDone: () => void;
  onSaved: () => void;
}) {
  const {
    register,
    control,
    handleSubmit,
    setError,
    formState: { errors, isDirty },
  } = useForm<LanguageFormValues>({
    resolver: zodResolver(LanguageFormSchema),
    defaultValues: {
      code: language?.code ?? '',
      name: language?.name ?? '',
      url_prefix: language?.url_prefix ?? '',
      direction: language?.direction ?? 'ltr',
      active: language?.active ?? true,
    },
  });
  const [confirmDiscard, setConfirmDiscard] = useState(false);
  const save = useMutation({
    mutationFn: (values: LanguageFormValues) =>
      language ? updateLanguage(language.code, languageUpdate(language, values)) : createLanguage(languageInput(values)),
    meta: { errorToast: false },
    onSuccess: (saved) => {
      onSaved();
      showToast(language ? 'Language saved.' : `${saved.name} added.`);
      onDone();
    },
    onError: (err) => {
      if (!language && err instanceof ApiError && err.status === 409) {
        setError('code', { type: 'server', message: err.message }, { shouldFocus: true });
        return;
      }
      applyServerErrors(err, setError, languageFields);
    },
  });
  const unsaved = isDirty || save.isPending;
  const blocker = useBlocker({
    shouldBlockFn: ({ current, next }) => unsaved && next.pathname !== current.pathname,
    enableBeforeUnload: () => unsaved,
    withResolver: true,
  });
  const requestClose = () => (isDirty ? setConfirmDiscard(true) : onDone());
  const formId = language ? `language-form-${language.code}` : 'language-form-new';

  return (
    <Dialog
      open
      onOpenChange={(open) => !open && requestClose()}
      title={language ? `Edit ${language.name}` : 'Add language'}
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
            <Button type="submit" form={formId} variant="primary" disabled={save.isPending}>
              {save.isPending ? 'Saving…' : language ? 'Save' : 'Add language'}
            </Button>
          </>
        )
      }
    >
      <form id={formId} className="rd-form" onSubmit={handleSubmit((values) => save.mutate(values))} noValidate>
        <FormAlert errors={errors} />
        {!language && (
          <Field label="Code" description="A language tag, such as fr or pt-BR." error={errors.code?.message}>
            <Input autoComplete="off" placeholder="fr" {...register('code')} />
          </Field>
        )}
        <Field label="Name" error={errors.name?.message}>
          <Input autoComplete="off" placeholder="Français" maxLength={100} {...register('name')} />
        </Field>
        {!language?.is_default && (
          <Field
            label="URL prefix"
            description={language ? 'A lower-case language tag, such as pt-br.' : 'Optional. Leave empty to use the lower-case code.'}
            error={errors.url_prefix?.message}
          >
            <Input autoComplete="off" placeholder="fr" {...register('url_prefix')} />
          </Field>
        )}
        <Controller
          control={control}
          name="direction"
          render={({ field }) => (
            <div className="ui-field">
              <span className="ui-label">Direction</span>
              <RadioGroup label="Direction" value={field.value} onValueChange={field.onChange}>
                <Radio value="ltr">Left to right</Radio>
                <Radio value="rtl">Right to left</Radio>
              </RadioGroup>
              {errors.direction?.message && (
                <p className="ui-error" role="alert">
                  {errors.direction.message}
                </p>
              )}
            </div>
          )}
        />
        {!language && (
          <Controller
            control={control}
            name="active"
            render={({ field }) => (
              <div className="ui-field">
                <span className="ui-label">Start active</span>
                <Switch checked={field.value} onCheckedChange={field.onChange}>
                  Active
                </Switch>
                {errors.active?.message && (
                  <p className="ui-error" role="alert">
                    {errors.active.message}
                  </p>
                )}
              </div>
            )}
          />
        )}
      </form>
      <Dialog
        open={blocker.status === 'blocked'}
        onOpenChange={(open) => !open && blocker.reset?.()}
        size="sm"
        title="Leave without saving?"
        description={save.isPending ? 'A save is still running.' : 'This language has changes that are not saved yet.'}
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

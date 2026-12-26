import { zodResolver } from '@hookform/resolvers/zod';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { useBlocker } from '@tanstack/react-router';
import { Save } from 'lucide-react';
import { useEffect, useId, useMemo, useState } from 'react';
import { type Control, Controller, useForm } from 'react-hook-form';
import { errorText } from './api';
import { MediaPicker } from './editor/MediaPicker';
import { sectionStylesQuery } from './editor/section-styles';
import { applyServerErrors } from './form-errors';
import { mediaDetailQuery } from './media';
import { settingsChanged, settingsQuery, type SiteSettings } from './settings';
import { ThemePreview } from './theme-preview';
import { optionErrors, saveTheme, SERVER_CHOICE, siteTheme, type Theme, themeFormSchema, type ThemeFormValues, themeFormValues, type ThemeOption } from './themes';
import { showToast } from './toast';
import { Badge } from './ui/Badge';
import { Button } from './ui/Button';
import { RadioCard, RadioGroup } from './ui/Choice';
import { Field, FormAlert, Input, Textarea } from './ui/Field';
import { Dialog } from './ui/Overlay';
import { Card } from './ui/Page';
import './theme-form.css';

export function ThemeForm({ settings, themes }: { settings: SiteSettings; themes: readonly Theme[] }) {
  const queryClient = useQueryClient();
  // The settings this form last read or saved. A save builds from these, so a reload after a 409 feeds the next save.
  const [base, setBase] = useState(settings);
  const [conflict, setConflict] = useState(false);
  const [reloading, setReloading] = useState(false);
  // What the server said about the options in the last preview.
  const [refusals, setRefusals] = useState<Record<string, string>>({});
  // Only the renderer knows its SITE_THEME, and it tells it with the section styles.
  const serverTheme = useQuery(sectionStylesQuery).data?.server_theme;
  const schema = useMemo(() => themeFormSchema(themes), [themes]);
  const {
    control,
    getValues,
    handleSubmit,
    reset,
    setError,
    setValue,
    trigger,
    watch,
    formState: { errors, isDirty },
  } = useForm<ThemeFormValues>({
    resolver: zodResolver(schema),
    defaultValues: themeFormValues(themes, settings.theme),
    mode: 'onBlur',
  });
  const values = watch();
  // A theme can come back with a value that a save left out. The form skips fields that are not
  // mounted yet, so this waits until they are.
  useEffect(() => void trigger(), [values.key, trigger]);
  const { theme, missing } = siteTheme(themes, values.key, serverTheme);
  const inUse = siteTheme(themes, base.theme.key ?? SERVER_CHOICE, serverTheme).theme;
  const serverName = themes.find((item) => item.key === serverTheme)?.name;
  // Options belong to a choice made here; SITE_THEME alone gives a theme's own look.
  const options = values.key === SERVER_CHOICE || !theme ? [] : theme.options;
  const valid = schema.safeParse(values).success;

  const save = useMutation({
    mutationFn: (next: ThemeFormValues) => saveTheme(base, themes, next),
    meta: { errorToast: false },
    onSuccess: ({ saved, leftOut }, sent) => {
      queryClient.setQueryData(settingsQuery.queryKey, saved);
      void queryClient.invalidateQueries({ queryKey: sectionStylesQuery.queryKey });
      setBase(saved);
      setConflict(false);
      const typed = getValues();
      reset(themeFormValues(themes, saved.theme));
      // What was typed while the save ran, or was left out of it, is not saved yet.
      for (const theme of themes) {
        for (const { key } of theme.options) {
          const value = typed.options[theme.key]?.[key] ?? '';
          if (leftOut.includes(theme) || value !== sent.options[theme.key]?.[key]) setValue(`options.${theme.key}.${key}`, value, { shouldDirty: true });
        }
      }
      showToast(saved.effective_render_mode === 'static' ? 'Theme saved. The site is rebuilding with it.' : 'Theme saved. Your site shows it in a few seconds.');
    },
    onError: (err, sent) => {
      if (settingsChanged(err)) {
        setConflict(true);
        return;
      }
      setConflict(false);
      const refused = theme ? Object.entries(optionErrors(err, theme.key)) : [];
      if (!theme || refused.length === 0) {
        applyServerErrors(err, setError, []);
        return;
      }
      // The reason is about the value that was sent, not about one typed since.
      const typed = getValues(`options.${theme.key}`);
      const still = refused.filter(([key]) => typed?.[key] === sent.options[theme.key]?.[key]);
      still.forEach(([key, message], index) => setError(`options.${theme.key}.${key}`, { type: 'server', message }, { shouldFocus: index === 0 }));
    },
  });

  const unsaved = isDirty || save.isPending;
  const stored = themeFormValues(themes, base.theme).options;
  const leftOut = save.data?.leftOut
    .filter(({ key, options }) => options.some((option) => values.options[key]?.[option.key] !== stored[key]?.[option.key]))
    .map(({ name }) => name)
    .join(' and ');
  const blocker = useBlocker({
    shouldBlockFn: ({ current, next }) => unsaved && next.pathname !== current.pathname,
    enableBeforeUnload: () => unsaved,
    withResolver: true,
  });

  async function reloadSettings() {
    setReloading(true);
    try {
      const fresh = await queryClient.query({ ...settingsQuery, staleTime: 0 });
      setBase(fresh);
      setConflict(false);
      reset(themeFormValues(themes, fresh.theme));
    } catch (err) {
      setError('root.server', { message: errorText(err) });
    } finally {
      setReloading(false);
    }
  }

  return (
    <form className="th-form" aria-label="Theme" noValidate onSubmit={handleSubmit((next) => save.mutate(next))}>
      <FormAlert errors={errors} />
      {conflict && (
        <div className="pg-alert" role="alert">
          <p>These settings changed since you opened them. Your edits are still here; reload the settings to see the latest values.</p>
          <div className="pg-row">
            <Button size="sm" busy={reloading} onClick={() => void reloadSettings()}>
              {reloading ? 'Reloading…' : 'Reload settings'}
            </Button>
          </div>
        </div>
      )}
      {missing && (
        <p className="pg-alert" role="alert">
          The chosen theme “{values.key}” is not in this version of the site, so visitors see {theme?.name ?? 'the starter theme'}. Choose one of the themes below.
        </p>
      )}
      <Card title="Theme" description="Themes come with your site's code. Switching keeps each theme's options.">
        <Controller
          control={control}
          name="key"
          render={({ field }) => (
            <RadioGroup
              label="Theme"
              className="th-cards"
              value={field.value}
              onValueChange={(key) => {
                field.onChange(key);
                // The refusals are about the options that were on screen until now.
                setRefusals({});
              }}
              disabled={save.isPending}
            >
              {themes.map((item) => (
                <RadioCard
                  key={item.key}
                  value={item.key}
                  title={
                    <>
                      {item.name} {item === inUse && <Badge tone="ok">In use</Badge>}
                    </>
                  }
                  description={item.description}
                />
              ))}
              <RadioCard
                value={SERVER_CHOICE}
                title="Set on the server"
                description={`The SITE_THEME setting of the server decides${serverName ? `: ${serverName}` : ''}.`}
              />
            </RadioGroup>
          )}
        />
      </Card>
      <div className="th-work">
        <Card title={options.length > 0 && theme ? `${theme.name} options` : 'Options'}>
          {theme && options.map((option) => (
            <OptionField
              key={`${theme.key}.${option.key}`}
              control={control}
              theme={theme.key}
              option={option}
              refusal={refusals[option.key]}
            />
          ))}
          {options.length === 0 && (
            <p className="pg-note">
              {values.key === SERVER_CHOICE
                ? "No theme is chosen here, so the server's SITE_THEME setting decides. Choose a theme to set its options."
                : 'This theme has no options.'}
            </p>
          )}
        </Card>
        <ThemePreview
          theme={theme}
          input={theme && valid ? { key: theme.key, options: values.key === SERVER_CHOICE ? {} : (values.options[theme.key] ?? {}) } : null}
          isStatic={base.effective_render_mode === 'static'}
          onRefusals={setRefusals}
        />
      </div>
      <div className="pg-row th-save">
        <Button type="submit" variant="primary" busy={save.isPending} disabled={!isDirty}>
          <Save size={16} aria-hidden />
          <span>{save.isPending ? 'Saving…' : 'Save theme'}</span>
        </Button>
        <span aria-live="polite" className="pg-note">
          {save.isPending ? 'Saving…' : isDirty ? 'Unsaved changes. Visitors still see the saved theme.' : ''}
          {!save.isPending && isDirty && leftOut && ` The new options of ${leftOut} were not saved, because one of them was not valid.`}
        </span>
      </div>
      <Dialog
        open={blocker.status === 'blocked'}
        onOpenChange={(open) => !open && blocker.reset?.()}
        size="sm"
        title="Leave without saving?"
        description={save.isPending ? 'A save is still running.' : 'Your theme changes are not saved yet.'}
        footer={
          <>
            <Button onClick={() => blocker.proceed?.()}>Leave</Button>
            <Button variant="primary" onClick={() => blocker.reset?.()}>
              Stay
            </Button>
          </>
        }
      />
    </form>
  );
}

function OptionField({ control, theme, option, refusal }: { control: Control<ThemeFormValues>; theme: string; option: ThemeOption; refusal: string | undefined }) {
  return (
    <Controller
      control={control}
      name={`options.${theme}.${option.key}`}
      render={({ field, fieldState }) => {
        const error = fieldState.error?.message ?? refusal;
        if (option.type === 'image') return <ImageOption option={option} value={field.value} onChange={field.onChange} error={error} />;
        if (option.type === 'text') {
          return (
            <Field label={option.label} description={option.description} error={error} count={{ length: [...field.value.trim()].length, max: option.max_length ?? 0 }}>
              <Textarea dir="auto" rows={4} autoComplete="off" {...field} />
            </Field>
          );
        }
        const color = /^#[0-9a-f]{6}$/i.test(field.value.trim()) ? field.value.trim() : option.default;
        return (
          <Field label={option.label} description={option.description} error={error}>
            <div className="pg-row th-color">
              <input type="color" className="th-swatch" aria-label={`Pick the ${option.label.toLowerCase()}`} value={color} onChange={field.onChange} />
              <Input autoComplete="off" autoCapitalize="none" spellCheck={false} placeholder={option.default} maxLength={7} {...field} />
              {field.value !== '' && (
                <Button size="sm" variant="ghost" onClick={() => field.onChange('')}>
                  Use the theme's own colour
                </Button>
              )}
            </div>
          </Field>
        );
      }}
    />
  );
}

function ImageOption({ option, value, onChange, error }: { option: ThemeOption; value: string; onChange: (value: string) => void; error: string | undefined }) {
  const [picking, setPicking] = useState(false);
  const labelId = useId();
  const media = useQuery({ ...mediaDetailQuery(value), enabled: value !== '' });
  const name = option.label.toLowerCase();
  return (
    <div className="ui-field" role="group" aria-labelledby={labelId}>
      <span id={labelId} className="ui-label">
        {option.label}
      </span>
      {value !== '' && media.data && <img className="th-image" src={media.data.url} alt="" />}
      <div className="pg-row">
        <span className="pg-note">{value === '' ? `No ${name} chosen.` : (media.data?.filename ?? (media.isPending ? 'Loading…' : 'This file is no longer in the media library.'))}</span>
        <Button size="sm" onClick={() => setPicking(true)}>
          {value ? 'Change…' : 'Choose…'}
        </Button>
        {value !== '' && (
          <Button size="sm" variant="ghost" onClick={() => onChange('')}>
            Remove
          </Button>
        )}
      </div>
      {error ? (
        <p className="ui-error" role="alert">
          {error}
        </p>
      ) : (
        <p className="ui-help">{option.description}</p>
      )}
      <MediaPicker open={picking} onOpenChange={setPicking} title={`Choose the ${name}`} onPick={(file) => onChange(file.id)} />
    </div>
  );
}

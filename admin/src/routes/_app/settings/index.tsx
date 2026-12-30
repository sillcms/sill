import { zodResolver } from '@hookform/resolvers/zod';
import { type QueryClient, useMutation, useQuery, useQueryClient, useSuspenseQuery } from '@tanstack/react-query';
import { createFileRoute, Link, useBlocker } from '@tanstack/react-router';
import { Save } from 'lucide-react';
import { useId, useState } from 'react';
import { Controller, useForm, useWatch } from 'react-hook-form';
import { errorText, sessionQuery } from '../../../api';
import { can } from '../../../capabilities';
import { contentModelQuery } from '../../../content-model';
import { MediaPicker } from '../../../editor/MediaPicker';
import { entryListQuery, entryQuery } from '../../../entries';
import { applyServerErrors } from '../../../form-errors';
import { mediaDetailQuery } from '../../../media';
import { type AdminSite, siteQuery } from '../../../nav';
import {
  cacheKinds,
  lifetimeHelp,
  saveSettings,
  settingsChanged,
  settingsSavedMessage,
  SettingsFormSchema,
  type SettingsFormValues,
  settingsFormValues,
  settingsInput,
  publicCommentsQuery,
  settingsQuery,
  settingsServerFields,
  type SiteSettings,
  WRITING_BRIEF_MAX,
} from '../../../settings';
import { SettingsLayout } from '../../../settings-layout';
import { type SettingsSection, settingSection, settingsSections } from '../../../settings-sections';
import { PageAction } from '../../../shell/Shell';
import { showToast } from '../../../toast';
import { Button } from '../../../ui/Button';
import { Checkbox, Radio, RadioGroup, Switch } from '../../../ui/Choice';
import { Field, FormAlert, Input, Textarea } from '../../../ui/Field';
import { Dialog, DialogClose } from '../../../ui/Overlay';
import { Card, Page, PageHeader } from '../../../ui/Page';
import '../../../screens.css';

export function settingsLoader({ context }: { context: { queryClient: QueryClient } }) {
  const me = context.queryClient.getQueryData(sessionQuery.queryKey);
  if (!me || !can(me, 'settings:manage')) return undefined;
  return Promise.all([
    context.queryClient.query({ ...settingsQuery, staleTime: 0 }),
    context.queryClient.query({ ...siteQuery, staleTime: 0 }),
  ]);
}

export const Route = createFileRoute('/_app/settings/')({
  loader: settingsLoader,
  component: SettingsPage,
});

export function SettingsPage({ section = 'general' }: { section?: SettingsSection }) {
  const { data: me } = useSuspenseQuery(sessionQuery);
  const allowed = can(me, 'settings:manage');
  if (!allowed) {
    return (
      <Page>
        <PageHeader title="Settings" />
        <p className="pg-alert" role="alert">
          Only administrators can manage settings.
        </p>
      </Page>
    );
  }

  return <SettingsData section={section} />;
}

function SettingsData({ section }: { section: SettingsSection }) {
  const { data: settings } = useSuspenseQuery(settingsQuery);
  const { data: site } = useSuspenseQuery(siteQuery);
  const info = settingsSections.find((item) => item.id === section) ?? settingsSections[0];
  return (
    <SettingsLayout active={section}>
      <Page>
        <PageHeader title={info.label} sub={info.description} />
        <SettingsForm key={section} section={section} settings={settings} siteLanguages={site.languages} />
      </Page>
    </SettingsLayout>
  );
}

function SettingsForm({ section, settings, siteLanguages }: { section: SettingsSection; settings: SiteSettings; siteLanguages: AdminSite['languages'] }) {
  const queryClient = useQueryClient();
  const formId = useId();
  const activeCodes = siteLanguages.map((l) => l.code);
  const codes = [...new Set([...activeCodes, ...Object.keys(settings.languages)])];
  // Inactive languages stay in defaultValues but are not rendered; react-hook-form
  // still submits those values, so the replace does not erase them.
  const shownCodes = activeCodes.length > 0 ? activeCodes : codes;
  const [readUpdatedAt, setReadUpdatedAt] = useState(settings.updated_at);
  const [conflict, setConflict] = useState(false);
  const [reloading, setReloading] = useState(false);
  const {
    register,
    control,
    handleSubmit,
    reset,
    setError,
    formState: { errors, isDirty },
  } = useForm<SettingsFormValues>({
    resolver: zodResolver(SettingsFormSchema),
    defaultValues: settingsFormValues(settings, codes),
  });
  const brief = useWatch({ control, name: 'writing_brief' });
  const lifetimes = useWatch({ control, name: 'cache_lifetime_seconds' });
  const commentTypesId = useId();
  const model = useQuery(contentModelQuery);
  const commentTypes = (model.data?.types ?? []).filter((type) => type.url_pattern !== '');

  const save = useMutation({
    mutationFn: (values: SettingsFormValues) => saveSettings(settingsInput(values, readUpdatedAt)),
    meta: { errorToast: false },
    onSuccess: ({ data: saved, home_redirects }) => {
      queryClient.setQueryData(settingsQuery.queryKey, saved);
      void queryClient.invalidateQueries({ queryKey: siteQuery.queryKey });
      void queryClient.invalidateQueries({ queryKey: publicCommentsQuery.queryKey });
      setReadUpdatedAt(saved.updated_at);
      setConflict(false);
      reset(settingsFormValues(saved, codes));
      showToast(settingsSavedMessage(section === 'general' ? home_redirects : []));
    },
    onError: (err) => {
      if (settingsChanged(err)) {
        setConflict(true);
        return;
      }
      setConflict(false);
      applyServerErrors(err, setError, settingsServerFields(codes).filter((field) => settingSection(field) === section));
    },
  });

  const unsaved = isDirty || save.isPending;
  const blocker = useBlocker({
    shouldBlockFn: ({ current, next }) => unsaved && next.pathname !== current.pathname,
    enableBeforeUnload: () => unsaved,
    withResolver: true,
  });

  async function reloadSettings() {
    setReloading(true);
    try {
      const fresh = await queryClient.query({ ...settingsQuery, staleTime: 0 });
      setReadUpdatedAt(fresh.updated_at);
      setConflict(false);
      reset(settingsFormValues(fresh, codes));
    } catch (err) {
      setError('root.server', { message: errorText(err) });
    } finally {
      setReloading(false);
    }
  }

  const languageName = (code: string) => siteLanguages.find((l) => l.code === code)?.name ?? code;
  const defaultLanguage = siteLanguages.find((l) => l.code === settings.default_language);
  const seoKinds = [
    ['category', 'Categories'],
    ['tag', 'Tags'],
    ['post', 'Posts'],
    ['page', 'Pages'],
  ] as const;

  return (
    <form id={formId} className="pg st-form" aria-label="Site settings" noValidate onSubmit={handleSubmit((values) => save.mutate(values))}>
      <PageAction>
        <Button type="submit" form={formId} variant="primary" className="st-save" aria-label="Save changes" busy={save.isPending} disabled={!isDirty}>
          <Save size={16} aria-hidden /><span>{save.isPending ? 'Saving…' : 'Save changes'}</span>
        </Button>
      </PageAction>
      <FormAlert errors={errors} />
        {conflict && (
          <div className="pg-alert" role="alert">
            <p>
              These settings changed since you opened them. Your edits are still here; reload the settings to see the latest
              values.
            </p>
            <div className="pg-row">
              <Button size="sm" busy={reloading} onClick={() => void reloadSettings()}>
                {reloading ? 'Reloading…' : 'Reload settings'}
              </Button>
            </div>
          </div>
        )}
      {section === 'general' && <>
      <Card title="Site" description="How the site identifies itself and where it lives.">
        <Field
          label="Site address"
          description="Stored for reference only. Links, canonicals, sign-in and cookies keep using the server's SITE_URL."
          error={errors.site_url?.message}
        >
          <Input
            type="url"
            inputMode="url"
            autoComplete="off"
            autoCapitalize="none"
            spellCheck={false}
            maxLength={2048}
            placeholder="https://example.com"
            {...register('site_url')}
          />
        </Field>
        <Field
          label="Time zone"
          description="An IANA time zone name such as Europe/Berlin. The admin shows and schedules times in it."
          error={errors.timezone?.message}
        >
          <Input autoComplete="off" autoCapitalize="none" spellCheck={false} maxLength={64} {...register('timezone')} />
        </Field>
        <dl className="pg-dl">
          <div className="pg-dl-row">
            <dt>Default language</dt>
            <dd>
              {defaultLanguage ? `${defaultLanguage.name} (${settings.default_language})` : settings.default_language} ·{' '}
              <Link to="/settings/languages">Manage languages</Link>
            </dd>
          </div>
        </dl>
      </Card>

      {shownCodes.map((code) => (
        <Card
          key={code}
          title={`${languageName(code)} (${code})`}
          description={code === settings.default_language ? 'The default language.' : undefined}
        >
          <Field label="Site name" error={errors.languages?.[code]?.site_name?.message}>
            <Input lang={code} dir="auto" autoComplete="off" maxLength={200} {...register(`languages.${code}.site_name`)} />
          </Field>
          <Field label="Tagline" error={errors.languages?.[code]?.tagline?.message}>
            <Input lang={code} dir="auto" autoComplete="off" maxLength={300} {...register(`languages.${code}.tagline`)} />
          </Field>
          <Controller
            control={control}
            name={`languages.${code}.home_entry_id`}
            render={({ field }) => (
              <HomeEntryPicker
                lang={code}
                value={field.value}
                onChange={field.onChange}
                error={errors.languages?.[code]?.home_entry_id?.message}
              />
            )}
          />
        </Card>
      ))}

      <Card title="Take the site offline">
        <Controller
          control={control}
          name="maintenance_mode"
          render={({ field }) => (
            <div className="ui-field">
              <Switch checked={field.value} onCheckedChange={field.onChange}>
                Maintenance mode
              </Switch>
              <p className="pg-note">When on, the public site answers page requests with 503.</p>
            </div>
          )}
        />
      </Card>
      </>}

      {section === 'seo' && <>
      <Card title="Default descriptions" description="Used when an entry has no description of its own.">
        {shownCodes.map((code) => (
          <Field key={code} label={`${languageName(code)} (${code})`} error={errors.languages?.[code]?.description?.message}>
            <Textarea lang={code} dir="auto" autoComplete="off" rows={3} maxLength={300} {...register(`languages.${code}.description`)} />
          </Field>
        ))}
      </Card>
      <Card title="Search engines" description="Verification tags, the default share image, the site icon and robots.txt.">
        <Controller
          control={control}
          name="default_share_image_id"
          render={({ field }) => (
            <ShareImageField value={field.value} onChange={field.onChange} error={errors.default_share_image_id?.message} />
          )}
        />
        <Controller
          control={control}
          name="site_icon_id"
          render={({ field }) => (
            <MediaSettingField
              label="Site icon"
              empty="No site icon."
              help="Shown by browsers beside the site's name and used at /favicon.ico. Choose a square PNG of at least 512 pixels."
              pickerTitle="Choose the site icon"
              accept={['image/png']}
              value={field.value}
              onChange={field.onChange}
              error={errors.site_icon_id?.message}
            />
          )}
        />
        <div className="pg-grid">
          <Field label="Google verification" error={errors.google_site_verification?.message}>
            <Input autoComplete="off" autoCapitalize="none" spellCheck={false} {...register('google_site_verification')} />
          </Field>
          <Field label="Bing verification" error={errors.bing_site_verification?.message}>
            <Input autoComplete="off" autoCapitalize="none" spellCheck={false} {...register('bing_site_verification')} />
          </Field>
        </div>
        <Field
          label="robots.txt"
          description="Served verbatim. Leave empty to use the generated robots.txt."
          error={errors.robots_txt?.message}
        >
          <Textarea rows={6} autoComplete="off" autoCapitalize="none" spellCheck={false} maxLength={10000} {...register('robots_txt')} />
        </Field>
      </Card>

      <Card
        title="SEO templates"
        description="The variables are %title%, %description% and %site%. Entry and term text overrides these templates."
      >
        <div className="pg-grid">
          <Field
            label="Archive title template"
            description="Applies to category and tag archives."
            error={errors.seo_templates?.title?.message}
          >
            <Input autoComplete="off" maxLength={500} {...register('seo_templates.title')} />
          </Field>
          <Field
            label="Archive description template"
            description="Applies to category and tag archives."
            error={errors.seo_templates?.description?.message}
          >
            <Input autoComplete="off" maxLength={500} {...register('seo_templates.description')} />
          </Field>
        </div>
        {seoKinds.map(([kind, label]) => (
          <section key={kind} className="st-group" aria-labelledby={`seo-${kind}-title`}>
            <h3 id={`seo-${kind}-title`} className="st-h3">
              {label}
            </h3>
            <div className="pg-grid">
              <Field label="Title template" error={errors.seo_templates?.[kind]?.title?.message}>
                <Input autoComplete="off" maxLength={500} {...register(`seo_templates.${kind}.title`)} />
              </Field>
              <Field label="Description template" error={errors.seo_templates?.[kind]?.description?.message}>
                <Input autoComplete="off" maxLength={500} {...register(`seo_templates.${kind}.description`)} />
              </Field>
            </div>
            <Controller
              control={control}
              name={`seo_templates.${kind}.noindex`}
              render={({ field }) => (
                <Switch checked={field.value} onCheckedChange={field.onChange}>
                  Mark {label.toLowerCase()} noindex
                </Switch>
              )}
            />
          </section>
        ))}
      </Card>

      </>}

      {section === 'editorial' && <>
        <Card title="Writing brief" description="Voice, audience and words to use or avoid. It shows, folded, above every entry a person can edit, and never on the site.">
          <Field
            label="Brief"
            description="Leave it empty to show nothing."
            error={errors.writing_brief?.message}
            count={{ length: [...brief.trim()].length, max: WRITING_BRIEF_MAX }}
          >
            <Textarea dir="auto" autoComplete="off" rows={8} {...register('writing_brief')} />
          </Field>
        </Card>
        <Card title="Review before publishing" description="Turning approval on does not change entries that are already live.">
          <Controller
            control={control}
            name="require_approval"
            render={({ field }) => (
              <div className="ui-field">
                <Switch checked={field.value} onCheckedChange={field.onChange}>
                  Require approval before publishing
                </Switch>
                <p className="pg-note">When on, no entry or working draft goes live without an approved review.</p>
              </div>
            )}
          />
        </Card>
        <Card title="Comments" description="Choose the content types visitors may comment on, and the words that send a comment to spam.">
          <Controller
            control={control}
            name="comments.enabled"
            render={({ field }) => (
              <div className="ui-field">
                <Switch checked={field.value} onCheckedChange={field.onChange}>
                  Allow visitor comments
                </Switch>
                <p className="pg-note">Approved comments show on the site. Visitors write them in a form linked below each open entry; every comment waits for a moderator.</p>
              </div>
            )}
          />
          <Controller
            control={control}
            name="comments.types"
            render={({ field }) => (
              <div className="ui-field" role="group" aria-labelledby={commentTypesId}>
                <span className="ui-label" id={commentTypesId}>Content types</span>
                {model.isPending ? (
                  <p className="pg-note">Loading content types…</p>
                ) : commentTypes.length === 0 ? (
                  <p className="pg-note">No content type has public pages.</p>
                ) : (
                  <div className="ui-radio-group">
                    {commentTypes.map((type) => (
                      <Checkbox
                        key={type.key}
                        checked={field.value.includes(type.key)}
                        onCheckedChange={(checked) =>
                          field.onChange(checked ? [...field.value, type.key] : field.value.filter((key) => key !== type.key))
                        }
                      >
                        {type.label}
                      </Checkbox>
                    ))}
                  </div>
                )}
              </div>
            )}
          />
          <Field
            label="Blocked words"
            description="One per line. A comment that contains one goes to spam."
            error={errors.comments?.blocked_words?.message}
          >
            <Textarea rows={5} autoComplete="off" autoCapitalize="none" spellCheck={false} {...register('comments.blocked_words')} />
          </Field>
        </Card>
      </>}

      {section === 'publishing' && <Card title="Scheduling and rendering">
        <Controller
          control={control}
          name="scheduled_publishing"
          render={({ field }) => (
            <div className="ui-field">
              <Switch checked={field.value} onCheckedChange={field.onChange}>
                Scheduled publishing
              </Switch>
              <p className="pg-note">When off, due scheduled entries and scheduled changes wait.</p>
            </div>
          )}
        />
        <Controller
          control={control}
          name="render_mode"
          render={({ field }) => (
            <div className="ui-field">
              <span className="ui-label">Render mode</span>
              <RadioGroup label="Render mode" value={field.value} onValueChange={field.onChange}>
                <Radio value="follow">Follow the server environment</Radio>
                <Radio value="live">Live</Radio>
                <Radio value="static">Static</Radio>
              </RadioGroup>
              <p className="pg-note">Currently effective: {settings.effective_render_mode}.</p>
              {errors.render_mode?.message && (
                <p className="ui-error" role="alert">
                  {errors.render_mode.message}
                </p>
              )}
            </div>
          )}
        />
        <div className="pg-grid">
          <Controller
            control={control}
            name="language_fallback.post"
            render={({ field }) => (
              <div className="ui-field">
                <span className="ui-label">Post language fallback</span>
                <RadioGroup label="Post language fallback" value={field.value} onValueChange={field.onChange}>
                  <Radio value="hide">Hide untranslated posts</Radio>
                  <Radio value="default">Show the default language</Radio>
                </RadioGroup>
                {errors.language_fallback?.post?.message && (
                  <p className="ui-error" role="alert">
                    {errors.language_fallback.post.message}
                  </p>
                )}
              </div>
            )}
          />
          <Controller
            control={control}
            name="language_fallback.page"
            render={({ field }) => (
              <div className="ui-field">
                <span className="ui-label">Page language fallback</span>
                <RadioGroup label="Page language fallback" value={field.value} onValueChange={field.onChange}>
                  <Radio value="hide">Hide untranslated pages</Radio>
                  <Radio value="default">Show the default language</Radio>
                </RadioGroup>
                {errors.language_fallback?.page?.message && (
                  <p className="ui-error" role="alert">
                    {errors.language_fallback.page.message}
                  </p>
                )}
              </div>
            )}
          />
        </div>
      </Card>}

      {section === 'cache' && <Card
        title="Lifetime in seconds"
        description="Publishing drops the copies it changes right away, whatever the lifetime. Use 0 to 86400 (one day), or leave a field empty for its default."
      >
        {settings.effective_render_mode === 'static' && (
          <p className="pg-note">The site is served from a static build, so only the lifetimes of the public API, search in it, redirects and a robots.txt of your own apply.</p>
        )}
        <div className="pg-grid">
          {cacheKinds.map(({ kind, label, help }) => (
            <Field
              key={kind}
              label={label}
              description={lifetimeHelp(help, lifetimes[kind], settings.cache_lifetime_default_seconds[kind])}
              error={errors.cache_lifetime_seconds?.[kind]?.message}
            >
              <Input
                inputMode="numeric"
                autoComplete="off"
                placeholder={`Default: ${settings.cache_lifetime_default_seconds[kind] ?? ''}`}
                {...register(`cache_lifetime_seconds.${kind}`)}
              />
            </Field>
          ))}
        </div>
        <p className="pg-note">
          A CDN in front of the site gets these lifetimes only while Sill purges it by tag. Any other CDN is told to keep a
          page for 1 minute, or for PAGE_CACHE_TTL when that is longer, because it would go on showing the old page after a
          change. See CDN purging under <Link to="/publishing">Publishing</Link>.
        </p>
      </Card>}

      <div className="pg-row pg-end">
        <span aria-live="polite" className="pg-note">
          {save.isPending ? 'Saving…' : isDirty ? 'Unsaved changes.' : ''}
        </span>
      </div>
      <Dialog
        open={blocker.status === 'blocked'}
        onOpenChange={(open) => !open && blocker.reset?.()}
        size="sm"
        title="Leave without saving?"
        description={save.isPending ? 'A save is still running.' : 'Your settings changes are not saved yet.'}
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

function HomeEntryPicker({
  lang,
  value,
  onChange,
  error,
}: {
  lang: string;
  value: string;
  onChange: (value: string) => void;
  error?: string | undefined;
}) {
  const [open, setOpen] = useState(false);
  const [q, setQ] = useState('');
  const current = useQuery({ ...entryQuery(value), enabled: value !== '' });
  const results = useQuery({
    ...entryListQuery({ page: 1, perPage: 25, lang, status: 'published', q: q || undefined, sort: 'title' }),
    enabled: open,
  });
  const labelId = useId();
  const currentText =
    value === ''
      ? 'Automatic: the page with slug home.'
      : current.data
        ? `${current.data.title} (/${current.data.slug}${current.data.status === 'published' ? '' : `, ${current.data.status}`})`
        : current.isPending
          ? 'Loading…'
          : value;

  return (
    <div className="ui-field" role="group" aria-labelledby={labelId}>
      <span id={labelId} className="ui-label">Home page</span>
      <div className="pg-row">
        <span className="pg-note">{currentText}</span>
        <Button size="sm" onClick={() => setOpen(true)}>
          {value ? 'Change…' : 'Choose…'}
        </Button>
        {value !== '' && (
          <Button size="sm" variant="ghost" onClick={() => onChange('')}>
            Use automatic
          </Button>
        )}
      </div>
      <p className="pg-note">Only published entries in {lang} are listed.</p>
      {error && (
        <p className="ui-error" role="alert">
          {error}
        </p>
      )}
      <Dialog
        open={open}
        onOpenChange={setOpen}
        title={`Choose the ${lang} home page`}
        size="lg"
        footer={
          <DialogClose>
            <Button>Cancel</Button>
          </DialogClose>
        }
      >
        <Field label={`Search published entries (${lang})`} description="Press Enter to search titles and slugs.">
          <Input
            type="search"
            maxLength={200}
            defaultValue={q}
            onKeyDown={(e) => {
              if (e.key === 'Enter') {
                e.preventDefault();
                setQ(e.currentTarget.value.trim());
              }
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
        ) : results.data.data.length === 0 ? (
          <p className="pg-note">No published entries match.</p>
        ) : (
          <ul className="mn-results">
            {results.data.data.map((entry) => (
              <li key={entry.id}>
                <span className="mn-result-text">
                  <span>{entry.title}</span>
                  <span className="pg-mono">
                    /{entry.slug} · {entry.type}
                  </span>
                </span>
                <Button
                  size="sm"
                  onClick={() => {
                    onChange(entry.id);
                    setOpen(false);
                  }}
                >
                  Choose
                </Button>
              </li>
            ))}
          </ul>
        )}
      </Dialog>
    </div>
  );
}

function ShareImageField({
  value,
  onChange,
  error,
}: {
  value: string;
  onChange: (value: string) => void;
  error?: string | undefined;
}) {
  return (
    <MediaSettingField
      label="Default share image"
      empty="No default share image."
      help="Used as og:image for entries without their own share image."
      pickerTitle="Choose the default share image"
      value={value}
      onChange={onChange}
      error={error}
    />
  );
}

function MediaSettingField({
  label,
  empty,
  help,
  pickerTitle,
  accept,
  value,
  onChange,
  error,
}: {
  label: string;
  empty: string;
  help: string;
  pickerTitle: string;
  accept?: readonly string[] | undefined;
  value: string;
  onChange: (value: string) => void;
  error?: string | undefined;
}) {
  const [picking, setPicking] = useState(false);
  const labelId = useId();
  const media = useQuery({ ...mediaDetailQuery(value), enabled: value !== '' });
  const file = value === '' ? empty : (media.data?.filename ?? (media.isPending ? 'Loading…' : value));

  return (
    <div className="ui-field" role="group" aria-labelledby={labelId}>
      <span id={labelId} className="ui-label">{label}</span>
      <div className="pg-row">
        <span className="pg-note">{file}</span>
        <Button size="sm" onClick={() => setPicking(true)}>
          {value ? 'Change…' : 'Choose…'}
        </Button>
        {value !== '' && (
          <Button size="sm" variant="ghost" onClick={() => onChange('')}>
            Remove
          </Button>
        )}
      </div>
      <p className="pg-note">{help}</p>
      {error && (
        <p className="ui-error" role="alert">
          {error}
        </p>
      )}
      <MediaPicker open={picking} onOpenChange={setPicking} title={pickerTitle} accept={accept} onPick={(m) => onChange(m.id)} />
    </div>
  );
}

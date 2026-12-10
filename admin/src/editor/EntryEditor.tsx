import { zodResolver } from '@hookform/resolvers/zod';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import { Link, useBlocker } from '@tanstack/react-router';
import { useEffect, useRef, useState } from 'react';
import { FormProvider, useForm } from 'react-hook-form';
import { ApiError } from '../api';
import { useAutosave } from '../autosave';
import { type Entry, entryKeys } from '../entries';
import { StaleVersionError, supportsVersions } from '../entry-save';
import { createEntrySaver } from '../entry-saver';
import { applyServerErrors } from '../form-errors';
import { createPreviewLink } from '../preview';
import { slugify } from '../slug';
import { AnalysisPanel } from './AnalysisPanel';
import { BodyEditor, type BodyEditorHandle } from './BodyEditor';
import { Dialog } from './Dialog';
import { EntryFormSchema, entryFields, type EntryFormValues, formValues, toInput } from './form';
import { OutlinePanel } from './OutlinePanel';
import { type OutlineHeading, sameOutline } from './outline';
import { LanguagePanel, PublishingPanel, RevisionsPanel, SeoPanel } from './panels';

export function EntryEditor({ entry, onReload }: { entry: Entry; onReload: (fresh?: Entry) => void }) {
  const queryClient = useQueryClient();
  const versioned = supportsVersions(entry);
  const [conflict, setConflict] = useState(false);
  const [status, setStatusLine] = useState('');
  const [changes, setChanges] = useState(0);
  const [outline, setOutline] = useState<OutlineHeading[]>([]);
  const bodyEditorRef = useRef<BodyEditorHandle>(null);

  const form = useForm<EntryFormValues>({
    resolver: zodResolver(EntryFormSchema),
    defaultValues: formValues(entry),
  });
  const {
    register,
    handleSubmit,
    setError,
    setValue,
    getValues,
    reset,
    resetField,
    watch,
    formState: { errors, isDirty },
  } = form;

  useEffect(() => {
    const sub = watch(() => setChanges((n) => n + 1));
    return () => sub.unsubscribe();
  }, [watch]);

  // The slug follows the title while the entry has never been published and
  // nobody has typed a slug of their own: a published slug is a live URL.
  const [slugFollows, setSlugFollows] = useState(
    entry.status === 'draft' && !entry.published_at && entry.slug === slugify(entry.title),
  );

  const [saving, setSaving] = useState(false);
  // The saver lives as long as the editor and outlives it by one flush, so it
  // reaches this render's entry through a ref.
  const entryRef = useRef(entry);
  entryRef.current = entry;
  // The saver holds the version this editor last wrote or loaded. A background
  // refetch of the entry must not move it, or a save would overwrite someone
  // else's change.
  const [saver] = useState(() =>
    createEntrySaver<EntryFormValues>({
      id: entry.id,
      version: entry.version,
      read: (autosave) => {
        const values = getValues();
        if (autosave && !EntryFormSchema.safeParse(values).success) return null;
        return { input: toInput(entryRef.current, values), sent: values };
      },
      onSaved: (saved, autosave, values) => {
        written(saved);
        if (!autosave) void queryClient.invalidateQueries({ queryKey: entryKeys.revisions(saved.id) });
        // The sent values become the saved state; text typed during the request
        // stays dirty and goes with the next save.
        reset(values, { keepValues: true });
        // A sent status is now stored; left in the form it would go out with
        // every later save.
        if (values.translation_status && getValues('translation_status') === values.translation_status) {
          resetField('translation_status', { defaultValue: '' });
        }
        setStatusLine(`${autosave ? 'Autosaved' : 'Saved with a revision'} at ${new Date().toLocaleTimeString()}.`);
      },
      onError: (err, autosave) => {
        if (err instanceof StaleVersionError) {
          setConflict(true);
          return;
        }
        if (autosave) {
          setStatusLine(`Autosave failed: ${err instanceof ApiError ? err.message : 'could not reach the server.'} Press Ctrl+S to see why.`);
          return;
        }
        setStatusLine('Not saved.');
        applyServerErrors(err, setError, entryFields);
      },
      onBusy: setSaving,
    }),
  );

  function written(saved: Entry) {
    saver.version = saved.version;
    queryClient.setQueryData(entryKeys.detail(saved.id), saved);
    void queryClient.invalidateQueries({ queryKey: entryKeys.lists() });
  }

  const autosave = useAutosave(versioned && !conflict, isDirty, saving, changes, () => void saver.save(true));

  // Ctrl/Cmd+S or the button while a save is in flight joins the saver's
  // queue: it goes after that save, with the version that save returns.
  const saveNow = handleSubmit(() => saver.save(false));
  const saveNowRef = useRef(saveNow);
  saveNowRef.current = saveNow;
  useEffect(() => {
    function onKey(e: KeyboardEvent) {
      if ((e.ctrlKey || e.metaKey) && !e.altKey && e.key.toLowerCase() === 's') {
        e.preventDefault();
        if (!conflict) void saveNowRef.current();
      }
    }
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [conflict]);

  const unsaved = isDirty || saving;
  const preview = useMutation({
    mutationFn: () => createPreviewLink(entry.id),
    meta: { errorToast: false },
  });
  const blocker = useBlocker({
    shouldBlockFn: ({ current, next }) => unsaved && next.pathname !== current.pathname,
    enableBeforeUnload: () => unsaved,
    withResolver: true,
  });

  function reload(fresh?: Entry) {
    autosave.cancel();
    saver.stop();
    onReload(fresh);
  }

  const title = watch('title');
  const body = watch('body');

  return (
    <FormProvider {...form}>
      <div className="editor-layout">
        <form className="entry-form" onSubmit={saveNow} noValidate aria-labelledby="entry-heading">
          <p>
            <Link to="/entries">← All entries</Link>
          </p>
          <h1 id="entry-heading" className="visually-hidden">
            Edit {entry.type}
          </h1>
          <div role="alert" id="entry-error" className="form-error">
            {errors.root?.server?.message}
          </div>

          <label htmlFor="title">Title</label>
          <input
            id="title"
            className="title-input"
            {...register('title', {
              onChange: (e) => {
                const next = slugify(e.target.value);
                if (slugFollows && next) setValue('slug', next, { shouldDirty: true });
              },
            })}
            aria-invalid={errors.title ? true : undefined}
            aria-describedby={errors.title ? 'title-error' : undefined}
          />
          {errors.title && (
            <p id="title-error" className="form-error">
              {errors.title.message}
            </p>
          )}

          <label htmlFor="slug">Slug</label>
          <input
            id="slug"
            {...register('slug', { onChange: () => setSlugFollows(false) })}
            aria-invalid={errors.slug ? true : undefined}
            aria-describedby={`slug-help${errors.slug ? ' slug-error' : ''}`}
          />
          <p id="slug-help" className="hint">
            {slugFollows ? 'Follows the title until you edit it.' : 'Part of the page address.'}
          </p>
          {errors.slug && (
            <p id="slug-error" className="form-error">
              {errors.slug.message}
            </p>
          )}

          <span id="body-label" className="label">
            Body
          </span>
          {errors.body && (
            <p id="body-error" className="form-error">
              {errors.body.message}
            </p>
          )}
          <BodyEditor
            ref={bodyEditorRef}
            initial={entry.body as EntryFormValues['body']}
            labelledBy="body-label"
            onChange={(next) => setValue('body', next, { shouldDirty: true })}
            onOutlineChange={(next) => setOutline((prev) => (sameOutline(prev, next) ? prev : next))}
          />

          <div className="save-bar">
            <button type="submit" disabled={conflict} aria-busy={saving} aria-keyshortcuts="Control+S Meta+S">
              {saving ? 'Saving…' : 'Save'}
            </button>
            <span aria-live="polite" className="hint">
              {saving ? 'Saving…' : isDirty ? 'Unsaved changes.' : status}
            </span>
            {!versioned && (
              <span className="hint">Autosave is off until the server tracks entry versions. Ctrl+S (⌘S) saves.</span>
            )}
          </div>
          <div className="save-bar">
            <button
              type="button"
              className="secondary"
              disabled={unsaved || conflict || preview.isPending}
              aria-describedby="preview-help"
              onClick={() => preview.mutate()}
            >
              {preview.isPending ? 'Preparing preview…' : 'Preview'}
            </button>
            {preview.data && !preview.isPending && !unsaved && (
              <a href={preview.data.url} target="_blank" rel="noopener noreferrer">
                Open preview
              </a>
            )}
          </div>
          <p id="preview-help" className="hint" aria-live="polite">
            {preview.error
              ? preview.error instanceof ApiError && preview.error.status === 403
                ? "You can preview this entry if you can publish it, or if it's your own draft."
                : `Preview failed: ${preview.error instanceof ApiError ? preview.error.message : 'could not reach the server.'}`
              : unsaved
                ? 'Save to preview your changes.'
                : preview.data
                  ? `Shows the saved draft in the site's theme. The link works until ${new Date(preview.data.expires_at).toLocaleTimeString()}.`
                  : "Shows the saved draft in the site's theme."}
          </p>
        </form>

        <aside className="side-panels" aria-label="Entry settings">
          <PublishingPanel key={`${entry.status}:${entry.publish_at ?? ''}`} entry={entry} onWritten={written} />
          <OutlinePanel headings={outline} onSelect={(pos) => bodyEditorRef.current?.focusAt(pos)} />
          <SeoPanel entry={entry} defaultTitle={title} />
          <AnalysisPanel />
          <LanguagePanel entry={entry} />
          <RevisionsPanel entry={entry} current={{ title, body }} dirty={isDirty} onRestored={(fresh) => reload(fresh)} />
        </aside>
      </div>

      <Dialog open={conflict} role="alertdialog" title="Changed elsewhere" onClose={() => undefined}>
        <p>
          Someone else saved this entry, in another tab or as another editor, after you opened it. Your changes were not
          saved and nothing was overwritten.
        </p>
        <p>Reload to see their version. Copy anything of yours you want to keep first.</p>
        <div className="dialog-actions">
          <button type="button" onClick={() => reload()}>
            Reload their version
          </button>
        </div>
      </Dialog>

      <Dialog open={blocker.status === 'blocked'} role="alertdialog" title="Leave without saving?" onClose={() => blocker.reset?.()}>
        <p>{saving ? 'A save is still running.' : 'You have changes that are not saved yet.'}</p>
        <div className="dialog-actions">
          <button type="button" onClick={() => blocker.reset?.()}>
            Stay
          </button>
          <button type="button" className="secondary" onClick={() => blocker.proceed?.()}>
            Leave
          </button>
        </div>
      </Dialog>
    </FormProvider>
  );
}

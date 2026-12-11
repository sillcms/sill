import { zodResolver } from '@hookform/resolvers/zod';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Link, useBlocker } from '@tanstack/react-router';
import { Check, ChevronLeft, Circle, CircleAlert, Eye, History, Languages, Loader, MoreHorizontal, PanelRight, Save, Search, Trash2, Undo2 } from 'lucide-react';
import { type KeyboardEvent, useEffect, useEffectEvent, useRef, useState } from 'react';
import { FormProvider, useForm } from 'react-hook-form';
import { ApiError, sessionQuery } from '../api';
import { useAutosave } from '../autosave';
import { discardDraft, type Entry, entryKeys, publishDraft, setStatus } from '../entries';
import { StaleVersionError, supportsVersions } from '../entry-save';
import { createEntrySaver } from '../entry-saver';
import { applyServerErrors } from '../form-errors';
import { shellKeys } from '../nav';
import { createPreviewLink } from '../preview';
import { PageSlot } from '../shell/Shell';
import { slugify } from '../slug';
import { showToast } from '../toast';
import { Button, IconButton } from '../ui/Button';
import { Menu, MenuItem, MenuSeparator } from '../ui/Menu';
import { Dialog } from '../ui/Overlay';
import { BodyEditor, type BodyEditorHandle } from './BodyEditor';
import { Details } from './Details';
import { EntryFormSchema, entryFields, type EntryFormValues, formValues, toInput } from './form';
import { type OutlineHeading, sameOutline } from './outline';
import { PublishButton, ScheduleDialog, type StatusChange } from './Publish';
import { type PanelTab, SidePanel } from './SidePanel';
import { CHANGED_ELSEWHERE, canPickTags, canPublish, canSchedule, entryStage, notSavedText, saveStateText } from './view';
import './editor.css';

const PHONE = '(max-width: 767px)';
const PANEL_KEY = 'sill.editor.panel';

// Thrown when an action that needs the saved state finds edits it could not save.
class NotSaved extends Error {}

const failText = (err: unknown) =>
  err instanceof NotSaved ? err.message : err instanceof ApiError ? err.message : 'Could not reach the server.';

export function EntryEditor({
  entry,
  onReload,
  embedded = false,
}: {
  entry: Entry;
  onReload: (fresh?: Entry) => void;
  // Inside another layout (side by side with a translation source) the panel starts closed.
  embedded?: boolean;
}) {
  const queryClient = useQueryClient();
  const versioned = supportsVersions(entry);
  const session = useQuery(sessionQuery);
  const publisher = session.data ? canPublish(entry, session.data) : false;
  const [conflict, setConflict] = useState(false);
  // flush() checks for a conflict after awaiting a save, before a re-render
  // could hand it the new state, so the saver writes this ref too.
  const conflictRef = useRef(false);
  const [status, setStatusLine] = useState('');
  const [autosaveFailed, setAutosaveFailed] = useState(false);
  const [changes, setChanges] = useState(0);
  const [outline, setOutline] = useState<OutlineHeading[]>([]);
  const [scheduling, setScheduling] = useState(false);
  const [panelOpen, setPanelOpen] = useState(() => !embedded && localStorage.getItem(PANEL_KEY) !== 'closed');
  const [sheet, setSheet] = useState(false);
  const [tab, setTab] = useState<PanelTab>('seo');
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
    trigger,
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
  // reaches the latest committed entry through a ref.
  const entryRef = useRef(entry);
  useEffect(() => {
    entryRef.current = entry;
  }, [entry]);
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
        setAutosaveFailed(false);
        setStatusLine(`${autosave ? 'Autosaved' : 'Saved with a revision'} at ${new Date().toLocaleTimeString()}.`);
      },
      onError: (err, autosave) => {
        if (err instanceof StaleVersionError) {
          conflictRef.current = true;
          setConflict(true);
          return;
        }
        if (autosave) {
          setAutosaveFailed(true);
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
  const onKey = useEffectEvent((e: globalThis.KeyboardEvent) => {
    if ((e.ctrlKey || e.metaKey) && !e.altKey && e.key.toLowerCase() === 's') {
      e.preventDefault();
      if (!conflict) void saveNow();
    }
  });
  useEffect(() => {
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, []);

  // Publishing and preview act on the stored entry, so edits are saved first,
  // and a save that did not land stops the action. Resolves with the version
  // the server now holds, for routes that take it as If-Match.
  async function flush(): Promise<number | undefined> {
    if (conflictRef.current) throw new NotSaved(CHANGED_ELSEWHERE);
    if (!(await trigger())) throw new NotSaved('Fix the marked fields first.');
    if (form.formState.isDirty || saving) {
      const result = await saver.save(true);
      if (!result.ok) throw new NotSaved(notSavedText(result.error));
    }
    if (conflictRef.current) throw new NotSaved(CHANGED_ELSEWHERE);
    return saver.version;
  }

  function heldVersion(version: number | undefined): number {
    if (version === undefined) throw new NotSaved('This server does not track entry versions; reload and try again.');
    return version;
  }

  const unsaved = isDirty || saving;
  const preview = useMutation({
    mutationFn: async () => {
      await flush();
      return createPreviewLink(entry.id);
    },
    meta: { errorToast: false },
  });

  function openPreview() {
    // Opened now, inside the click, so a popup blocker lets it through; the
    // address follows once the link exists.
    const win = window.open('', '_blank');
    preview.mutate(undefined, {
      onSuccess: (link) => {
        if (win) {
          win.opener = null;
          win.location.href = link.url;
        } else window.open(link.url, '_blank', 'noopener');
      },
      onError: (err) => {
        win?.close();
        showToast(
          err instanceof ApiError && err.status === 403
            ? "You can preview this entry if you can publish it, or if it's your own draft."
            : `Preview failed: ${failText(err)}`,
        );
      },
    });
  }

  const publish = useMutation({
    mutationFn: async (change: StatusChange | 'draft') => {
      const version = await flush();
      if (change === 'draft') return publishDraft(entry.id, heldVersion(version));
      return setStatus(entry.id, change.status, change.publishAt);
    },
    meta: { errorToast: false },
    onSuccess: (saved) => {
      setScheduling(false);
      void queryClient.invalidateQueries({ queryKey: shellKeys.countsAll() });
      written(saved);
    },
    onError: (err) => showToast(`Not changed: ${failText(err)}`),
  });

  const discard = useMutation({
    mutationFn: async () => discardDraft(entry.id, heldVersion(saver.version)),
    meta: { errorToast: false },
    onSuccess: (fresh) => {
      // The list shows the draft marker, which the discard just removed.
      void queryClient.invalidateQueries({ queryKey: entryKeys.lists() });
      reload(fresh);
    },
    onError: (err) => showToast(`Draft not discarded: ${failText(err)}`),
  });

  function primary() {
    publish.mutate(entry.status === 'published' ? 'draft' : { status: 'published' });
  }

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

  function showPanel(next: PanelTab) {
    setTab(next);
    if (window.matchMedia(PHONE).matches) setSheet(true);
    else togglePanel(true);
  }

  function togglePanel(open: boolean) {
    localStorage.setItem(PANEL_KEY, open ? 'open' : 'closed');
    setPanelOpen(open);
  }

  const title = watch('title');
  const body = watch('body');
  const stage = entryStage(entry.status);
  const saveText = saveStateText({ saving, dirty: isDirty, conflict, failed: autosaveFailed, versioned });
  const saveIcon = conflict || autosaveFailed ? <CircleAlert size={14} aria-hidden /> : saving ? <Loader size={14} aria-hidden /> : isDirty ? <Circle size={8} fill="currentColor" aria-hidden /> : <Check size={14} aria-hidden />;
  const backTo = entry.type === 'page' ? 'page' : 'post';
  const stageBadge = <span className={`ui-stage ui-stage-${stage.tone}`}>{stage.label}</span>;

  const moreMenu = (
    <Menu
      label="Entry actions"
      trigger={
        <IconButton label={`More actions for this ${entry.type}`} bordered className="ed-more-btn">
          <MoreHorizontal size={16} aria-hidden />
        </IconButton>
      }
    >
      <MenuItem icon={<Save size={16} />} shortcut="⌘S" onClick={() => void saveNow()} disabled={conflict}>
        Save a revision
      </MenuItem>
      <MenuItem icon={<Eye size={16} />} onClick={openPreview} disabled={conflict || preview.isPending}>
        Preview
      </MenuItem>
      <MenuSeparator />
      <MenuItem icon={<Search size={16} />} onClick={() => showPanel('seo')}>
        SEO
      </MenuItem>
      <MenuItem icon={<History size={16} />} onClick={() => showPanel('history')}>
        History
      </MenuItem>
      <MenuItem icon={<Languages size={16} />} onClick={() => showPanel('language')}>
        Language
      </MenuItem>
      {entry.has_draft && (
        <>
          <MenuSeparator />
          <MenuItem
            icon={<Undo2 size={16} />}
            sub="Back to the live version"
            disabled={discard.isPending}
            onClick={() => {
              if (window.confirm('Discard the changes saved since this entry was published?')) discard.mutate();
            }}
          >
            Discard draft changes
          </MenuItem>
        </>
      )}
      {entry.status !== 'trash' && (
        <>
          <MenuSeparator />
          <MenuItem icon={<Trash2 size={16} />} danger onClick={() => publish.mutate({ status: 'trash' })} disabled={publish.isPending}>
            Move to trash
          </MenuItem>
        </>
      )}
    </Menu>
  );

  return (
    <FormProvider {...form}>
      <PageSlot name="lead">
        <div className="ed-phone-lead">
          <Link to="/entries" search={{ type: backTo }} className="ui-ib" aria-label={`Back to ${backTo}s`}>
            <ChevronLeft size={20} aria-hidden />
          </Link>
          <span className="ed-phone-title">
            <span className="ed-phone-name">{title || 'Untitled'}</span>
            <span className="ed-save ed-save-xs">
              {saveIcon}
              {saveText}
            </span>
          </span>
        </div>
      </PageSlot>
      <PageSlot name="crumb">
        <span className="ed-crumb-stage">{stageBadge}</span>
      </PageSlot>
      <PageSlot name="status">
        <span className="ed-save ed-save-top" title={status || undefined} data-tone={conflict || autosaveFailed ? 'err' : undefined}>
          {saveIcon}
          {saveText}
        </span>
      </PageSlot>
      <PageSlot name="action">
        <Button className="ed-top-preview" onClick={openPreview} disabled={conflict || preview.isPending} aria-busy={preview.isPending}>
          <Eye size={16} aria-hidden />
          Preview
        </Button>
        {publisher && (
          <PublishButton
            className="ed-top-publish"
            entry={entry}
            busy={publish.isPending || conflict}
            onPublish={primary}
            onStatus={(change) => publish.mutate(change)}
            onSchedule={() => setScheduling(true)}
          />
        )}
        <span className="ed-phone-stage">{stageBadge}</span>
        {moreMenu}
        {!panelOpen && (
          <IconButton label="Show side panel" className="ed-panel-open" onClick={() => togglePanel(true)}>
            <PanelRight size={16} aria-hidden />
          </IconButton>
        )}
      </PageSlot>

      <div className="ed" data-panel={panelOpen ? 'open' : 'closed'} data-embedded={embedded || undefined}>
        <form className="ed-main" onSubmit={saveNow} noValidate aria-labelledby="entry-heading">
          <div className="ed-doc">
            <h1 id="entry-heading" className="visually-hidden">
              Edit {entry.type}
            </h1>
            <div role="alert" id="entry-error" className="ed-error">
              {errors.root?.server?.message}
            </div>
            <textarea
              id="title"
              className="ed-title"
              rows={1}
              placeholder="Title"
              aria-label="Title"
              {...register('title', {
                onChange: (e) => {
                  const next = slugify(e.target.value);
                  if (slugFollows && next) setValue('slug', next, { shouldDirty: true });
                },
              })}
              // A title is one line; Enter moves on to the body.
              onKeyDown={(e: KeyboardEvent<HTMLTextAreaElement>) => {
                if (e.key === 'Enter') {
                  e.preventDefault();
                  document.querySelector<HTMLElement>('.ed .pt-editor')?.focus();
                }
              }}
              aria-invalid={errors.title ? true : undefined}
              aria-describedby={errors.title ? 'title-error' : undefined}
            />
            {errors.title && (
              <p id="title-error" className="ed-error">
                {errors.title.message}
              </p>
            )}
            <Details
              entry={entry}
              slugHelp={slugFollows ? 'Follows the title until you edit it.' : 'Part of the page address.'}
              onSlugEdit={() => setSlugFollows(false)}
              onSchedule={publisher && canSchedule(entry) ? () => setScheduling(true) : undefined}
              canPickTags={session.data ? canPickTags(session.data.role) : false}
            />
            <hr className="ed-hr" />
            <span id="body-label" className="visually-hidden">
              Body
            </span>
            {errors.body && (
              <p id="body-error" className="ed-error">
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
            <p className="visually-hidden" aria-live="polite">
              {saving ? 'Saving…' : isDirty ? '' : status}
            </p>
            {!versioned && <p className="ed-muted ed-note">Autosave is off until the server tracks entry versions. Ctrl+S (⌘S) saves.</p>}
          </div>
        </form>

        <SidePanel
          entry={entry}
          tab={tab}
          onTab={setTab}
          sheet={sheet}
          onClose={() => {
            setSheet(false);
            if (!window.matchMedia(PHONE).matches) togglePanel(false);
          }}
          title={title}
          body={body}
          dirty={isDirty}
          outline={outline}
          onOutlineSelect={(pos) => bodyEditorRef.current?.focusAt(pos)}
          onRestored={(fresh) => reload(fresh)}
        />

        <div className="ed-phone-bar">
          <Button size="lg" onClick={openPreview} disabled={conflict || preview.isPending}>
            <Eye size={16} aria-hidden />
            Preview
          </Button>
          {publisher && (
            <Button
              size="lg"
              variant="primary"
              className="ed-phone-primary"
              onClick={primary}
              disabled={publish.isPending || conflict || (entry.status === 'published' && !entry.has_draft)}
            >
              {entry.status === 'published' ? 'Publish changes' : entry.status === 'scheduled' ? 'Publish now' : 'Publish'}
            </Button>
          )}
        </div>
      </div>

      {publisher && (
        <ScheduleDialog
          key={`${entry.publish_at ?? ''}:${String(scheduling)}`}
          open={scheduling}
          onOpenChange={setScheduling}
          entry={entry}
          busy={publish.isPending}
          onSchedule={(publishAt) => publish.mutate({ status: 'scheduled', publishAt })}
        />
      )}

      <Dialog
        open={conflict}
        onOpenChange={() => undefined}
        size="sm"
        role="alertdialog"
        title="Changed elsewhere"
        footer={
          <Button variant="primary" onClick={() => reload()}>
            Reload their version
          </Button>
        }
      >
        <p>
          Someone else saved this entry, in another tab or as another editor, after you opened it. Your changes were not
          saved and nothing was overwritten.
        </p>
        <p>Reload to see their version. Copy anything of yours you want to keep first.</p>
      </Dialog>

      <Dialog
        open={blocker.status === 'blocked'}
        onOpenChange={(open) => {
          if (!open) blocker.reset?.();
        }}
        size="sm"
        role="alertdialog"
        title="Leave without saving?"
        footer={
          <>
            <Button variant="primary" onClick={() => blocker.reset?.()}>
              Stay
            </Button>
            <Button onClick={() => blocker.proceed?.()}>Leave</Button>
          </>
        }
      >
        <p>{saving ? 'A save is still running.' : 'You have changes that are not saved yet.'}</p>
      </Dialog>
    </FormProvider>
  );
}

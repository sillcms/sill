import { zodResolver } from '@hookform/resolvers/zod';
import { useMutation, useQuery, useQueryClient, useSuspenseQuery } from '@tanstack/react-query';
import { Link, useBlocker } from '@tanstack/react-router';
import {
  Check,
  ChevronLeft,
  Circle,
  CircleAlert,
  CircleCheck,
  Eye,
  History,
  Languages,
  Layers,
  Loader,
  Maximize2,
  MessageSquare,
  MessageSquareShare,
  MessageSquareX,
  MonitorSmartphone,
  MoreHorizontal,
  MousePointerClick,
  PanelRight,
  Save,
  Share2,
  Search,
  Trash2,
  Undo2,
  X,
} from 'lucide-react';
import { type KeyboardEvent, useCallback, useEffect, useEffectEvent, useMemo, useRef, useState } from 'react';
import { flushSync } from 'react-dom';
import { FormProvider, useForm } from 'react-hook-form';
import { type AdminEvent, onAdminEvent } from '../admin-events';
import { ApiError, errorText, sessionQuery } from '../api';
import { useAutosave } from '../autosave';
import { scheduleTimeZone } from '../calendar';
import { cancelScheduledDraft, discardDraft, type Entry, type EntryInput, entryKeys, publishDraft, scheduleEntry, setStatus } from '../entries';
import { SAVE_REFUSED, StaleVersionError, supportsVersions, typistOf } from '../entry-save';
import { createEntrySaver } from '../entry-saver';
import { applyServerErrors } from '../form-errors';
import { TRASH_NOTICE } from '../entry-list';
import { TrashDialog } from '../entry-references';
import { formatTime } from '../format';
import { shellKeys, siteQuery } from '../nav';
import { focusModeWriter, preferencesQuery } from '../preferences';
import { createPreviewLink, sendLivePreview } from '../preview';
import { invalidatePublishState } from '../publish-state-query';
import { watchEntryPublish } from '../publish-status';
import { approveReview, openThread, type ReviewThread, requestChanges, submitReview, type ThreadAnchor, threadsQuery, withdrawReview } from '../review';
import { registerShellCommand } from '../shell/commands';
import { useSessionState } from '../SessionDialogs';
import { PageSlot } from '../shell/Shell';
import { followsTitle, slugify, slugTaken, withRandomEnding } from '../slug';
import { ENTRY_WRITE_TOAST, closeToast, showToast } from '../toast';
import { markTranslationUpToDate, translationKeys } from '../translations';
import { Button, IconButton } from '../ui/Button';
import { Menu, MenuItem, MenuSeparator } from '../ui/Menu';
import { Dialog } from '../ui/Overlay';
import { BodyEditor, type BodyEditorHandle } from './BodyEditor';
import { LinkCard } from './LinkCard';
import { NO_KEY, sameSelection } from './comments';
import { NewCommentDialog } from './CommentsPanel';
import { commentDrafts } from './comment-drafts';
import { Details } from './Details';
import { type EditorView, readView, writeView } from './editor-view';
import { useEntryForm } from './entry-form';
import type { EntryFormValues } from './form';
import { installEditorKeys, moveFocusForFocusMode, wordCount } from './focus-mode';
import { applyRestore, RestoreDraftNotice, savedForm, useKeepDraftOnSessionEnd } from './KeptDraft';
import { type OutlineHeading, sameOutline } from './outline';
import { PublishButton, ScheduleDialog, type StatusChange } from './Publish';
import { publicAddress } from './public-address';
import { RequestChangesDialog, SendForReviewDialog, type SendValues } from './ReviewDialog';
import { ScheduledChange } from './ScheduledChange';
import { FieldsResizer } from './FieldsResizer';
import { DEFAULT_FORM_FIELDS, DEFAULT_VISUAL_FIELDS, minFieldsFor, readFieldsWidth, shownFields, writeFieldsWidth } from './fields-width';
import { LivePreview } from './LivePreview';
import { type ShortEdit, ShortFieldPopover } from './ShortFieldPopover';
import { useDrawnSections } from './section-thumbs';
import { SharePreviewDialog } from './ShareLink';
import { AddToReleaseDialog } from './AddToRelease';
import { type PanelTab, SidePanel } from './SidePanel';
import { WritingBrief } from './WritingBrief';
import {
  afterWrite,
  CHANGED_ELSEWHERE,
  canAddToRelease,
  canEditBody,
  canPickTags,
  canPublish,
  canLivePreview,
  canSharePreview,
  canSchedule,
  entryStage,
  mayEdit,
  nextAnnouncement,
  notSavedText,
  reviewActions,
  reviewBadge,
  saveStateText,
  statusWriteEndsReview,
} from './view';
import { entryText, EntryTextContext } from './entry-text';
import './editor.css';

const PHONE = '(max-width: 767px)';
const RESIZABLE_FORM = '(width >= 1100px)';
const RESIZABLE_VISUAL = '(width >= 768px)';
const PANEL_KEY = 'sill.editor.panel';

// Thrown when an action that needs the saved state finds edits it could not save.
class NotSaved extends Error {}

const failText = (err: unknown) => (err instanceof NotSaved ? err.message : errorText(err));

// The picker's samples are fixed, so the draft the server holds for them
// carries none of the entry's unsaved fields.
function samplePreviewInput(entry: Entry): EntryInput {
  return { type: entry.type, slug: entry.slug, lang: entry.lang, title: 'Section samples', body: [], seo: {} };
}

export function EntryEditor({
  entry,
  onReload,
  embedded = false,
  openSeo = false,
  startLivePreview = false,
}: {
  entry: Entry;
  onReload: (fresh?: Entry) => void;
  // Inside another layout (side by side with a translation source) the panel starts closed.
  embedded?: boolean;
  // Start with the SEO tab showing, even when the editor last closed the panel.
  openSeo?: boolean;
  // Start with the live preview showing, where the caller may use it.
  startLivePreview?: boolean;
}) {
  const queryClient = useQueryClient();
  const versioned = supportsVersions(entry);
  const session = useQuery(sessionQuery);
  const preferences = useSuspenseQuery(preferencesQuery);
  const site = useQuery(siteQuery);
  const text = entryText(entry.lang, site.data);
  const publisher = session.data ? canPublish(entry, session.data) : false;
  // The one rule behind every control that changes the entry: where the API
  // would refuse the write, the editor is read-only.
  const readOnly = !(session.data && canEditBody(entry, session.data));
  // Whoever may edit the entry is locked out only by its schedule.
  const editor = session.data ? mayEdit(entry, session.data) : false;
  const isStatic = site.data?.effective_render_mode === 'static';
  // A static site has no page that draws a draft, so previews wait until the site
  // is known to be live.
  const isLive = site.data?.effective_render_mode === 'live';
  const livePreviewAllowed = isLive && session.data ? canLivePreview(entry, session.data) : false;
  const timeZone = scheduleTimeZone(site.data?.timezone, session.data?.time_zone);
  const timeZoneLabel = site.data?.timezone ? 'Site time zone' : session.data?.time_zone ? 'Your time zone' : 'Browser time zone';
  const timeZonePhrase = site.data?.timezone ? 'the site time zone' : session.data?.time_zone ? 'your time zone' : 'the browser time zone';
  const [pickedCover, setPickedCover] = useState<{ id: string; alt: string } | null>(null);
  const [cancellingSchedule, setCancellingSchedule] = useState(false);
  const [conflict, setConflict] = useState(false);
  // flush() checks for a conflict after awaiting a save, before a re-render
  // could hand it the new state, so the saver writes this ref too.
  const conflictRef = useRef(false);
  const stopPublishWatch = useRef<(() => void) | null>(null);
  // A publish can be answered after the editor was left.
  const mounted = useRef(false);
  const staticSite = useRef(false);
  useEffect(() => {
    staticSite.current = isStatic;
  });
  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
      stopPublishWatch.current?.();
      // The top bar takes over the answer of a static publish.
      if (staticSite.current) closeToast(ENTRY_WRITE_TOAST);
    };
  }, []);
  const [status, setStatusLine] = useState('');
  const [focusMode, setFocusMode] = useState(preferences.data.editor_focus_mode === true);
  const [focusBar, setFocusBar] = useState(false);
  const [focusCommentsOpen, setFocusCommentsOpen] = useState(false);
  const [autosaveFailed, setAutosaveFailed] = useState(false);
  const [changes, setChanges] = useState(0);
  const [outline, setOutline] = useState<OutlineHeading[]>([]);
  const [scheduling, setScheduling] = useState(false);
  const [discarding, setDiscarding] = useState(false);
  const [trashing, setTrashing] = useState(false);
  const [panelOpen, setPanelOpen] = useState(() => !embedded && (openSeo || localStorage.getItem(PANEL_KEY) !== 'closed'));
  const [sheet, setSheet] = useState(() => openSeo && window.matchMedia(PHONE).matches);
  const [tab, setTab] = useState<PanelTab>('seo');
  const bodyEditorRef = useRef<BodyEditorHandle>(null);
  const edRef = useRef<HTMLDivElement>(null);
  const focusWas = useRef(false);
  const [sending, setSending] = useState(false);
  const [sharing, setSharing] = useState(false);
  const [livePreview, setLivePreview] = useState(startLivePreview);
  // The view chosen on this page, else the one this user last chose.
  const [chosenView, setChosenView] = useState<EditorView | null>(null);
  const visualAllowed = livePreviewAllowed && !readOnly;
  const visual = visualAllowed && (chosenView ?? readView(session.data?.id)) === 'visual';
  const paneOpen = (livePreview || visual) && livePreviewAllowed;
  const fieldsResizable = paneOpen && window.matchMedia(visual ? RESIZABLE_VISUAL : RESIZABLE_FORM).matches;
  // The fields panel's share beside the preview; null keeps the view's default.
  const [fieldsWidth, setFieldsWidth] = useState<number | null>(() => readFieldsWidth());
  // The editor's width, so a narrow window raises the minimum to 160 px.
  const [edWidth, setEdWidth] = useState(0);
  const fieldsShown = shownFields(fieldsWidth ?? (visual ? DEFAULT_VISUAL_FIELDS : DEFAULT_FORM_FIELDS), edWidth);
  useEffect(() => {
    const ed = edRef.current;
    if (!ed || typeof ResizeObserver === 'undefined') return;
    const watch = new ResizeObserver(() => setEdWidth(ed.getBoundingClientRect().width));
    watch.observe(ed);
    return () => watch.disconnect();
  }, []);
  useEffect(() => {
    edRef.current?.style.setProperty('--ed-fields', `${fieldsShown}%`);
    if (fieldsResizable && fieldsWidth !== null && fieldsWidth !== fieldsShown) {
      setFieldsWidth(fieldsShown);
      writeFieldsWidth(fieldsShown);
    }
  }, [fieldsWidth, fieldsShown, fieldsResizable]);
  // The selected page section by its _key, shared by the form, the preview and both views.
  const [selected, setSelected] = useState<string | null>(null);
  // Whether the body editor has a step to undo and one to redo.
  const [undoable, setUndoable] = useState(false);
  const [redoable, setRedoable] = useState(false);
  // The live preview's address, for the section picker's samples.
  const [previewUrl, setPreviewUrl] = useState<string | null>(null);
  // The button or image being edited in the popover on the page. It stays set
  // while the popover closes, so its fields do not vanish first.
  const [shortEdit, setShortEdit] = useState<ShortEdit | null>(null);
  const [shortOpen, setShortOpen] = useState(false);
  // Clearing the selection on a phone hides the form that holds focus, so
  // focus moves to the page first, where the section was picked.
  const select = (key: string | null) => {
    const leaving = key === null && visual && selected !== null && window.matchMedia(PHONE).matches && !!edRef.current?.querySelector('.ed-main')?.contains(document.activeElement);
    flushSync(() => setSelected(key));
    if (leaving) edRef.current?.querySelector<HTMLElement>('.ed-live-frame')?.focus();
  };
  const [releasing, setReleasing] = useState(false);
  const [requesting, setRequesting] = useState(false);
  const [commentDraft, setCommentDraft] = useState<ThreadAnchor | null>(null);
  const [activeThread, setActiveThread] = useState<string | null>(null);
  const [announcement, setAnnouncementText] = useState('');
  const setAnnouncement = useCallback((text: string) => setAnnouncementText((prev) => nextAnnouncement(prev, text)), []);
  const threads = useQuery(threadsQuery(entry.id));
  const marks = useMemo(() => (threads.data?.items ?? []).filter((t) => t.state === 'open'), [threads.data]);

  const { EntryFormSchema, entryFields, formValues, toInput, mayAutosave, customFields, noun, contentType } = useEntryForm(entry);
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

  // The body editor reads its content once, so a restored body remounts it.
  const [restoredBody, setRestoredBody] = useState<{ body: EntryFormValues['body']; count: number } | null>(null);

  // The slug follows the title while the entry has never been published and
  // nobody has typed a slug of their own: a published slug is a live URL.
  const [slugFollows, setSlugFollows] = useState(
    entry.status === 'draft' && !entry.published_at && followsTitle(entry.slug, entry.title),
  );

  const [saving, setSaving] = useState(false);
  // The saved form the edits started from, kept for a draft kept at sign-out.
  const baseRef = useRef(savedForm(entry, customFields));
  // The saver lives as long as the editor and outlives it by one flush, so it
  // reaches the latest committed entry through a ref.
  const entryRef = useRef(entry);
  const lockRef = useRef({ readOnly, editor });
  const slugFollowsRef = useRef(slugFollows);
  useEffect(() => {
    entryRef.current = entry;
    lockRef.current = { readOnly, editor };
    slugFollowsRef.current = slugFollows;
  }, [entry, readOnly, editor, slugFollows]);
  // The saver holds the version this editor last wrote or loaded. A background
  // refetch of the entry must not move it, or a save would overwrite someone
  // else's change.
  const [saver] = useState(() =>
    createEntrySaver<EntryFormValues>({
      id: entry.id,
      version: entry.version,
      typist: session.data && typistOf(session.data),
      // Autosave, Ctrl+S and the save before another action all come here.
      read: (autosave) => {
        const values = getValues();
        if (lockRef.current.readOnly) {
          if (!lockRef.current.editor || !values.translation_status) return null;
          // Only the translation status goes through, so the rest is sent as stored.
          const { seo, focus_keyword = '' } = entryRef.current;
          return { input: { ...toInput(entryRef.current, values), seo, focus_keyword, fields: {} }, sent: values };
        }
        if (autosave && !EntryFormSchema.safeParse(values).success) return null;
        return { input: toInput(entryRef.current, values), sent: values };
      },
      onSaved: (saved, autosave, values) => {
        written(saved);
        if (!autosave) void queryClient.invalidateQueries({ queryKey: entryKeys.revisions(saved.id) });
        // Thread states and an approval follow the saved draft.
        void queryClient.invalidateQueries({ queryKey: entryKeys.threads(saved.id) });
        if (entryRef.current.review_state === 'approved') refreshReview();
        // The sent values become the saved state; text typed during the request
        // stays dirty and goes with the next save.
        reset(values, { keepValues: true });
        // A stored status is no longer an edit: the form holds only a picked one.
        baseRef.current = { ...values, translation_status: saved.translation_status };
        // A sent status is now stored; left in the form it would go out with
        // every later save.
        if (values.translation_status && getValues('translation_status') === values.translation_status) {
          resetField('translation_status', { defaultValue: '' });
        }
        setAutosaveFailed(false);
        setStatusLine(`${autosave ? 'Autosaved' : 'Saved with a revision'} at ${formatTime(new Date())}.`);
      },
      // Nobody chose this slug, so a taken one must not keep the text from being saved.
      repair: (err, sent) => {
        if (!slugFollowsRef.current || !slugTaken(err)) return false;
        // The title may have moved the slug on while the save was out.
        if (getValues('slug') === sent.slug) setValue('slug', withRandomEnding(sent.slug), { shouldDirty: true });
        return true;
      },
      onError: (err, autosave) => {
        if (err instanceof StaleVersionError) {
          conflictRef.current = true;
          setConflict(true);
          return;
        }
        if (autosave) {
          setAutosaveFailed(true);
          setStatusLine(`Autosave failed: ${errorText(err)} Press Ctrl+S to see why.`);
          return;
        }
        setStatusLine('Not saved.');
        applyServerErrors(err, setError, entryFields);
      },
      onBusy: setSaving,
    }),
  );


  function written(saved: Entry, endedReview = false) {
    saver.version = saved.version;
    // A save already queued compares its fields with what this one stored.
    entryRef.current = afterWrite(entryRef.current, saved, endedReview);
    queryClient.setQueryData<Entry>(entryKeys.detail(saved.id), (prev) => afterWrite(prev, saved, endedReview));
    void queryClient.invalidateQueries({ queryKey: entryKeys.lists() });
    void queryClient.invalidateQueries({ queryKey: translationKeys.all });
  }

  function refreshReview() {
    void queryClient.invalidateQueries({ queryKey: entryKeys.detail(entry.id), exact: true });
    void queryClient.invalidateQueries({ queryKey: entryKeys.lists() });
  }

  // Off while signed out; the same user signing in again starts it.
  const { ended } = useSessionState();
  const autosave = useAutosave(versioned && !conflict && !ended, isDirty, saving, changes, () => {
    if (mayAutosave(getValues())) void saver.save(true);
  });

  useEffect(() => () => commentDrafts.clear(entry.id), [entry.id]);
  useKeepDraftOnSessionEnd(
    session.data,
    entry.id,
    () => ({ base: baseRef.current, baseVersion: saver.version, values: form.formState.isDirty ? getValues() : null }),
    () => {
      autosave.cancel();
      saver.stop();
    },
  );

  function toggleFocusMode(enabled?: boolean) {
    const next = enabled ?? !focusMode;
    if (next === focusMode) return;
    setFocusMode(next);
    setFocusCommentsOpen(false);
    // Toggles can come faster than the server answers, from this editor or one
    // the user just left; the shared writer keeps the last toggle as stored.
    focusModeWriter(queryClient, session.data?.id ?? '')(next);
  }

  useEffect(() => {
    if (focusWas.current === focusMode) return;
    focusWas.current = focusMode;
    moveFocusForFocusMode(
      focusMode,
      edRef.current?.querySelector<HTMLElement>('.ed-title') ?? null,
      document.querySelector<HTMLElement>('.ed-focus-button'),
    );
  }, [focusMode]);

  // Ctrl/Cmd+S or the button while a save is in flight joins the saver's
  // queue: it goes after that save, with the version that save returns.
  const saveNow = handleSubmit(() => saver.save(false));
  const focusModeActive = useEffectEvent(() => focusMode);
  const toggleFocusModeKey = useEffectEvent((enabled?: boolean) => toggleFocusMode(enabled));
  const saveFromKey = useEffectEvent(() => {
    if (!conflict) void saveNow();
  });
  useEffect(() => {
    const stopKeys = installEditorKeys({ focusMode: focusModeActive, toggleFocusMode: toggleFocusModeKey, save: saveFromKey });
    const unregister = registerShellCommand({
      id: 'focus-mode',
      label: 'Focus mode',
      detail: 'Toggle distraction-free writing',
      run: () => toggleFocusModeKey(),
    });
    return () => {
      stopKeys();
      unregister();
    };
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
  const unsavedRef = useRef(unsaved);
  useEffect(() => {
    unsavedRef.current = unsaved;
  }, [unsaved]);

  // An entry.changed written by someone else either reloads a clean editor
  // underneath them or trips the same conflict a stale save would.
  const onExternalWrite = useEffectEvent((event: AdminEvent) => {
    if (event.type !== 'entry.changed' || event.entry_id !== entry.id) return;
    if (event.actor_id !== undefined && event.actor_id === session.data?.id) return;
    if (event.version !== undefined && saver.version !== undefined && event.version <= saver.version) return;
    if (conflictRef.current) return;
    if (unsavedRef.current) {
      conflictRef.current = true;
      setConflict(true);
    } else {
      reload();
    }
  });
  useEffect(() => onAdminEvent(onExternalWrite), [entry.id]);

  // Same-browser warning: each open editor announces its entry so a second tab
  // on the same entry shows a reminder without blocking either.
  const [peerTab, setPeerTab] = useState(false);
  const [peerDismissed, setPeerDismissed] = useState(false);
  useEffect(() => {
    if (typeof BroadcastChannel === 'undefined') return;
    const tab = crypto.randomUUID();
    const channel = new BroadcastChannel('sill.entry-editor');
    const peers = new Set<string>();
    channel.onmessage = (message: MessageEvent<{ entry: string; tab: string; state: 'open' | 'present' | 'closed' }>) => {
      const { entry: peerEntry, tab: peer, state } = message.data;
      if (peerEntry !== entry.id || peer === tab) return;
      if (state === 'closed') peers.delete(peer);
      else {
        peers.add(peer);
        if (state === 'open') channel.postMessage({ entry: entry.id, tab, state: 'present' });
      }
      setPeerTab(peers.size > 0);
    };
    channel.postMessage({ entry: entry.id, tab, state: 'open' });
    return () => {
      channel.postMessage({ entry: entry.id, tab, state: 'closed' });
      channel.close();
    };
  }, [entry.id]);

  const readInput = () => {
    const values = getValues();
    return EntryFormSchema.safeParse(values).success ? toInput(entryRef.current, values) : null;
  };
  const { drawn, onDrawn, thumbVisible } = useDrawnSections({ entryId: entry.id, read: readInput, changes, paneOpen, enabled: livePreviewAllowed });

  const preview = useMutation({
    mutationFn: async () => {
      await flush();
      return createPreviewLink(entry.id);
    },
    meta: { errorToast: false },
  });

  function openPreview() {
    if (isStatic) {
      showToast("A static site can't show drafts. Publish to see this entry online, or have the site switched to live.");
      return;
    }
    if (!isLive) {
      void site.refetch();
      showToast("The site's settings are not loaded yet, so the preview can't open. Try again in a moment.");
      return;
    }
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

  function watchPublishState(saved: Entry, offline: boolean): boolean {
    if (!site.data || !isStatic) return false;
    stopPublishWatch.current?.();
    const automatic = site.data.automatic_publishing !== false;
    const publishing = { label: 'Open Publishing', href: '/publishing' };
    const initial = !automatic ? 'Saved for the next publish.' : offline ? 'The page is being taken offline.' : 'Published. The change is going online.';
    setAnnouncement(initial);
    showToast(initial, automatic ? undefined : publishing, { id: ENTRY_WRITE_TOAST });
    if (!automatic) {
      stopPublishWatch.current = null;
      return true;
    }
    if (!mounted.current) return true;
    const pageAddress = publicAddress(site.data, contentType, saved.type, saved.lang, saved.slug);
    stopPublishWatch.current = watchEntryPublish(saved.id, saved.updated_at, (state) => {
      const text = {
        done: offline ? 'The page is offline.' : 'The change is online.',
        failed: 'The change is not online yet: publishing failed.',
        overtaken: 'This page was changed again after your change.',
        held: 'Saved for the next publish.',
      }[state];
      const view = !offline && pageAddress ? { label: 'View page', href: pageAddress } : undefined;
      const action = state === 'done' ? view : publishing;
      setAnnouncement(text);
      showToast(text, action, { id: ENTRY_WRITE_TOAST });
    });
    return true;
  }

  const publish = useMutation({
    mutationFn: async (change: StatusChange | 'draft' | 'cancel-schedule') => {
      const version = await flush();
      if (change === 'draft') return publishDraft(entry.id, heldVersion(version));
      if (change === 'cancel-schedule') return cancelScheduledDraft(entry.id);
      if (change.status === 'scheduled') return scheduleEntry(entry, change.publishAt);
      return setStatus(entry.id, change.status);
    },
    meta: { errorMessage: (err) => `Not changed: ${failText(err)}` },
    onSuccess: (saved, change) => {
      setScheduling(false);
      invalidatePublishState(queryClient);
      void queryClient.invalidateQueries({ queryKey: shellKeys.countsAll() });
      const ended = change !== 'cancel-schedule' && statusWriteEndsReview(change) && entry.review_state !== undefined && entry.review_state !== 'draft';
      const offline =
        change !== 'draft' && change !== 'cancel-schedule' && change.status !== 'scheduled' && entry.status === 'published' && saved.status !== 'published';
      written(saved, ended);
      // The detail read has the server's word on the round and its flags.
      refreshReview();
      if (change === 'cancel-schedule') {
        setCancellingSchedule(false);
        setAnnouncement('Schedule cancelled. Your draft is saved and the published version is unchanged.');
        showToast('Schedule cancelled. Your draft is saved.', undefined, { id: ENTRY_WRITE_TOAST });
      } else if (change !== 'draft' && change.status === 'scheduled') {
        const notice = saved.status === 'published' ? 'Changes scheduled. The current version stays live.' : 'Entry scheduled.';
        setAnnouncement(notice);
        showToast(notice, undefined, { id: ENTRY_WRITE_TOAST });
      } else if (saved.status === 'published') {
        if (!watchPublishState(saved, false)) {
          setAnnouncement('Changes published.');
          showToast('Changes published.', undefined, { id: ENTRY_WRITE_TOAST });
        }
      } else if (offline) {
        watchPublishState(saved, true);
      }
      if (saved.status === 'trash') showToast(TRASH_NOTICE);
    },
  });

  const alignTranslation = useMutation({
    mutationFn: async () => {
      await flush();
      return markTranslationUpToDate(entry.id);
    },
    meta: { errorMessage: (err) => `Translation not updated: ${failText(err)}` },
    onSuccess: (saved) => {
      written(saved);
      refreshReview();
      setAnnouncement('Translation marked as up to date.');
      showToast('Translation marked as up to date.');
    },
  });

  const discard = useMutation({
    mutationFn: async () => discardDraft(entry.id, heldVersion(saver.version)),
    meta: { errorMessage: (err) => `Draft not discarded: ${failText(err)}` },
    onSuccess: (fresh) => {
      // The list shows the draft marker, which the discard just removed.
      void queryClient.invalidateQueries({ queryKey: entryKeys.lists() });
      setDiscarding(false);
      reload(fresh);
    },
  });

  function primary() {
    publish.mutate(entry.status === 'published' ? 'draft' : { status: 'published' });
  }

  // The release pins the saved version, so unsaved edits are saved first.
  async function startAddToRelease() {
    try {
      await flush();
      setReleasing(true);
    } catch (err) {
      showToast(`Not added to a release: ${failText(err)}`);
    }
  }

  // The reviewer reviews the stored entry, so edits are saved before the
  // dialog opens.
  async function startReview() {
    try {
      await flush();
      setSending(true);
    } catch (err) {
      showToast(`Not sent for review: ${failText(err)}`);
    }
  }

  async function sendForReview(values: SendValues) {
    await submitReview(entry.id, {
      ...(values.reviewer_id && { reviewer_id: values.reviewer_id }),
      ...(values.note.trim() && { note: values.note }),
    });
    setSending(false);
    setAnnouncement('Sent for review.');
    refreshReview();
  }

  async function sendChanges(note: string) {
    await requestChanges(entry.id, note);
    setRequesting(false);
    setAnnouncement('Changes requested.');
    refreshReview();
  }

  const approve = useMutation({
    mutationFn: async () => {
      const version = heldVersion(await flush());
      return approveReview(entry.id, version, entry.terms_version);
    },
    meta: { errorToast: false },
    onSuccess: () => {
      setAnnouncement('Approved.');
      refreshReview();
    },
    onError: (err) => {
      if (err instanceof ApiError && err.status === 409) {
        showToast('This entry changed after you opened it. Reload to see the latest version, then approve.', {
          label: 'Reload',
          onClick: () => reload(),
        });
      } else if (err instanceof ApiError && err.status === 403) {
        showToast('You may not approve this round of review.');
      } else showToast(`Not approved: ${failText(err)}`);
    },
  });

  const withdraw = useMutation({
    mutationFn: () => withdrawReview(entry.id),
    meta: { errorMessage: (err) => `Not withdrawn: ${errorText(err)}` },
    onSuccess: () => {
      setAnnouncement('Withdrawn from review.');
      refreshReview();
    },
  });

  // A thread's anchor names its block by the saved _key and quotes the saved
  // text, so pending edits are saved first.
  async function startComment() {
    const before = bodyEditorRef.current?.commentAnchor();
    if (!before?.ok) return;
    try {
      await flush();
    } catch (err) {
      showToast(`Not saved: ${failText(err)}`);
      return;
    }
    // Typing or a new selection while the save ran would quote other text.
    const result = bodyEditorRef.current?.commentAnchor();
    if (!result?.ok || !sameSelection(before.anchor, result.anchor)) {
      showToast('The selection changed while your edits were saving. Select the text again and press Comment.');
      return;
    }
    const { index, quote, start, end } = result.anchor;
    let key = result.anchor.key;
    if (key === null) {
      const stored = getValues('body')[index]?._key;
      key = typeof stored === 'string' ? stored : null;
      if (key !== null) bodyEditorRef.current?.pinKey(index, key);
    }
    if (key === null) {
      showToast(NO_KEY);
      return;
    }
    setCommentDraft({ block_id: key, quote, start, end });
  }

  async function postComment(body: string) {
    if (!commentDraft) return;
    const thread = await openThread(entry.id, commentDraft, body);
    setCommentDraft(null);
    commentDrafts.clearThread(entry.id);
    setActiveThread(thread.id);
    setAnnouncement(`Comment posted on “${thread.anchor.quote}”.`);
    void queryClient.invalidateQueries({ queryKey: entryKeys.threads(entry.id) });
    showPanel('comments');
  }

  function selectThread(thread: ReviewThread) {
    setActiveThread(thread.id);
    // The phone sheet covers the body.
    setSheet(false);
    if (!bodyEditorRef.current?.selectAnchor(thread.anchor)) setAnnouncement('That text is no longer in the body.');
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
    if (focusMode) {
      if (next === 'comments') setFocusCommentsOpen(true);
      if (window.matchMedia(PHONE).matches) setSheet(true);
      return;
    }
    if (window.matchMedia(PHONE).matches) setSheet(true);
    else togglePanel(true);
  }

  function chooseView(next: EditorView) {
    writeView(session.data?.id, next);
    flushSync(() => setChosenView(next));
    // The selection carries over: bring its card into view in the new layout.
    edRef.current?.querySelector('.sec-host[data-selected]')?.scrollIntoView({ block: 'start' });
  }

  function togglePanel(open: boolean) {
    localStorage.setItem(PANEL_KEY, open ? 'open' : 'closed');
    setPanelOpen(open);
  }

  const title = watch('title');
  const body = watch('body');
  const slug = watch('slug');
  const excerpt = watch('excerpt');
  const fields = watch('fields');
  const stage = entryStage(entry.status);
  const isPublishing = publish.isPending && (publish.variables === 'draft' || (typeof publish.variables === 'object' && publish.variables.status === 'published'));
  const saveText = saveStateText({ saving, dirty: isDirty, conflict, failed: autosaveFailed, versioned, status: entry.status, hasDraft: !!entry.has_draft, publishing: isPublishing });
  const saveIcon = conflict || autosaveFailed ? <CircleAlert size={14} aria-hidden /> : saving ? <Loader size={14} aria-hidden /> : isDirty ? <Circle size={8} fill="currentColor" aria-hidden /> : <Check size={14} aria-hidden />;
  const stageBadge = <span className={`ui-stage ui-stage-${stage.tone}`}>{stage.label}</span>;
  const review = reviewBadge(entry.review_state);
  const reviewBadgeEl = review && (
    <span className="ed-review">
      <Link to="/entries/$id/review" params={{ id: entry.id }} className="ed-review-link">
        <span className={`ui-stage ui-stage-${review.tone}`}>{review.label}</span>
      </Link>
      {entry.reviewer_name && <span className="ed-review-who">{entry.reviewer_name}</span>}
    </span>
  );
  const actions = reviewActions(entry, publisher);

  const moreMenu = (
    <Menu
      label="Entry actions"
      trigger={
        <IconButton label={`More actions for this ${noun.one}`} bordered className="ed-more-btn">
          <MoreHorizontal size={16} aria-hidden />
        </IconButton>
      }
    >
      {!readOnly && (
        <MenuItem icon={<Save size={16} />} shortcut="⌘S" onClick={() => void saveNow()} disabled={conflict}>
          Save a revision
        </MenuItem>
      )}
      <MenuItem icon={<Eye size={16} />} onClick={openPreview} disabled={conflict || preview.isPending}>
        Preview
      </MenuItem>
      {session.data && isLive && canSharePreview(entry, session.data) && (
        <MenuItem icon={<Share2 size={16} />} onClick={() => setSharing(true)} disabled={conflict}>
          Share preview…
        </MenuItem>
      )}
      {session.data && canAddToRelease(entry, session.data) && (
        <MenuItem icon={<Layers size={16} />} onClick={() => void startAddToRelease()} disabled={conflict}>
          Add to release…
        </MenuItem>
      )}
      <MenuSeparator />
      <MenuItem icon={<Search size={16} />} onClick={() => showPanel('seo')}>
        SEO
      </MenuItem>
      <MenuItem icon={<History size={16} />} onClick={() => showPanel('history')}>
        History
      </MenuItem>
      <MenuItem icon={<MessageSquare size={16} />} onClick={() => showPanel('comments')}>
        Comments
      </MenuItem>
      <MenuItem icon={<Languages size={16} />} onClick={() => showPanel('language')}>
        Language
      </MenuItem>
      {(actions.sendInMore || actions.requestChanges || actions.withdraw) && <MenuSeparator />}
      {actions.sendInMore && (
        <MenuItem icon={<MessageSquareShare size={16} />} onClick={() => void startReview()} disabled={conflict}>
          Send for review…
        </MenuItem>
      )}
      {actions.approve && (
        <MenuItem icon={<CircleCheck size={16} />} onClick={() => approve.mutate()} disabled={approve.isPending || conflict}>
          Approve
        </MenuItem>
      )}
      {actions.requestChanges && (
        <MenuItem icon={<MessageSquareX size={16} />} onClick={() => setRequesting(true)}>
          Request changes…
        </MenuItem>
      )}
      {actions.withdraw && (
        <MenuItem icon={<Undo2 size={16} />} onClick={() => withdraw.mutate()} disabled={withdraw.isPending}>
          Withdraw from review
        </MenuItem>
      )}
      {entry.has_draft && !readOnly && (
        <>
          <MenuSeparator />
          <MenuItem
            icon={<Undo2 size={16} />}
            sub="Back to the live version"
            disabled={discard.isPending || conflict}
            onClick={() => setDiscarding(true)}
          >
            Discard draft changes
          </MenuItem>
        </>
      )}
      {publisher && entry.status !== 'trash' && (
        <>
          <MenuSeparator />
          <MenuItem icon={<Trash2 size={16} />} danger onClick={() => setTrashing(true)} disabled={publish.isPending}>
            Move to trash
          </MenuItem>
        </>
      )}
    </Menu>
  );

  return (
    <FormProvider {...form}>
    <EntryTextContext.Provider value={text}>
      <PageSlot name="lead">
        <div className="ed-phone-lead">
          <Link to="/entries" search={{ type: entry.type }} className="ui-ib" aria-label={`Back to ${noun.many}`}>
            <ChevronLeft size={20} aria-hidden />
          </Link>
          <span className="ed-phone-title">
            <span className="ed-phone-name">{title || 'Untitled'}</span>
            <span className="ed-save ed-save-xs">
              {saveIcon}
              <span className="ed-save-text">{saveText}</span>
            </span>
          </span>
        </div>
      </PageSlot>
      <PageSlot name="crumb">
        <span className="ed-crumb-stage">
          {stageBadge}
          {reviewBadgeEl}
        </span>
      </PageSlot>
      <PageSlot name="status">
        <span className="ed-save ed-save-top" title={status || saveText} data-tone={conflict || autosaveFailed ? 'err' : undefined}>
          {saveIcon}
          <span className="ed-save-text">{saveText}</span>
        </span>
      </PageSlot>
      <PageSlot name="action">
        <Button className="ed-focus-button" title="Focus mode" onClick={() => toggleFocusMode()} aria-pressed={focusMode}>
          <Maximize2 size={16} aria-hidden />
          <span className="ed-top-label">Focus mode</span>
        </Button>
        <Button className="ed-top-preview" title="Preview" onClick={openPreview} busy={preview.isPending} disabled={conflict}>
          <Eye size={16} aria-hidden />
          <span className="ed-top-label">Preview</span>
        </Button>
        {visualAllowed && (
          <Button className="ed-view-btn" title="Visual" aria-pressed={visual} onClick={() => chooseView(visual ? 'form' : 'visual')}>
            <MousePointerClick size={16} aria-hidden />
            <span className="ed-top-label">Visual</span>
          </Button>
        )}
        {livePreviewAllowed && !visual && (
          <Button className="ed-top-live" title="Live preview" aria-pressed={livePreview} onClick={() => setLivePreview((on) => !on)}>
            <MonitorSmartphone size={16} aria-hidden />
            <span className="ed-top-label">Live preview</span>
          </Button>
        )}
        {actions.decideButtons && (
          <>
            <Button className="ed-top-decide ed-top-request" onClick={() => setRequesting(true)}>
              Request changes
            </Button>
            <Button className="ed-top-decide" title="Approve" variant="success" onClick={() => approve.mutate()} busy={approve.isPending} disabled={conflict}>
              <CircleCheck size={16} aria-hidden />
              <span className="ed-top-label">Approve</span>
            </Button>
          </>
        )}
        {publisher ? (
          <PublishButton
            className="ed-top-publish"
            entry={entry}
            busy={publish.isPending}
            disabled={conflict}
            onPublish={primary}
            onStatus={(change) => publish.mutate(change)}
            onSchedule={() => setScheduling(true)}
            onSendForReview={() => void startReview()}
          />
        ) : !readOnly && (
          <Button variant="primary" className="ed-top-publish" onClick={() => void startReview()} disabled={conflict}>
            <MessageSquareShare size={16} aria-hidden />
            Send for review
          </Button>
        )}
        <span className="ed-phone-stage">
          {stageBadge}
          {reviewBadgeEl}
        </span>
        {moreMenu}
        {!panelOpen && (
          <IconButton label="Show side panel" className="ed-panel-open" onClick={() => togglePanel(true)}>
            <PanelRight size={16} aria-hidden />
          </IconButton>
        )}
      </PageSlot>

      <div
        ref={edRef}
        className="ed"
        data-panel={(focusMode ? focusCommentsOpen : panelOpen) ? 'open' : 'closed'}
        data-embedded={embedded || undefined}
        data-live={(paneOpen && !visual) || undefined}
        data-view={visual ? 'visual' : undefined}
        data-picked={selected !== null || undefined}
        data-focus={focusMode || undefined}
        data-focus-comments={(focusMode && focusCommentsOpen) || undefined}
        onMouseMove={() => focusMode && setFocusBar(true)}
      >
        <form className="ed-main" onSubmit={saveNow} noValidate aria-labelledby="entry-heading">
          <div className="ed-doc">
            {visual && (
              <div className="ed-visual-head">
                <h2 className="ed-visual-title">Section</h2>
                {selected === null ? (
                  <p className="ed-muted">Select a section on the page to edit its fields.</p>
                ) : (
                  <IconButton label="Close section fields" onClick={() => select(null)}>
                    <X size={16} aria-hidden />
                  </IconButton>
                )}
              </div>
            )}
            <h1 id="entry-heading" className="visually-hidden">
              Edit {noun.one}
            </h1>
            <div role="alert" id="entry-error" className="ed-error">
              {errors.root?.server?.message}
            </div>
            {peerTab && !peerDismissed && (
              <div className="ed-tabs" role="status">
                <p>This entry is also open in another tab of this browser. Saves made there will conflict with your edits here.</p>
                <button type="button" className="ed-tabs-x" onClick={() => setPeerDismissed(true)} aria-label="Dismiss this notice">
                  <X size={14} aria-hidden />
                </button>
              </div>
            )}
            {session.data && (
              <RestoreDraftNotice
                userId={session.data.id}
                entry={entry}
                customFields={customFields}
                form={form}
                onRestore={(changes, comments) => {
                  applyRestore(form, changes);
                  const { body } = changes;
                  if (body) setRestoredBody((prev) => ({ body, count: (prev?.count ?? 0) + 1 }));
                  if (comments) {
                    commentDrafts.restore(entry.id, comments);
                    if (comments.thread) setCommentDraft(comments.thread.anchor);
                  }
                }}
              />
            )}
            {entry.review_state === 'changes_requested' && entry.review_note && (
              <section className="ed-review-note" aria-labelledby="review-note-title">
                <h2 id="review-note-title">Changes requested{entry.reviewer_name ? ` by ${entry.reviewer_name}` : ''}</h2>
                <p>{entry.review_note}</p>
              </section>
            )}
            {readOnly && editor && <p className="ed-muted ed-note">{SAVE_REFUSED}</p>}
            {!readOnly && <WritingBrief text={site.data?.writing_brief} />}
            <ScheduledChange
              entry={entry}
              timeZone={timeZone}
              timeZoneLabel={timeZoneLabel}
              busy={publish.isPending}
              disabled={conflict}
              {...(publisher && { onSchedule: () => setScheduling(true), onCancel: () => setCancellingSchedule(true) })}
            />
            <textarea
              id="title"
              className="ed-title"
              {...text}
              rows={1}
              placeholder="Title"
              aria-label="Title"
              readOnly={readOnly}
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
              readOnly={readOnly}
              slugHelp={slugFollows ? 'Follows the title until you edit it.' : 'Part of the page address.'}
              onSlugEdit={() => setSlugFollows(false)}
              onSchedule={publisher && canSchedule(entry) ? () => setScheduling(true) : undefined}
              canPickTags={session.data ? canPickTags(session.data) : false}
              onCoverPick={setPickedCover}
              customFields={customFields}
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
              key={restoredBody?.count ?? 0}
              ref={bodyEditorRef}
              initial={restoredBody?.body ?? (entry.body as EntryFormValues['body'])}
              language={{ code: entry.lang, direction: text.dir }}
              defaultLanguage={site.data?.languages[0]}
              labelledBy="body-label"
              onChange={(next) => setValue('body', next, { shouldDirty: true })}
              onOutlineChange={(next) => setOutline((prev) => (sameOutline(prev, next) ? prev : next))}
              onHistoryChange={(undo, redo) => {
                setUndoable(undo);
                setRedoable(redo);
              }}
              marks={marks}
              activeMark={activeThread}
              onComment={editor ? () => void startComment() : undefined}
              onMarkSelect={(id) => {
                setActiveThread(id);
                showPanel('comments');
              }}
              editable={!readOnly}
              selected={selected}
              onSelect={select}
              // A closed preview's draft expires, and its samples with it.
              previewUrl={paneOpen ? previewUrl : null}
              drawn={drawn}
              onThumbVisible={thumbVisible}
              loadPreviewUrl={
                livePreviewAllowed
                  ? async () => {
                      // Revision 0 never replaces a draft a pane has already sent.
                      return (await sendLivePreview(entry.id, samplePreviewInput(entry), 0)).url;
                    }
                  : undefined
              }
            />
            <LinkCard entryId={entry.id} dir={text.dir ?? 'ltr'} />
            <p className="visually-hidden" aria-live="polite">
              {saving ? 'Saving…' : isDirty ? '' : status}
            </p>
            <p className="visually-hidden" aria-live="polite">
              {announcement}
            </p>
            {!versioned && <p className="ed-muted ed-note">Autosave is off until the server tracks entry versions. Ctrl+S (⌘S) saves.</p>}
          </div>
        </form>

        {paneOpen && (
          <FieldsResizer
            value={fieldsShown}
            min={minFieldsFor(edWidth)}
            fieldsOnRight={visual}
            onChange={(percent) => {
              setFieldsWidth(percent);
              writeFieldsWidth(percent);
            }}
            onReset={() => {
              setFieldsWidth(null);
              writeFieldsWidth(null);
            }}
          />
        )}

        {paneOpen && (
          <LivePreview
            entryId={entry.id}
            changes={changes}
            read={readInput}
            onClose={() => (visual ? chooseView('form') : setLivePreview(false))}
            editable={!readOnly}
            onLiveEdit={(command, anchor) => {
              // The popover holds unsaved text for one field, so nothing on
              // the page may replace it or change the body until it closes.
              if (shortOpen && visual) return false;
              if (visual && anchor && command.type === 'select' && command.key !== null && command.field !== undefined) {
                const { key, field } = command;
                const value = bodyEditorRef.current?.readShort(key, field);
                if (value) {
                  setShortEdit((last) => ({ opened: (last?.opened ?? 0) + 1, key, field, value, anchor }));
                  setShortOpen(true);
                  return true;
                }
              }
              // Visual mode shows only the selected card, so it has to be
              // shown before the command can focus a field in it.
              const before = selected;
              if (visual && command.type === 'select' && command.key !== null) flushSync(() => setSelected(command.key));
              const done = bodyEditorRef.current?.liveEdit(command) ?? false;
              if (!done && visual && command.type === 'select') setSelected(before);
              return done;
            }}
            selected={selected}
            onSelect={select}
            body={body}
            visual={visual}
            typing={{
              allowed: visual && !shortOpen,
              read: (key, field) => bodyEditorRef.current?.readText(key, field) ?? null,
              write: (key, field, text, group) => bodyEditorRef.current?.writeText(key, field, text, group) ?? null,
            }}
            history={visual ? { undo: undoable, redo: redoable, step: (step) => bodyEditorRef.current?.stepHistory(step) } : null}
            onDrawn={(url, input) => {
              setPreviewUrl(url);
              onDrawn(url, input);
            }}
          />
        )}
        {shortEdit && (
          <ShortFieldPopover
            edit={shortEdit}
            open={shortOpen && visual}
            onSave={(patch) => {
              const written = bodyEditorRef.current?.writeShort(shortEdit.key, shortEdit.field, patch) ?? false;
              if (written) setShortOpen(false);
              return written;
            }}
            onClose={() => setShortOpen(false)}
            returnFocus={() => edRef.current?.querySelector<HTMLElement>('.ed-live-frame') ?? null}
          />
        )}

        <SidePanel
          entry={entry}
          readOnly={readOnly}
          editReadOnly={!editor}
          pickedCover={pickedCover}
          tab={tab}
          onTab={setTab}
          open={focusMode ? focusCommentsOpen : panelOpen}
          focusMode={focusMode}
          sheet={sheet}
          onClose={() => {
            if (focusMode) setFocusCommentsOpen(false);
            setSheet(false);
            if (!focusMode && !window.matchMedia(PHONE).matches) togglePanel(false);
          }}
          title={title}
          body={body}
          slug={slug}
          excerpt={excerpt}
          fields={fields}
          dirty={isDirty}
          outline={outline}
          onOutlineSelect={(heading) => {
            // The phone sheet covers the body.
            flushSync(() => setSheet(false));
            bodyEditorRef.current?.focusHeading(heading);
          }}
          onRestored={(fresh) => reload(fresh)}
          activeThread={activeThread}
          onThreadSelect={selectThread}
          onAnnounce={setAnnouncement}
          onBeforeTranslate={flush}
          onMarkUpToDate={() => alignTranslation.mutate()}
          markingUpToDate={alignTranslation.isPending || conflict}
        />

        {focusMode && <div className="ed-focus-bar" data-visible={focusBar || undefined} onMouseLeave={() => setFocusBar(false)}>
          <span role="status">{saveText}</span>
          <span>{wordCount([title, body])} words</span>
          <Button size="sm" onClick={() => toggleFocusMode(false)}>Exit focus</Button>
        </div>}

        <div className="ed-phone-bar">
          <Button size="lg" onClick={openPreview} busy={preview.isPending} disabled={conflict}>
            <Eye size={16} aria-hidden />
            Preview
          </Button>
          {publisher ? (
            <Button
              size="lg"
              variant="primary"
              className="ed-phone-primary"
              onClick={primary}
              busy={publish.isPending}
              disabled={conflict || (entry.status === 'published' && !entry.has_draft)}
            >
              {entry.status === 'published' ? 'Publish changes' : entry.status === 'scheduled' ? 'Publish now' : 'Publish'}
            </Button>
          ) : !readOnly && (
            <Button size="lg" variant="primary" className="ed-phone-primary" onClick={() => void startReview()} disabled={conflict}>
              Send for review
            </Button>
          )}
        </div>
      </div>

      {publisher && (
        <ScheduleDialog
          key={`${entry.publish_at ?? ''}:${entry.draft_publish_at ?? ''}:${String(scheduling)}`}
          open={scheduling}
          onOpenChange={setScheduling}
          entry={entry}
          busy={publish.isPending}
          onSchedule={(publishAt) => publish.mutate({ status: 'scheduled', publishAt })}
          timeZone={timeZone}
          timeZoneLabel={timeZonePhrase}
        />
      )}

      <SendForReviewDialog
        open={sending}
        onOpenChange={setSending}
        current={entry.reviewer_id && entry.reviewer_name ? { id: entry.reviewer_id, name: entry.reviewer_name } : null}
        onSend={sendForReview}
      />
      <RequestChangesDialog open={requesting} onOpenChange={setRequesting} onSend={sendChanges} />
      <SharePreviewDialog entryId={entry.id} open={sharing} onOpenChange={setSharing} />
      <AddToReleaseDialog entryId={entry.id} title={entry.title} mayPublish={publisher} open={releasing} onOpenChange={setReleasing} />
      <NewCommentDialog
        entryId={entry.id}
        anchor={commentDraft}
        onOpenChange={(open) => {
          if (!open) {
            setCommentDraft(null);
            commentDrafts.clearThread(entry.id);
          }
        }}
        onPost={postComment}
      />

      <Dialog
        open={cancellingSchedule}
        onOpenChange={(open) => { if (!publish.isPending) setCancellingSchedule(open); }}
        size="sm"
        role="alertdialog"
        title="Cancel scheduled changes?"
        description="The published version will stay live. Your changes will stay saved as a draft, without a publication time."
        footer={
          <>
            <Button onClick={() => setCancellingSchedule(false)} busy={publish.isPending}>Keep schedule</Button>
            <Button onClick={() => publish.mutate('cancel-schedule')} busy={publish.isPending} disabled={conflict}>
              {publish.isPending ? 'Cancelling…' : 'Cancel schedule'}
            </Button>
          </>
        }
      />

      <TrashDialog
        open={trashing}
        entries={[entry]}
        onCancel={() => setTrashing(false)}
        onConfirm={() => {
          setTrashing(false);
          publish.mutate({ status: 'trash' });
        }}
      />

      <Dialog
        open={discarding}
        onOpenChange={(open) => { if (!discard.isPending) setDiscarding(open); }}
        size="sm"
        role="alertdialog"
        title="Discard draft changes?"
        description="The published version will stay live. Your saved draft and any unsaved edits will be discarded. This cannot be undone."
        footer={
          <>
            <Button onClick={() => setDiscarding(false)} busy={discard.isPending}>Keep editing</Button>
            <Button variant="danger" onClick={() => discard.mutate()} busy={discard.isPending} disabled={conflict}>
              {discard.isPending ? 'Discarding…' : 'Discard draft changes'}
            </Button>
          </>
        }
      />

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
    </EntryTextContext.Provider>
    </FormProvider>
  );
}

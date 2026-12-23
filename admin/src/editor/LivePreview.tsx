import { Redo2, Undo2, X } from 'lucide-react';
import { useEffect, useEffectEvent, useRef, useState } from 'react';
import { ApiError, errorText } from '../api';
import type { EntryInput } from '../entries';
import { sendLivePreview } from '../preview';
import { IconButton } from '../ui/Button';
import type { PopoverAnchor } from '../ui/Overlay';
import { Switch } from '../ui/Choice';
import { focusModeEscapeOwned } from './focus-mode';
import { editTextMessage, type FrameRect, frameOrigin, frameSrc, historyStep, type HistoryStep, newToken, parseFrameMessage, reloadMessage, selectMessage, setTextMessage } from './liveEditProtocol';
import { createReloader, createSender } from './livePreviewSync';
import { pageTexts, rebased } from './page-text';
import type { LiveEditCommand, SectionLayerHandle } from './SectionEditor';
import type { Json } from './sections';
import { swapKey, swapMessage } from './sectionSwap';

const PREVIEW_WIDTHS = [
  { key: 'desktop', label: 'Desktop', px: 1280 },
  { key: 'tablet', label: 'Tablet', px: 768 },
  { key: 'phone', label: 'Phone', px: 390 },
] as const;

type Width = (typeof PREVIEW_WIDTHS)[number]['key'];

const SEND_DELAY_MS = 1000;
// How often the frame reloads with nothing typed, so a session that ended in
// another tab shows the sign-in prompt instead of the last draft.
const RECHECK_MS = 15_000;

// The draft expires on the server 30 minutes after its last send. While the pane
// is open it sends again well before that, even when nothing was typed.
const KEEPALIVE_MS = 5 * 60_000;

const RELOAD_RETRY_MS = 600;
const RELOAD_TRIES = 4;

// Below this window width a click on the page opens the field in the form
// instead of typing in place.
const NO_TYPING = '(width < 600px)';
// A reload put off while an editor typed on the page waits this long after,
// so the press that ended the typing can start it in another field.
const RELOAD_AFTER_TYPING_MS = 500;
// How long a page told to stop typing may still send text it already had.
const STOPPED_TYPING_MS = 3000;

export type PageTyping = {
  // Whether a click on a text field of the page may start typing there.
  allowed: boolean;
  read: SectionLayerHandle['readText'];
  write: SectionLayerHandle['writeText'];
};

// The body editor's undo history: whether it has a step each way, and taking one.
export type PageHistory = { undo: boolean; redo: boolean; step: (step: HistoryStep) => void };

function sectionTexts(body: readonly Json[]): Map<string, Map<string, string>> {
  const out = new Map<string, Map<string, string>>();
  for (const block of body) if (typeof block._key === 'string') out.set(block._key, pageTexts(block));
  return out;
}

// The framed page may run scripts but must not reach the admin. With the site
// on another origin, the same-origin flag lets the theme load its fonts and
// modules from that origin; on the admin's own origin it would let the page
// lift its own sandbox, so it is left off there.
export function frameSandbox(url: string, adminOrigin: string): string {
  return new URL(url, adminOrigin).origin === adminOrigin ? 'allow-scripts' : 'allow-scripts allow-same-origin';
}

// Whether the server turned the draft itself down, as opposed to a failure
// that sending the same draft again may get past.
function refused(error: unknown): boolean {
  return error instanceof ApiError && error.status >= 400 && error.status < 500 && error.status !== 408 && error.status !== 429;
}

// A rect in the frame's viewport as one in the window, cut to the part of the
// frame the pane shows. The frame is scaled as a whole, so its own coordinates
// are scale times larger than what the window shows.
function windowRect(frame: HTMLIFrameElement, rect: FrameRect, scale: number): DOMRect {
  const at = frame.getBoundingClientRect();
  const pane = frame.parentElement?.getBoundingClientRect() ?? at;
  const x = (v: number) => Math.min(Math.max(at.left + v * scale, pane.left), pane.right);
  const y = (v: number) => Math.min(Math.max(at.top + v * scale, pane.top), pane.bottom);
  const [left, top] = [x(rect.x), y(rect.y)];
  return new DOMRect(left, top, x(rect.x + rect.width) - left, y(rect.y + rect.height) - top);
}

export function LivePreview({
  entryId,
  read,
  changes,
  onClose,
  editable,
  onLiveEdit,
  selected,
  onSelect,
  onDrawn,
  body,
  typing,
  history = null,
  visual = false,
}: {
  entryId: string;
  // The fields to draw, or null while the form has an error.
  read: () => EntryInput | null;
  // Goes up on every edit.
  changes: number;
  onClose: () => void;
  // Whether the caller may edit the body; without it the page gets no edit layer.
  editable: boolean;
  // Runs a select or action from the page; false when the body has no such section.
  // anchor is where the clicked field sits in the window, for a popover beside it.
  onLiveEdit: (command: LiveEditCommand, anchor: PopoverAnchor | null) => boolean;
  // The selected section's _key. The editor keeps it, so it outlives the pane.
  selected: string | null;
  onSelect: (key: string | null) => void;
  // The draft's address and the fields the server now draws there, after every
  // accepted send; the section picker and the card thumbnails draw under it.
  onDrawn: (url: string, input: EntryInput) => void;
  // The body in the form, valid or not; its texts show on the page as they change.
  body: readonly Json[];
  typing: PageTyping;
  // Visual draws the desktop page at the canvas width rather than the fixed one.
  visual?: boolean;
  // Null where the pane offers no undo: outside Visual, whose hidden body editor
  // can't take the shortcut itself, or for a caller who may not edit the body.
  history?: PageHistory | null;
}) {
  const [width, setWidth] = useState<Width>(() => (window.matchMedia('(width < 768px)').matches ? 'phone' : 'desktop'));
  const [url, setUrl] = useState<string | null>(null);
  // The token in the frame's address. Every address the pane assigns gets a new one.
  const [token, setToken] = useState('');
  // The token frame messages must carry, or null after the frame loaded a
  // page the pane did not ask for, until the pane assigns a new address.
  const acceptedRef = useRef<string | null>(null);
  // Whether the frame's next load is one the pane started.
  const expectLoadRef = useRef(false);
  // Whether the document now in the frame sent a message with the token; the
  // pane tells the frame nothing before that.
  const provenRef = useRef(false);
  // The field being typed in on the page, the only one an input message may
  // change. session names the click that started it and is in every message of
  // this typing; n is the last message seen; text is what the form holds; page
  // is the last whole text the page typed in. step is the n of the last undo or
  // redo from the page: each input that cannot have seen its answer is the
  // change since page, made to the text the form holds. stopped is there once
  // the page was told to stop: what it typed before that is still on its way.
  const typingRef = useRef<{ key: string; field: string; session: string; n: number; text: string; page: string; step?: { n: number }; stopped?: true } | null>(null);
  // Whether a reload waits for the typing to end.
  const reloadOwedRef = useRef(false);
  const stopTimerRef = useRef<number | undefined>(undefined);
  // Goes up when typing ends with a reload waiting.
  const [typingEnds, setTypingEnds] = useState(0);
  const forgetTyping = () => {
    typingRef.current = null;
    reloadOwedRef.current = false;
  };
  const assignToken = () => {
    forgetTyping();
    const next = newToken();
    acceptedRef.current = next;
    provenRef.current = false;
    expectLoadRef.current = true;
    setToken(next);
  };
  const [state, setState] = useState<{ pending: boolean; error: unknown }>({ pending: false, error: null });
  const [formInvalid, setFormInvalid] = useState(false);
  const frameRef = useRef<HTMLIFrameElement>(null);
  const scrollRef = useRef<HTMLDivElement>(null);
  const scaleRef = useRef(1);
  const urlRef = useRef<string | null>(null);
  const loadedRef = useRef(false);
  const reloadAfterLoadRef = useRef(false);
  // What the keepalive renews while the form has an error: the newest draft
  // handed to the sender, sent or still queued, until the server refuses it.
  const lastSubmittedRef = useRef<EntryInput | null>(null);
  // The newest draft the server accepted.
  const lastAcceptedRef = useRef<EntryInput | null>(null);

  const reloaderRef = useRef<ReturnType<typeof createReloader> | null>(null);
  const senderRef = useRef<ReturnType<typeof createSender<EntryInput, { url: string }>> | null>(null);

  // The first draft goes at once; later ones wait for typing to pause.
  const sent = useRef(false);

  const [edit, setEdit] = useState(true);
  const editing = editable && edit;
  const selectedRef = useRef(selected);
  const frameTarget = (): { frame: Window; origin: string } | null => {
    const url = urlRef.current;
    const frame = frameRef.current?.contentWindow;
    if (!url || !frame) return null;
    // An opaque frame has no origin postMessage can name, so only "*" reaches
    // it; the token and source checks keep other senders out of both sides.
    const origin = frameOrigin(url, frameSandbox(url, window.location.origin));
    return { frame, origin: origin === 'null' ? '*' : origin };
  };
  const postToFrame = (message: Record<string, unknown>): boolean => {
    const target = frameTarget();
    if (!target || !provenRef.current) return false;
    target.frame.postMessage(message, target.origin);
    return true;
  };
  const tellFrame = useEffectEvent(() => {
    postToFrame(selectMessage(editing ? selectedRef.current : null, editing));
  });
  useEffect(() => {
    selectedRef.current = selected;
    const now = typingRef.current;
    if (now && !now.stopped && (!editing || now.key !== selected)) endTyping();
    tellFrame();
  }, [editing, selected]);
  // Enter on the page moves focus into the form, so Escape there clears the
  // page's selection, unless a dialog, menu or control already took the key.
  const clearSelection = useEffectEvent((event: KeyboardEvent) => {
    if (event.key !== 'Escape' || !editing || selectedRef.current === null || focusModeEscapeOwned(event)) return;
    event.preventDefault();
    selectedRef.current = null;
    tellFrame();
    onSelect(null);
  });
  useEffect(() => {
    window.addEventListener('keydown', clearSelection);
    return () => window.removeEventListener('keydown', clearSelection);
  }, []);
  const endTypingIfNarrow = useEffectEvent(() => {
    const now = typingRef.current;
    if (!now || now.stopped || !window.matchMedia(NO_TYPING).matches) return;
    if (postToFrame(setTextMessage(now.key, now.field, typing.read(now.key, now.field) ?? now.text))) {
      now.stopped = true;
      window.clearTimeout(stopTimerRef.current);
      stopTimerRef.current = window.setTimeout(() => {
        if (typingRef.current === now) endTyping();
      }, STOPPED_TYPING_MS);
    } else endTyping();
  });
  useEffect(() => {
    const query = window.matchMedia(NO_TYPING);
    const changed = () => endTypingIfNarrow();
    query.addEventListener('change', changed);
    return () => {
      query.removeEventListener('change', changed);
      window.clearTimeout(stopTimerRef.current);
    };
  }, []);
  const stepHistory = (step: HistoryStep) => {
    history?.step(step);
    const now = typingRef.current;
    const text = now && typing.read(now.key, now.field);
    if (!now || text === null || text === now.text) return;
    // Pressed outside the page, so typing there is over; input still on its way
    // was typed on the text this step just replaced.
    endTyping();
    postToFrame(setTextMessage(now.key, now.field, text));
  };
  const historyKey = useEffectEvent((event: KeyboardEvent) => {
    const step = historyStep(event);
    if (!step || !history || event.defaultPrevented) return;
    // A form field or other editable control keeps its own undo, and a dialog covers the page.
    if (event.target instanceof Element && event.target.closest('input, textarea, [role="dialog"], [role="alertdialog"]')) return;
    if (event.target instanceof HTMLElement && event.target.isContentEditable) return;
    event.preventDefault();
    stepHistory(step);
  });
  useEffect(() => {
    window.addEventListener('keydown', historyKey);
    return () => window.removeEventListener('keydown', historyKey);
  }, []);
  const fromFrame = useEffectEvent((event: MessageEvent) => {
    const url = urlRef.current;
    const source = frameRef.current?.contentWindow ?? null;
    if (!url) return;
    const message = parseFrameMessage(event, { origin: frameOrigin(url, frameSandbox(url, window.location.origin)), source, token: acceptedRef.current });
    if (!message) return;
    if (message.type === 'reload-ack') {
      // The document reloads in place, and the new one must prove itself again.
      forgetTyping();
      provenRef.current = false;
      expectLoadRef.current = true;
      reloaderRef.current?.ack();
      return;
    }
    if (message.type === 'leaving') {
      forgetTyping();
      provenRef.current = false;
      return;
    }
    provenRef.current = true;
    if (message.type === 'ready') {
      tellFrame();
      // A page that just loaded shows the server's draft, which can be older than the form.
      showTexts(sectionTexts(lastAcceptedRef.current?.body ?? []));
      return;
    }
    if (message.type === 'swap-failed') {
      requestReload();
      return;
    }
    if (message.type === 'history') {
      if (!editing || !typing.allowed) return;
      const { step, from } = message;
      const now = typingRef.current;
      if (!from || now?.session !== from.session) {
        stepHistory(step);
        return;
      }
      history?.step(step);
      now.n = from.n;
      now.page = from.text;
      now.text = typing.read(now.key, now.field) ?? from.text;
      now.step = { n: from.n };
      postToFrame(setTextMessage(now.key, now.field, now.text, now));
      return;
    }
    if (message.type === 'input' || message.type === 'edit-end') {
      const { key, field, session } = message;
      const now = typingRef.current;
      if (!now || (!editing && !now.stopped) || now.session !== session || now.key !== key || now.field !== field) return;
      if (message.type === 'edit-end') {
        endTyping();
        // An undo in the form can come just before the page says it is done.
        const current = typing.read(key, field);
        if (current !== null && (now.stopped || current !== now.text)) postToFrame(setTextMessage(key, field, current));
        return;
      }
      now.n = message.n;
      const unseen = now.step && message.seen < now.step.n;
      const text = unseen ? rebased(now.page, message.text, now.text) : message.text;
      now.page = message.text;
      // What is typed after a step is an undo step of its own.
      now.text = typing.write(key, field, text, `${session}:${now.step?.n ?? 0}`) ?? text;
      // An unseen step is answered even when the texts agree, so the page's next input counts as typed on it.
      if (unseen || now.text !== message.text) postToFrame(setTextMessage(key, field, now.text, now));
      return;
    }
    if (editing && typing.allowed && message.type === 'select' && message.key !== null && message.field !== undefined && message.session !== undefined && !window.matchMedia(NO_TYPING).matches) {
      const { key, field, session } = message;
      // Quick clicks on one field are one click, already answered.
      if (typingRef.current?.session === session) return;
      const text = typing.read(key, field);
      if (text !== null) {
        selectedRef.current = key;
        tellFrame();
        onSelect(key);
        typingRef.current = { key, field, session, n: 0, text, page: text };
        postToFrame(editTextMessage(key, field, text, session));
        return;
      }
    }
    const frame = frameRef.current;
    const rect = message.type === 'select' ? message.rect : undefined;
    const anchor: PopoverAnchor | null = frame && rect ? { getBoundingClientRect: () => windowRect(frame, rect, scaleRef.current) } : null;
    if (!editing || !onLiveEdit(message, anchor)) return;
    if (message.type === 'select') {
      selectedRef.current = message.key;
      tellFrame();
      onSelect(message.key);
    }
  });

  // Shows on the page each text that differs from what it was, without a
  // request. The field typed in on the page already shows its own.
  const shownTexts = useRef<Map<string, Map<string, string>> | null>(null);
  const showTexts = (before: Map<string, Map<string, string>> | null) => {
    const now = sectionTexts(body);
    shownTexts.current = now;
    for (const [key, fields] of now) {
      const was = before?.get(key);
      if (!was) continue;
      for (const field of new Set([...was.keys(), ...fields.keys()])) {
        const text = fields.get(field) ?? '';
        const typed = typingRef.current?.key === key && typingRef.current.field === field;
        if (!typed && text !== (was.get(field) ?? '')) postToFrame(setTextMessage(key, field, text));
      }
    }
  };
  const showChangedTexts = useEffectEvent(() => showTexts(shownTexts.current));
  useEffect(() => showChangedTexts(), [body]);

  const reportDrawn = useEffectEvent((url: string, input: EntryInput) => onDrawn(url, input));

  // Loads the frame again from a new address with a new token.
  const hardReload = () => {
    if (frameRef.current && urlRef.current) assignToken();
  };
  // A frame whose token was dropped reloads from a new address: reloading in
  // place would keep the old token. A reload would end typing on the page, so
  // it waits until the editor is done there.
  const requestReload = () => {
    if (typingRef.current) {
      reloadOwedRef.current = true;
      return;
    }
    loadedRef.current = false;
    if (acceptedRef.current === null) hardReload();
    else reloaderRef.current?.request();
  };
  const endTyping = () => {
    typingRef.current = null;
    if (reloadOwedRef.current) setTypingEnds((n) => n + 1);
  };
  const reloadIfOwed = useEffectEvent(() => {
    if (!reloadOwedRef.current || typingRef.current) return;
    reloadOwedRef.current = false;
    requestReload();
  });
  useEffect(() => {
    if (typingEnds === 0) return;
    const timer = window.setTimeout(reloadIfOwed, RELOAD_AFTER_TYPING_MS);
    return () => window.clearTimeout(timer);
  }, [typingEnds]);

  useEffect(() => {
    const reloader = createReloader({
      post: () => {
        const target = frameTarget();
        target?.frame.postMessage(reloadMessage(), target.origin);
      },
      hardReload,
      retryMs: RELOAD_RETRY_MS,
      maxTries: RELOAD_TRIES,
    });
    reloaderRef.current = reloader;
    const onMessage = (event: MessageEvent) => fromFrame(event);
    window.addEventListener('message', onMessage);
    const sender = createSender<EntryInput, { url: string }>({
      send: (input, revision) => sendLivePreview(entryId, input, revision),
      onStart: () => setState((prev) => ({ ...prev, pending: true })),
      onSuccess: (preview, input) => {
        const shown = lastAcceptedRef.current;
        lastAcceptedRef.current = input;
        setState({ pending: false, error: null });
        reportDrawn(preview.url, input);
        const key = shown && preview.url === urlRef.current && loadedRef.current ? swapKey(shown, input) : null;
        if (key !== null && postToFrame(swapMessage(key))) return;
        if (preview.url !== urlRef.current) {
          urlRef.current = preview.url;
          loadedRef.current = false;
          assignToken();
          setUrl(preview.url);
        } else if (loadedRef.current) {
          requestReload();
        } else {
          // Still loading: the document may have been fetched before this draft arrived.
          reloadAfterLoadRef.current = true;
        }
      },
      onError: (error, input) => {
        // A refused draft will be refused again, so the keepalive falls back to
        // the last accepted one, unless a newer draft is already queued.
        if (refused(error) && lastSubmittedRef.current === input) lastSubmittedRef.current = lastAcceptedRef.current;
        setState({ pending: false, error });
      },
    });
    senderRef.current = sender;
    return () => {
      window.removeEventListener('message', onMessage);
      reloader.cancel();
      sender.dispose();
      senderRef.current = null;
      reloaderRef.current = null;
      sent.current = false;
    };
  }, [entryId]);

  const submit = (input: EntryInput) => {
    lastSubmittedRef.current = input;
    senderRef.current?.submit(input);
  };
  const readDraft = () => {
    const input = read();
    setFormInvalid(input === null);
    return input;
  };
  const sendNow = useEffectEvent(() => {
    const input = readDraft();
    if (input) submit(input);
  });
  useEffect(() => {
    if (!sent.current) {
      sent.current = true;
      sendNow();
      return;
    }
    const timer = window.setTimeout(sendNow, SEND_DELAY_MS);
    return () => window.clearTimeout(timer);
  }, [changes]);

  // Sends the current fields again so the draft does not expire. While the
  // form has an error it renews the newest valid draft submitted, even one
  // still in flight, so an older one never goes out after it; once the server
  // refuses that draft, it renews the last one the server accepted.
  const keepAlive = useEffectEvent(() => {
    const input = readDraft() ?? lastSubmittedRef.current;
    if (input) submit(input);
  });
  useEffect(() => {
    const timer = window.setInterval(keepAlive, KEEPALIVE_MS);
    return () => window.clearInterval(timer);
  }, []);

  // Reloads the frame now and then, so a session that ended in another tab
  // shows the sign-in prompt instead of the last draft, and a frame that
  // failed to load tries again.
  useEffect(() => {
    if (!url) return;
    const timer = window.setInterval(requestReload, RECHECK_MS);
    return () => window.clearInterval(timer);
  }, [url]);

  const onFrameLoad = () => {
    // A load the pane did not start is a page the frame navigated to, such as
    // an outside page behind a link: the token it would need is dropped.
    if (!expectLoadRef.current) {
      forgetTyping();
      acceptedRef.current = null;
      provenRef.current = false;
    }
    expectLoadRef.current = false;
    loadedRef.current = true;
    if (reloadAfterLoadRef.current) {
      reloadAfterLoadRef.current = false;
      requestReload();
    }
  };

  const failed = state.error !== null;

  const px = PREVIEW_WIDTHS.find((w) => w.key === width)?.px ?? 1280;
  useEffect(() => {
    const scroll = scrollRef.current;
    if (!scroll || typeof ResizeObserver === 'undefined') return;
    // Visual's desktop canvas already takes the width left for it, as the page
    // does in a window; the fixed desktop width is the form preview's.
    if (width === 'desktop' && visual) return;
    const fit = () => {
      const scale = scroll.clientWidth > 0 ? Math.min(1, scroll.clientWidth / px) : 1;
      scaleRef.current = scale;
      scroll.style.setProperty('--ed-live-scale', String(scale));
      scroll.style.setProperty('--ed-live-frame-height', `${100 / scale}%`);
    };
    const observer = new ResizeObserver(fit);
    observer.observe(scroll);
    scroll.dataset.scaling = 'true';
    fit();
    return () => {
      observer.disconnect();
      scaleRef.current = 1;
      delete scroll.dataset.scaling;
      scroll.style.removeProperty('--ed-live-scale');
      scroll.style.removeProperty('--ed-live-frame-height');
    };
  }, [px, width, visual]);

  return (
    <section className="ed-live" aria-labelledby="live-preview-title">
      <header className="ed-live-bar">
        <h2 id="live-preview-title" className="ed-live-title">
          Preview
        </h2>
        {editable && (
          <Switch checked={edit} onCheckedChange={setEdit}>
            Edit
          </Switch>
        )}
        {history && (
          <div className="ed-live-history" role="group" aria-label="History">
            <IconButton label="Undo" title="Undo" aria-keyshortcuts="Control+Z Meta+Z" aria-disabled={!history.undo} onClick={() => stepHistory('undo')}>
              <Undo2 size={16} aria-hidden />
            </IconButton>
            <IconButton label="Redo" title="Redo" aria-keyshortcuts="Control+Shift+Z Meta+Shift+Z" aria-disabled={!history.redo} onClick={() => stepHistory('redo')}>
              <Redo2 size={16} aria-hidden />
            </IconButton>
          </div>
        )}
        <div className="ed-live-widths" role="group" aria-label="Preview width">
          {PREVIEW_WIDTHS.map((w) => (
            <button key={w.key} type="button" className="ed-live-width" aria-pressed={width === w.key} onClick={() => setWidth(w.key)}>
              {w.label}
            </button>
          ))}
        </div>
        <span className="ed-live-state" role="status">
          {formInvalid
            ? `Preview paused: fix invalid fields.${url ? ' The frame may not include your latest edits.' : ''}`
            : failed
              ? `Not updated: ${errorText(state.error)}`
              : state.pending
                ? 'Updating…'
                : ''}
        </span>
        <IconButton label="Close preview" onClick={onClose}>
          <X size={16} aria-hidden />
        </IconButton>
      </header>
      <div ref={scrollRef} className="ed-live-scroll">
        {url ? (
          <div className="ed-live-scale">
            <iframe
              ref={frameRef}
              className="ed-live-frame"
              data-width={width}
              title={`Preview at ${px} px wide`}
              src={frameSrc(url, window.location.origin, token)}
              onLoad={onFrameLoad}
              sandbox={frameSandbox(url, window.location.origin)}
              referrerPolicy="no-referrer"
            />
          </div>
        ) : (
          <p className="ed-muted ed-live-empty">{formInvalid ? 'Fix invalid fields to draw the preview.' : failed ? 'The preview could not be drawn.' : 'Drawing the preview…'}</p>
        )}
      </div>
    </section>
  );
}

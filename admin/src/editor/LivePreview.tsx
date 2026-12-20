import { X } from 'lucide-react';
import { useEffect, useEffectEvent, useRef, useState } from 'react';
import { ApiError, errorText } from '../api';
import type { EntryInput } from '../entries';
import { sendLivePreview } from '../preview';
import { IconButton } from '../ui/Button';
import { createReloader, createSender } from './livePreviewSync';

const PREVIEW_WIDTHS = [
  { key: 'desktop', label: 'Desktop', px: 1280 },
  { key: 'tablet', label: 'Tablet', px: 768 },
  { key: 'phone', label: 'Phone', px: 390 },
] as const;

type Width = (typeof PREVIEW_WIDTHS)[number]['key'];

// How long typing must pause before the draft goes out.
const SEND_DELAY_MS = 1000;
// How often the frame reloads with nothing typed, so a session that ended in
// another tab shows the sign-in prompt instead of the last draft.
const RECHECK_MS = 15_000;

// The draft expires on the server 30 minutes after its last send. While the pane
// is open it sends again well before that, even when nothing was typed.
const KEEPALIVE_MS = 5 * 60_000;

const RELOAD_MESSAGE = 'sill:live-preview:reload';
const ACK_MESSAGE = 'sill:live-preview:ack';
// The pane repeats a reload request this often, up to RELOAD_TRIES times, then
// reloads the frame itself.
const RELOAD_RETRY_MS = 600;
const RELOAD_TRIES = 4;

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

export function LivePreview({
  entryId,
  read,
  changes,
  onClose,
}: {
  entryId: string;
  // The fields to draw, or null while the form has an error.
  read: () => EntryInput | null;
  // Goes up on every edit.
  changes: number;
  onClose: () => void;
}) {
  // A phone opens at the phone width; anything wider starts with the desktop layout.
  const [width, setWidth] = useState<Width>(() => (window.matchMedia('(width < 768px)').matches ? 'phone' : 'desktop'));
  const [url, setUrl] = useState<string | null>(null);
  const [state, setState] = useState<{ pending: boolean; error: unknown }>({ pending: false, error: null });
  const frameRef = useRef<HTMLIFrameElement>(null);
  const urlRef = useRef<string | null>(null);
  // Whether the frame has finished loading, and whether a draft arrived while it was still loading.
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

  useEffect(() => {
    const reloader = createReloader({
      post: () => frameRef.current?.contentWindow?.postMessage(RELOAD_MESSAGE, '*'),
      hardReload: () => {
        if (frameRef.current && urlRef.current) frameRef.current.setAttribute('src', urlRef.current);
      },
      retryMs: RELOAD_RETRY_MS,
      maxTries: RELOAD_TRIES,
    });
    reloaderRef.current = reloader;
    const onMessage = (event: MessageEvent) => {
      if (event.data === ACK_MESSAGE && event.source === frameRef.current?.contentWindow) reloader.ack();
    };
    window.addEventListener('message', onMessage);
    const sender = createSender<EntryInput, { url: string }>({
      send: (input, revision) => sendLivePreview(entryId, input, revision),
      onStart: () => setState((prev) => ({ ...prev, pending: true })),
      onSuccess: (preview, input) => {
        lastAcceptedRef.current = input;
        setState({ pending: false, error: null });
        if (preview.url !== urlRef.current) {
          urlRef.current = preview.url;
          loadedRef.current = false;
          setUrl(preview.url);
        } else if (loadedRef.current) {
          loadedRef.current = false;
          reloader.request();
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
  const sendNow = useEffectEvent(() => {
    const input = read();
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
    const input = read() ?? lastSubmittedRef.current;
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
    const timer = window.setInterval(() => {
      loadedRef.current = false;
      reloaderRef.current?.request();
    }, RECHECK_MS);
    return () => window.clearInterval(timer);
  }, [url]);

  const onFrameLoad = () => {
    loadedRef.current = true;
    if (reloadAfterLoadRef.current) {
      reloadAfterLoadRef.current = false;
      loadedRef.current = false;
      reloaderRef.current?.request();
    }
  };

  const failed = state.error !== null;

  const px = PREVIEW_WIDTHS.find((w) => w.key === width)?.px ?? 1280;

  return (
    <section className="ed-live" aria-labelledby="live-preview-title">
      <header className="ed-live-bar">
        <h2 id="live-preview-title" className="ed-live-title">
          Preview
        </h2>
        <div className="ed-live-widths" role="group" aria-label="Preview width">
          {PREVIEW_WIDTHS.map((w) => (
            <button key={w.key} type="button" className="ed-live-width" aria-pressed={width === w.key} onClick={() => setWidth(w.key)}>
              {w.label}
            </button>
          ))}
        </div>
        <span className="ed-live-state" role="status">
          {failed ? `Not updated: ${errorText(state.error)}` : state.pending ? 'Updating…' : ''}
        </span>
        <IconButton label="Close preview" onClick={onClose}>
          <X size={16} aria-hidden />
        </IconButton>
      </header>
      <div className="ed-live-scroll">
        {url ? (
          <iframe
            ref={frameRef}
            className="ed-live-frame"
            data-width={width}
            title={`Preview at ${px} px wide`}
            src={url}
            onLoad={onFrameLoad}
            sandbox={frameSandbox(url, window.location.origin)}
            referrerPolicy="no-referrer"
          />
        ) : (
          <p className="ed-muted ed-live-empty">{failed ? 'The preview could not be drawn.' : 'Drawing the preview…'}</p>
        )}
      </div>
    </section>
  );
}

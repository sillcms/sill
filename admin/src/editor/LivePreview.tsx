import { useMutation } from '@tanstack/react-query';
import { X } from 'lucide-react';
import { useEffect, useEffectEvent, useRef, useState } from 'react';
import { errorText } from '../api';
import type { EntryInput } from '../entries';
import { sendLivePreview } from '../preview';
import { IconButton } from '../ui/Button';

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

const RELOAD_MESSAGE = 'sill:live-preview:reload';

// The framed page may run scripts but must not reach the admin. With the site
// on another origin, the same-origin flag lets the theme load its fonts and
// modules from that origin; on the admin's own origin it would let the page
// lift its own sandbox, so it is left off there.
export function frameSandbox(url: string, adminOrigin: string): string {
  return new URL(url, adminOrigin).origin === adminOrigin ? 'allow-scripts' : 'allow-scripts allow-same-origin';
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
  const frameRef = useRef<HTMLIFrameElement>(null);

  const reloadFrame = () => frameRef.current?.contentWindow?.postMessage(RELOAD_MESSAGE, '*');

  const send = useMutation({
    mutationFn: (input: EntryInput) => sendLivePreview(entryId, input),
    meta: { errorToast: false },
    onSuccess: (preview) => {
      if (preview.url === url) reloadFrame();
      else setUrl(preview.url);
    },
  });

  const sendNow = useEffectEvent(() => {
    const input = read();
    if (input) send.mutate(input);
  });
  // The first draft goes at once; later ones wait for typing to pause.
  const sent = useRef(false);
  useEffect(() => {
    if (!sent.current) {
      sent.current = true;
      sendNow();
      return;
    }
    const timer = window.setTimeout(sendNow, SEND_DELAY_MS);
    return () => window.clearTimeout(timer);
  }, [changes]);

  useEffect(() => {
    if (!url) return;
    const timer = window.setInterval(reloadFrame, RECHECK_MS);
    return () => window.clearInterval(timer);
  }, [url]);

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
          {send.isError ? `Not updated: ${errorText(send.error)}` : send.isPending ? 'Updating…' : ''}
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
            sandbox={frameSandbox(url, window.location.origin)}
            referrerPolicy="no-referrer"
          />
        ) : (
          <p className="ed-muted ed-live-empty">{send.isError ? 'The preview could not be drawn.' : 'Drawing the preview…'}</p>
        )}
      </div>
    </section>
  );
}

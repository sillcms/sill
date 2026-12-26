import { ExternalLink, RefreshCw } from 'lucide-react';
import { useEffect, useEffectEvent, useRef, useState } from 'react';
import { errorText } from './api';
import { frameSandbox } from './editor/LivePreview';
import { createSender } from './editor/livePreviewSync';
import type { LivePreview } from './preview';
import { optionErrors, sendThemePreview, type Theme, type ThemePreviewInput } from './themes';
import { Button } from './ui/Button';
import { Segmented } from './ui/Choice';
import { Card } from './ui/Page';

const SEND_DELAY_MS = 500;
const WIDTHS = [
  { value: 'desktop', label: 'Desktop', px: 1280 },
  { value: 'phone', label: 'Phone', px: 390 },
];

// The site's own pages in the theme and options on screen, saved or not.
export function ThemePreview({
  theme,
  input,
  isStatic,
  onRefusals,
}: {
  theme: Theme | undefined;
  // Null while there is nothing the server could draw.
  input: ThemePreviewInput | null;
  isStatic: boolean;
  // Gets what the server refuses in the options, by option key; {} once it takes them.
  onRefusals: (refusals: Record<string, string>) => void;
}) {
  const [width, setWidth] = useState(() => (window.matchMedia('(width < 768px)').matches ? 'phone' : 'desktop'));
  // n goes up with every accepted send, so "Draw again" loads the same address again.
  const [drawn, setDrawn] = useState<{ url: string; n: number; theme: string | undefined } | null>(null);
  const [state, setState] = useState<{ pending: boolean; error: unknown }>({ pending: false, error: null });
  const senderRef = useRef<{ submit: (input: ThemePreviewInput) => void } | null>(null);
  const boxRef = useRef<HTMLDivElement>(null);
  const wanted = input && !isStatic ? JSON.stringify(input) : null;
  // An answer about a theme or options that are no longer on screen says nothing
  // about the ones that are.
  const report = useEffectEvent((sent: ThemePreviewInput, refusals: Record<string, string>, error: unknown, url?: string) => {
    const current = JSON.stringify(sent) === wanted;
    setState({ pending: false, error: current ? error : null });
    if (!current) return;
    onRefusals(refusals);
    if (url) setDrawn((last) => ({ url, n: (last?.n ?? 0) + 1, theme: theme?.name }));
  });

  useEffect(() => {
    const sender = createSender<ThemePreviewInput, LivePreview>({
      send: (next) => sendThemePreview(next),
      onStart: () => setState({ pending: true, error: null }),
      onSuccess: ({ url }, sent) => report(sent, {}, null, url),
      onError: (error, sent) => {
        const refusals = optionErrors(error, sent.key);
        report(sent, refusals, Object.keys(refusals).length > 0 ? null : error);
      },
    });
    senderRef.current = sender;
    return () => sender.dispose();
  }, []);

  const send = () => {
    if (input) senderRef.current?.submit(input);
  };
  const sendWanted = useEffectEvent(send);
  useEffect(() => {
    if (wanted === null) return;
    const timer = window.setTimeout(sendWanted, SEND_DELAY_MS);
    return () => window.clearTimeout(timer);
  }, [wanted]);

  const px = WIDTHS.find((item) => item.value === width)?.px ?? 1280;
  const shown = drawn !== null;
  useEffect(() => {
    const box = boxRef.current;
    if (!box || typeof ResizeObserver === 'undefined') return;
    const fit = () => box.style.setProperty('--th-scale', String(box.clientWidth > 0 ? Math.min(1, box.clientWidth / px) : 1));
    const observer = new ResizeObserver(fit);
    observer.observe(box);
    fit();
    return () => observer.disconnect();
  }, [px, shown]);

  if (isStatic) {
    return (
      <Card title="Preview">
        <p className="pg-note">Your site is served as a static build, which has no previews. Save to build the site with this theme.</p>
      </Card>
    );
  }
  return (
    <Card
      title="Preview"
      description="Your site with these choices. Only you see it until you save."
      actions={<Segmented label="Preview width" value={width} onValueChange={setWidth} options={WIDTHS} />}
      className="th-preview"
    >
      {state.error !== null && (
        <p className="ui-error" role="alert">
          The preview could not be drawn: {errorText(state.error)}
        </p>
      )}
      {drawn ? (
        <div ref={boxRef} className="th-frame-box">
          <iframe
            key={drawn.n}
            className="th-frame"
            data-width={width}
            title={drawn.theme ? `Your site in the theme ${drawn.theme}` : 'Your site'}
            src={drawn.url}
            // The site's search is a form, and a menu item can open in a new tab.
            sandbox={`${frameSandbox(drawn.url, window.location.origin)} allow-forms allow-popups`}
            referrerPolicy="no-referrer"
          />
        </div>
      ) : (
        state.error === null && <p className="pg-note">{input ? 'Drawing the preview…' : 'There is nothing to preview yet.'}</p>
      )}
      <div className="pg-row">
        <Button size="sm" busy={state.pending} disabled={!input} onClick={send}>
          <RefreshCw size={14} aria-hidden />
          Draw again
        </Button>
        {drawn && (
          <a href={drawn.url} target="_blank" rel="noreferrer">
            Open in a new tab <ExternalLink size={13} aria-hidden />
          </a>
        )}
      </div>
    </Card>
  );
}

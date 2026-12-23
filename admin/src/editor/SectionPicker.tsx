import { useQuery } from '@tanstack/react-query';
import { useEffect, useEffectEvent, useRef, useState } from 'react';
import { Button } from '../ui/Button';
import { Dialog } from '../ui/Overlay';
import { DEFAULT_STYLE, sectionStylesQuery } from './section-styles';
import { SECTION_TYPES, type SectionType } from './sections';

// The address of one sample section, drawn by the active theme
// (web/src/pages/_preview-sample.astro), under the live preview's own address.
// The hash scrolls the frame to the sample, past the theme's header.
export function sampleSrc(previewUrl: string, type: string, style: string): string {
  const base = previewUrl.split('#')[0] ?? '';
  return `${base.endsWith('/') ? base : `${base}/`}sample/${encodeURIComponent(type)}/${encodeURIComponent(style)}/#sill-sample`;
}

// The sample frames run no scripts. With the site on another origin they keep
// that origin so the theme's fonts load; on the admin's own origin they get none.
function sampleSandbox(src: string): string {
  return new URL(src, window.location.origin).origin === window.location.origin ? '' : 'allow-same-origin';
}

// A 1280 px wide page drawn by the theme, shrunk to a thumbnail. It repeats
// what the text beside it names, so assistive technology skips it.
export function SampleFrame({ src, title, className, onVisible }: { src: string; title: string; className: string; onVisible?: (() => void) | undefined }) {
  const host = useRef<HTMLSpanElement>(null);
  const visible = useEffectEvent(() => onVisible?.());
  useEffect(() => {
    const el = host.current;
    if (!el || !onVisible) return;
    let observed = false;
    const observer = new IntersectionObserver((entries) => {
      const first = !observed;
      observed = true;
      if (!first && entries.some((entry) => entry.isIntersecting)) visible();
    });
    observer.observe(el);
    return () => observer.disconnect();
  }, [onVisible]);
  return (
    <span ref={host} className={className} aria-hidden>
      <iframe src={src} title={title} tabIndex={-1} loading="lazy" sandbox={sampleSandbox(src)} referrerPolicy="no-referrer" />
    </span>
  );
}

type Choice = { style: string; styleLabel: string };

// Every section type, and every style the active theme declares for it, each
// shown as the theme draws a sample when the live preview has an address.
export function SectionPicker({
  title,
  previewUrl,
  loadPreviewUrl,
  onPick,
  onClose,
}: {
  title: string;
  // The live preview's address, or null when no preview runs: the picker then lists names only.
  previewUrl: string | null;
  // Asks for a private sample address when no preview pane runs; null when the draft cannot be sent.
  loadPreviewUrl?: (() => Promise<string | null>) | undefined;
  // style is undefined for the default look.
  onPick: (type: SectionType, style: string | undefined) => void;
  onClose: () => void;
}) {
  const styles = useQuery(sectionStylesQuery);
  // After a pick the editor focuses the new section, so the dialog leaves focus alone.
  const picked = useRef(false);
  // Form mode has no pane, so the picker gets its own address from the server.
  const [own, setOwn] = useState<string | null>(null);
  const load = useRef(loadPreviewUrl);
  useEffect(() => {
    if (previewUrl || !load.current) return;
    let live = true;
    load.current().then(
      (url) => live && setOwn(url),
      () => {},
    );
    return () => {
      live = false;
    };
  }, [previewUrl]);
  const base = previewUrl ?? own;
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open) onClose();
      }}
      size="lg"
      title={title}
      finalFocus={() => !picked.current}
      footer={<Button onClick={onClose}>Cancel</Button>}
    >
      <ul className="global-pick sec-pick">
        {SECTION_TYPES.flatMap((t) => {
          const offered = styles.data?.styles[t.type] ?? [];
          const choices: Choice[] = [{ style: DEFAULT_STYLE, styleLabel: offered.length ? 'Default' : t.description }, ...offered.map((s) => ({ style: s.key, styleLabel: s.label }))];
          return choices.map((c) => {
            const src = base ? sampleSrc(base, t.type, c.style) : null;
            return (
              <li key={`${t.type}/${c.style}`} className="sec-pick-choice">
                {src && <SampleFrame src={src} title={`${t.label}, ${c.styleLabel}`} className="sec-pick-thumb" />}
                <button
                  type="button"
                  className="global-pick-item"
                  data-style={c.style}
                  onClick={() => {
                    picked.current = true;
                    onPick(t, c.style === DEFAULT_STYLE ? undefined : c.style);
                  }}
                >
                  <span>{t.label}</span>
                  <span className="ui-help">{c.styleLabel}</span>
                </button>
              </li>
            );
          });
        })}
      </ul>
    </Dialog>
  );
}

import { useCallback, useEffect, useEffectEvent, useState } from 'react';
import type { EntryInput } from '../entries';
import { sendLivePreview } from '../preview';
import { sampleSrc } from './SectionPicker';
import type { Json } from './sections';

// The small drawings on collapsed section cards (#795): each frames the
// draft's own section from the site's sample route. The server draws the draft
// it was last sent, so a card's drawing follows that draft, not the form.

/**
 * The draft the server holds: its address, when it expires, how many expired
 * drafts came before it, and each of its sections by _key as text that changes
 * when its drawing does.
 */
export type DrawnSections = { url: string; expiresAt: number; renewals: number; versions: ReadonlyMap<string, string> };

// The type segment that asks for the draft's own section (web/src/lib/section-samples.ts).
const DRAFT_SAMPLE_TYPE = '_draft';
// How long typing must pause before a draft goes out for the thumbnails alone.
const SEND_DELAY_MS = 1000;
// The server keeps a draft 30 minutes after its last send. This counts from the
// answer, on this computer's clock, so it stops a minute short.
const DRAFT_LIFETIME_MS = 29 * 60_000;

const expired = (drawn: DrawnSections) => Date.now() >= drawn.expiresAt;

const versionOf = ({ collapsed: _, ...drawing }: Json) => JSON.stringify(drawing);

function versionsOf(input: EntryInput): Map<string, string> {
  const out = new Map<string, string>();
  for (const block of input.body ?? []) {
    if (block._type.startsWith('section') && '_key' in block && typeof block._key === 'string') out.set(block._key, versionOf(block));
  }
  return out;
}

export function thumbSrc(drawn: DrawnSections | null, block: Json): { src: string; version: string } | null {
  const version = typeof block._key === 'string' ? drawn?.versions.get(block._key) : undefined;
  // The address outlives an expired draft, so the count makes a new frame load it.
  return drawn && version !== undefined ? { src: sampleSrc(drawn.url, DRAFT_SAMPLE_TYPE, String(block._key)), version: `${drawn.renewals} ${version}` } : null;
}

/** Whether a collapsed section looks different from, or is missing in, the draft the server holds, or that draft expired. */
export function thumbsStale(drawn: DrawnSections | null, input: EntryInput): boolean {
  return (input.body ?? []).some((b) => {
    if (!b._type.startsWith('section') || !('collapsed' in b) || b.collapsed !== true || !('_key' in b) || typeof b._key !== 'string') return false;
    return !drawn || expired(drawn) || drawn.versions.get(b._key) !== versionOf(b);
  });
}

/**
 * The sections the server can draw now. An open preview pane reports each
 * draft it sent; without one this sends the draft itself, and only while a
 * collapsed card needs a new drawing.
 */
export function useDrawnSections({
  entryId,
  read,
  changes,
  paneOpen,
  enabled,
}: {
  entryId: string;
  // The fields to draw, or null while the form has an error.
  read: () => EntryInput | null;
  // Goes up on every edit.
  changes: number;
  paneOpen: boolean;
  enabled: boolean;
}) {
  const [drawn, setDrawn] = useState<DrawnSections | null>(null);
  const [visible, setVisible] = useState(0);
  const thumbVisible = useCallback(() => setVisible((n) => n + 1), []);
  const onDrawn = (url: string, input: EntryInput) =>
    setDrawn((before) => ({
      url,
      expiresAt: Date.now() + DRAFT_LIFETIME_MS,
      renewals: before ? before.renewals + (expired(before) ? 1 : 0) : 0,
      versions: versionsOf(input),
    }));
  const send = useEffectEvent(async (current: () => boolean) => {
    const input = read();
    if (!input || !thumbsStale(drawn, input)) return;
    try {
      // Numbered by the clock like the pane's sends, so it replaces the draft
      // a closed pane left and never one from a pane opened later.
      const preview = await sendLivePreview(entryId, input, Date.now());
      if (current()) onDrawn(preview.url, input);
    } catch {
      // The card keeps its name and summary; the next edit tries again.
    }
  });
  useEffect(() => {
    if (!enabled || paneOpen) return;
    let live = true;
    const timer = window.setTimeout(() => void send(() => live), changes === 0 ? 0 : SEND_DELAY_MS);
    return () => {
      live = false;
      window.clearTimeout(timer);
    };
  }, [enabled, paneOpen, changes, visible]);
  return { drawn, onDrawn, thumbVisible };
}

import { useEffect, useState } from 'react';
import { type EntryStatus } from '../entries';
import { STAGES } from '../entry-list';
import { formatDate } from '../format';
import { type EntryLink, useLinkTarget } from '../references';
import { AnchoredCard, type PopoverAnchor } from '../ui/Overlay';
import { CARD, watchLinks } from './link-watch';

type Card = { href: string; anchor: PopoverAnchor; open: boolean };

// Saving can give a block its key, and the editor then draws the block again
// with a new link in it. The card stays where the old link was until the caret
// or the pointer is found in the new one.
function anchorTo(link: HTMLElement): PopoverAnchor {
  let box = link.getBoundingClientRect();
  return {
    contextElement: link,
    getBoundingClientRect: () => {
      if (link.isConnected) box = link.getBoundingClientRect();
      return box;
    },
  };
}

// The card that shows where the link under the pointer or the caret leads. It
// takes no focus, so a screen reader hears its text from the status beside it.
export function LinkCard({ entryId, dir }: { entryId: string; dir: 'ltr' | 'rtl' }) {
  const [card, setCard] = useState<Card | null>(null);
  useEffect(
    () =>
      watchLinks((link) => {
        if (link) setCard({ href: link.getAttribute('href') ?? '', anchor: anchorTo(link), open: true });
        else setCard((prev) => prev && { ...prev, open: false });
      }),
    [],
  );
  const text = card && <LinkCardText entryId={entryId} href={card.href} />;
  return (
    <>
      <div role="status" className="visually-hidden">
        {card?.open && text}
      </div>
      {card && (
        <AnchoredCard open={card.open} anchor={card.anchor} dir={dir} className={CARD}>
          {text}
        </AnchoredCard>
      )}
    </>
  );
}

function LinkCardText({ entryId, href }: { entryId: string; href: string }) {
  const { target, failed } = useLinkTarget(entryId, href);
  const { title, lang, status, note } = describe(target, failed);
  return (
    <>
      {title && (
        <p className="ed-link-to">
          <bdi lang={lang}>{title}</bdi> {status && <span className={`ui-stage ui-stage-${STAGES[status].tone}`}>{STAGES[status].label}</span>}
        </p>
      )}
      <p className="ed-link-at">
        <bdi dir="ltr">{target?.path ?? href}</bdi>
      </p>
      {note && <p className="ed-link-note">{note}</p>}
    </>
  );
}

type Described = { title?: string; lang?: string | undefined; status?: EntryStatus; note?: string };

function describe(target: EntryLink | undefined, failed: boolean): Described {
  if (!target) return { note: failed ? 'Could not check where this link leads.' : 'Checking…' };
  switch (target.state) {
    case 'external':
      return {};
    case 'no_entry':
      return { title: 'No entry at this address', note: 'Visitors get “not found”, unless it is a list, a category or tag page, a file or a redirect.' };
    case 'deleted':
      return { title: 'Deleted entry', note: target.deleted_at ? `Deleted on ${formatDate(target.deleted_at)}.` : 'It is not on the site any more.' };
    case 'not_public':
      return { title: "An entry you can't open", note: "Visitors can't open it either." };
    default:
      return { title: target.restricted ? "An entry you can't open" : target.title || 'Untitled', lang: target.lang, status: target.state };
  }
}

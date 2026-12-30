import { Dialog as BaseDialog } from '@base-ui/react/dialog';
import { useRef, useSyncExternalStore } from 'react';
import { PanelRight, X } from 'lucide-react';
import type { Entry } from '../entries';
import type { PTObject } from '../pt/convert';
import type { ReviewThread } from '../review';
import { IconButton } from '../ui/Button';
import { TabPanel, Tabs } from '../ui/Tabs';
import { AnalysisPanel } from './AnalysisPanel';
import { CommentsPanel } from './CommentsPanel';
import { OutlinePanel } from './OutlinePanel';
import type { FieldValues } from './custom-fields';
import type { OutlineHeading } from './outline';
import { LanguagePanel, RevisionsPanel, SeoPanel } from './panels';

export type PanelTab = 'seo' | 'history' | 'comments' | 'language';

const TABS = [
  { value: 'seo', label: 'SEO' },
  { value: 'history', label: 'History' },
  { value: 'comments', label: 'Comments' },
  { value: 'language', label: 'Language' },
];

const isTab = (v: string): v is PanelTab => v === 'seo' || v === 'history' || v === 'comments' || v === 'language';
const PHONE = '(max-width: 767px)';
const phoneLayout = () => window.matchMedia(PHONE).matches;
const serverLayout = () => false;
function subscribeLayout(onChange: () => void) {
  const media = window.matchMedia(PHONE);
  media.addEventListener('change', onChange);
  return () => media.removeEventListener('change', onChange);
}

// The sheet closes on Escape. The desktop panel closes only from its button,
// and lets Escape go on: otherwise Base UI takes every Escape on the page and
// stops it before the window, where focus mode and the live preview's
// selection listen for it.
export function panelOpenChange(phone: boolean, onClose: () => void) {
  return (next: boolean, details: { cancel: () => void; allowPropagation: () => void }) => {
    if (phone) {
      if (!next) onClose();
      return;
    }
    details.cancel();
    details.allowPropagation();
  };
}

// The right panel on a desktop, a full-screen sheet on a phone. Publishing
// lives in the top bar; outline and content analysis sit under SEO, revisions
// under History, review threads under Comments, translations under Language.
export function SidePanel({
  entry,
  readOnly,
  editReadOnly,
  tab,
  onTab,
  open,
  focusMode = false,
  sheet,
  onClose,
  title,
  body,
  slug,
  excerpt,
  fields,
  dirty,
  outline,
  onOutlineSelect,
  onRestored,
  activeThread,
  onThreadSelect,
  onAnnounce,
  onBeforeTranslate,
  onMarkUpToDate,
  markingUpToDate,
  pickedCover,
}: {
  entry: Entry;
  readOnly: boolean;
  // Whether comments and the translation status are locked too: they stay open
  // on a scheduled entry the user may edit but not publish.
  editReadOnly: boolean;
  tab: PanelTab;
  onTab: (tab: PanelTab) => void;
  open: boolean;
  focusMode?: boolean;
  sheet: boolean;
  onClose: () => void;
  title: string;
  body: PTObject[];
  slug: string;
  excerpt: string;
  fields: FieldValues;
  dirty: boolean;
  outline: OutlineHeading[];
  onOutlineSelect: (heading: OutlineHeading) => void;
  onRestored: (entry: Entry) => void;
  activeThread: string | null;
  onThreadSelect: (thread: ReviewThread) => void;
  onAnnounce: (text: string) => void;
  onBeforeTranslate: () => Promise<unknown>;
  onMarkUpToDate: () => void;
  markingUpToDate: boolean;
  pickedCover: { id: string; alt: string } | null;
}) {
  const phone = useSyncExternalStore(subscribeLayout, phoneLayout, serverLayout);
  const host = useRef<HTMLDivElement>(null);
  const tabs = focusMode ? TABS.filter((item) => item.value === 'comments') : TABS;
  return (
    <>
      <div ref={host} className="ed-side-host" />
      <BaseDialog.Root open={phone ? sheet : open} modal={phone} disablePointerDismissal={!phone}
        onOpenChange={panelOpenChange(phone, onClose)}>
        <BaseDialog.Portal container={host} keepMounted className="ed-side-host">
          <BaseDialog.Popup render={<aside />} className="ed-side" aria-label="Entry details"
            role={phone ? 'dialog' : 'complementary'} aria-modal={phone || undefined} data-sheet={(phone && sheet) || undefined}
            initialFocus={phone} finalFocus={phone} onSubmit={(event) => event.stopPropagation()}>
            <div className="ed-side-tabs">
              <Tabs label="Panels" variant="panel" tabs={tabs} value={tab} onValueChange={(v) => isTab(v) && onTab(v)}>
                <IconButton label="Close panel" className="ed-side-close" onClick={onClose}>
                  <PanelRight size={16} aria-hidden className="ed-desk" />
                  <X size={18} aria-hidden className="ed-phone" />
                </IconButton>
                <div className="ed-side-body">
                  <TabPanel value="seo">
                    <fieldset className="ed-lock" disabled={readOnly}>
                      <SeoPanel entry={entry} readOnly={readOnly} defaultTitle={title} pickedCover={pickedCover} />
                    </fieldset>
                    <div className="ed-side-extra">
                      <OutlinePanel headings={outline} onSelect={onOutlineSelect} />
                      <AnalysisPanel readOnly={readOnly} />
                    </div>
                  </TabPanel>
                  <TabPanel value="history">
                    <RevisionsPanel entry={entry} readOnly={readOnly} current={{ title, body, slug, excerpt, fields }} dirty={dirty} onRestored={onRestored} />
                  </TabPanel>
                  <TabPanel value="comments">
                    <CommentsPanel entryId={entry.id} readOnly={editReadOnly} active={activeThread} onSelect={onThreadSelect} onAnnounce={onAnnounce} />
                  </TabPanel>
                  <TabPanel value="language">
                    <LanguagePanel entry={entry} readOnly={editReadOnly} onBeforeTranslate={onBeforeTranslate} onMarkUpToDate={onMarkUpToDate} markingUpToDate={markingUpToDate} />
                  </TabPanel>
                </div>
              </Tabs>
            </div>
          </BaseDialog.Popup>
        </BaseDialog.Portal>
      </BaseDialog.Root>
    </>
  );
}

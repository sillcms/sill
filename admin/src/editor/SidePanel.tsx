import { PanelRight, X } from 'lucide-react';
import type { Entry } from '../entries';
import type { PTObject } from '../pt/convert';
import type { ReviewThread } from '../review';
import { IconButton } from '../ui/Button';
import { TabPanel, Tabs } from '../ui/Tabs';
import { AnalysisPanel } from './AnalysisPanel';
import { CommentsPanel } from './CommentsPanel';
import { OutlinePanel } from './OutlinePanel';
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

// The right panel on a desktop, a full-screen sheet on a phone. Publishing
// lives in the top bar; outline and content analysis sit under SEO, revisions
// under History, review threads under Comments, translations under Language.
export function SidePanel({
  entry,
  tab,
  onTab,
  sheet,
  onClose,
  title,
  body,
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
}: {
  entry: Entry;
  tab: PanelTab;
  onTab: (tab: PanelTab) => void;
  sheet: boolean;
  onClose: () => void;
  title: string;
  body: PTObject[];
  dirty: boolean;
  outline: OutlineHeading[];
  onOutlineSelect: (pos: number) => void;
  onRestored: (entry: Entry) => void;
  activeThread: string | null;
  onThreadSelect: (thread: ReviewThread) => void;
  onAnnounce: (text: string) => void;
  onBeforeTranslate: () => Promise<unknown>;
  onMarkUpToDate: () => void;
  markingUpToDate: boolean;
}) {
  return (
    <aside className="ed-side" aria-label="Entry details" data-sheet={sheet || undefined}>
      <div className="ed-side-tabs">
        <Tabs label="Panels" variant="panel" tabs={TABS} value={tab} onValueChange={(v) => isTab(v) && onTab(v)}>
          <IconButton label="Close panel" className="ed-side-close" onClick={onClose}>
            <PanelRight size={16} aria-hidden className="ed-desk" />
            <X size={18} aria-hidden className="ed-phone" />
          </IconButton>
          <div className="ed-side-body">
            <TabPanel value="seo">
              <SeoPanel entry={entry} defaultTitle={title} />
              <div className="ed-side-extra">
                <OutlinePanel headings={outline} onSelect={onOutlineSelect} />
                <AnalysisPanel />
              </div>
            </TabPanel>
            <TabPanel value="history">
              <RevisionsPanel entry={entry} current={{ title, body }} dirty={dirty} onRestored={onRestored} />
            </TabPanel>
            <TabPanel value="comments">
              <CommentsPanel entryId={entry.id} active={activeThread} onSelect={onThreadSelect} onAnnounce={onAnnounce} />
            </TabPanel>
            <TabPanel value="language">
              <LanguagePanel entry={entry} onBeforeTranslate={onBeforeTranslate} onMarkUpToDate={onMarkUpToDate} markingUpToDate={markingUpToDate} />
            </TabPanel>
          </div>
        </Tabs>
      </div>
    </aside>
  );
}

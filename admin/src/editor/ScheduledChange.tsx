import { CalendarClock, CircleAlert } from 'lucide-react';
import { useMemo } from 'react';
import type { Entry } from '../entries';
import { Button } from '../ui/Button';

export function ScheduledChange({ entry, timeZone, timeZoneLabel = 'Time zone', busy, disabled = false, onSchedule, onCancel }: {
  entry: Pick<Entry, 'status' | 'has_draft' | 'draft_publish_at' | 'draft_needs_review'>;
  timeZone: string;
  timeZoneLabel?: string;
  busy: boolean;
  disabled?: boolean;
  onSchedule?: () => void;
  onCancel?: () => void;
}) {
  const format = useMemo(() => new Intl.DateTimeFormat(undefined, {
    timeZone, year: 'numeric', month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit', hourCycle: 'h23',
  }), [timeZone]);
  if (entry.status !== 'published' || !entry.has_draft) return null;
  const at = entry.draft_publish_at;
  const attention = entry.draft_needs_review;
  const Icon = attention ? CircleAlert : CalendarClock;
  return (
    <section className="ed-draft-notice" aria-label="Working draft" data-attention={attention || undefined}>
      <Icon size={18} aria-hidden />
      <div>
        <h2>{attention ? 'Scheduled changes need review' : at ? <>Changes go live <time dateTime={at}>{format.format(new Date(at))}</time></> : 'Your saved changes are not live yet'}</h2>
        <p>{attention
          ? 'Publication is paused. Review the draft and reschedule it.'
          : at ? 'The current version stays live until then. Reschedule after further edits.' : onSchedule ? 'Publish your changes or schedule them. The current version stays live.' : 'Your changes are saved as a draft. The published version is unchanged.'}</p>
        {at && <p>{timeZoneLabel}: <bdi>{timeZone}</bdi></p>}
        {onSchedule && (
          <div className="ed-draft-actions">
            <Button busy={busy} disabled={disabled} onClick={onSchedule}>{at ? 'Reschedule' : 'Schedule changes'}</Button>
            {at && onCancel && <Button variant="ghost" busy={busy} disabled={disabled} onClick={onCancel}>Cancel schedule…</Button>}
          </div>
        )}
      </div>
    </section>
  );
}

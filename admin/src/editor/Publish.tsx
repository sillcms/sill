import { CalendarClock, ChevronDown, EyeOff, Lock, MessageSquareShare, Send, Undo2 } from 'lucide-react';
import { useState } from 'react';
import type { Entry, EntryStatus } from '../entries';
import { Button } from '../ui/Button';
import { DateTimePicker } from '../ui/DateTimePicker';
import { dateTimeInZone, zonedInstant } from '../ui/date-time';
import { Menu, MenuItem } from '../ui/Menu';
import { Dialog, DialogClose } from '../ui/Overlay';
import { primaryAction } from './view';

// Used when neither the site nor the profile sets a scheduling zone.
const browserTimeZone = Intl.DateTimeFormat().resolvedOptions().timeZone;

// A datetime-local value ("2026-12-08T09:30") for a moment, in local time.
export function localInput(date: Date, timeZone = browserTimeZone): string {
  return dateTimeInZone(date, timeZone);
}

export type StatusChange = { status: Exclude<EntryStatus, 'scheduled'> } | { status: 'scheduled'; publishAt: string };

// The primary action with its menu: publish (or publish the working draft of a
// live entry), send for review, schedule, make private, unpublish.
export function PublishButton({
  entry,
  busy,
  disabled: blocked = false,
  onPublish,
  onStatus,
  onSchedule,
  onSendForReview,
  className,
}: {
  entry: Entry;
  busy: boolean;
  disabled?: boolean;
  onPublish: () => void;
  onStatus: (change: StatusChange) => void;
  onSchedule: () => void;
  onSendForReview: () => void;
  className?: string;
}) {
  const action = primaryAction(entry);
  const disabled = blocked || (action.kind === 'publish-draft' && action.disabled);
  return (
    <div className={['ui-split', 'ed-split', className].filter(Boolean).join(' ')}>
      <Button
        variant="primary"
        busy={busy}
        disabled={disabled}
        onClick={onPublish}
        {...(action.kind === 'publish-draft' && action.disabled && { title: 'No saved changes to publish yet' })}
      >
        {action.label}
      </Button>
      <Menu
        label="Publish options"
        trigger={
          <Button variant="primary" className="ed-split-more" aria-label="More publish options" busy={busy} disabled={blocked}>
            <ChevronDown size={16} aria-hidden />
          </Button>
        }
      >
        {entry.status !== 'published' && (
          <MenuItem icon={<Send size={16} />} onClick={() => onStatus({ status: 'published' })}>
            Publish now
          </MenuItem>
        )}
        <MenuItem icon={<MessageSquareShare size={16} />} onClick={onSendForReview} sub="Ask someone to approve it first">
          Send for review…
        </MenuItem>
        {(entry.status !== 'published' || entry.has_draft) && (
          <MenuItem icon={<CalendarClock size={16} />} onClick={onSchedule} sub={entry.status === 'published' ? 'The current version stays live' : undefined}>
            {entry.status === 'published' ? entry.draft_publish_at ? 'Reschedule changes…' : 'Schedule changes…' : entry.status === 'scheduled' ? 'Reschedule…' : 'Schedule…'}
          </MenuItem>
        )}
        {entry.status !== 'private' && (
          <MenuItem icon={<Lock size={16} />} onClick={() => onStatus({ status: 'private' })} sub="Only signed-in editors see it">
            Make private
          </MenuItem>
        )}
        {entry.status !== 'draft' && entry.status !== 'trash' && (
          <MenuItem icon={<EyeOff size={16} />} onClick={() => onStatus({ status: 'draft' })} sub="Back to draft, off the site">
            Unpublish
          </MenuItem>
        )}
        {entry.status === 'trash' && (
          <MenuItem icon={<Undo2 size={16} />} onClick={() => onStatus({ status: 'draft' })}>
            Restore as draft
          </MenuItem>
        )}
      </Menu>
    </div>
  );
}

export function ScheduleDialog({
  open,
  onOpenChange,
  entry,
  busy,
  onSchedule,
  timeZone = browserTimeZone,
  timeZoneLabel = 'your time zone',
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  entry: Entry;
  busy: boolean;
  onSchedule: (publishAt: string) => void;
  timeZone?: string;
  timeZoneLabel?: string;
}) {
  const at = entry.status === 'published' ? entry.draft_publish_at : entry.publish_at;
  const title = `${at ? 'Reschedule' : 'Schedule'}${entry.status === 'published' ? ' changes' : ''}`;
  const [when, setWhen] = useState(() => at ? localInput(new Date(at), timeZone) : '');
  const [problem, setProblem] = useState('');
  return (
    <Dialog
      open={open}
      onOpenChange={(next) => { if (!busy) onOpenChange(next); }}
      size="sm"
      title={title}
      description={entry.status === 'published' ? 'Only the working draft is scheduled. The current published version stays live until then.' : 'The entry goes live on its own at this time.'}
      footer={
        <>
          <DialogClose>
            <Button disabled={busy}>Cancel</Button>
          </DialogClose>
          <Button
            variant="primary"
            busy={busy}
            onClick={() => {
              const result = zonedInstant(when, timeZone);
              if (result.kind !== 'valid') {
                setProblem(result.kind === 'ambiguous'
                  ? 'This time occurs twice during a clock change. Choose another time.'
                  : when.length === 16 ? 'This time does not exist in this time zone. Choose another time.' : 'Pick a time in the future.');
                return;
              }
              if (Date.parse(result.instant) <= Date.now()) {
                setProblem('Pick a time in the future.');
                return;
              }
              setProblem('');
              onSchedule(result.instant);
            }}
          >
            {title}
          </Button>
        </>
      }
    >
      <DateTimePicker
        label="Publish at"
        value={when}
        min={localInput(new Date(), timeZone)}
        onChange={(value) => { setWhen(value); setProblem(''); }}
        disabled={busy}
        timeZone={timeZone}
        description={`Times are in ${timeZoneLabel}: ${timeZone}.`}
        error={problem}
      />
    </Dialog>
  );
}

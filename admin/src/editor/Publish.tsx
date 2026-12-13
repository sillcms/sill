import { CalendarClock, ChevronDown, EyeOff, Lock, MessageSquareShare, Send, Undo2 } from 'lucide-react';
import { useState } from 'react';
import type { Entry, EntryStatus } from '../entries';
import { Button } from '../ui/Button';
import { Menu, MenuItem } from '../ui/Menu';
import { Dialog, DialogClose } from '../ui/Overlay';
import { primaryAction } from './view';

// The site has no time zone setting yet, so schedules use the browser's.
const timeZone = Intl.DateTimeFormat().resolvedOptions().timeZone;

// A datetime-local value ("2026-12-08T09:30") for a moment, in local time.
export function localInput(date: Date): string {
  const pad = (n: number) => String(n).padStart(2, '0');
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())}T${pad(date.getHours())}:${pad(date.getMinutes())}`;
}

export type StatusChange = { status: EntryStatus; publishAt?: string };

// The primary action with its menu: publish (or publish the working draft of a
// live entry), send for review, schedule, make private, unpublish.
export function PublishButton({
  entry,
  busy,
  onPublish,
  onStatus,
  onSchedule,
  onSendForReview,
  className,
}: {
  entry: Entry;
  busy: boolean;
  onPublish: () => void;
  onStatus: (change: StatusChange) => void;
  onSchedule: () => void;
  onSendForReview: () => void;
  className?: string;
}) {
  const action = primaryAction(entry);
  const disabled = busy || (action.kind === 'publish-draft' && action.disabled);
  return (
    <div className={['ui-split', 'ed-split', className].filter(Boolean).join(' ')}>
      <Button
        variant="primary"
        disabled={disabled}
        aria-busy={busy}
        onClick={onPublish}
        {...(action.kind === 'publish-draft' && action.disabled && { title: 'No saved changes to publish yet' })}
      >
        {action.label}
      </Button>
      <Menu
        label="Publish options"
        trigger={
          <Button variant="primary" className="ed-split-more" aria-label="More publish options" disabled={busy}>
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
        {entry.status !== 'published' && (
          <MenuItem icon={<CalendarClock size={16} />} onClick={onSchedule} sub={entry.status === 'scheduled' ? 'Change the date' : undefined}>
            Schedule…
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
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  entry: Entry;
  busy: boolean;
  onSchedule: (publishAt: string) => void;
}) {
  const [when, setWhen] = useState(entry.publish_at ? localInput(new Date(entry.publish_at)) : '');
  const [problem, setProblem] = useState('');
  return (
    <Dialog
      open={open}
      onOpenChange={onOpenChange}
      size="sm"
      title="Schedule"
      description="The entry goes live on its own at this time."
      footer={
        <>
          <DialogClose>
            <Button>Cancel</Button>
          </DialogClose>
          <Button
            variant="primary"
            disabled={busy}
            onClick={() => {
              if (!when || new Date(when).getTime() <= Date.now()) {
                setProblem('Pick a time in the future.');
                return;
              }
              setProblem('');
              onSchedule(new Date(when).toISOString());
            }}
          >
            Schedule
          </Button>
        </>
      }
    >
      <div className="ui-field">
        <label className="ui-label" htmlFor="publish-at">
          Publish at
        </label>
        <input
          id="publish-at"
          className="ui-inp"
          type="datetime-local"
          value={when}
          min={localInput(new Date())}
          onChange={(e) => setWhen(e.target.value)}
          aria-describedby="publish-at-zone"
          aria-invalid={problem ? true : undefined}
        />
        <span id="publish-at-zone" className="ui-help">
          Time zone: {timeZone} (this browser; the site has no time zone setting yet).
        </span>
        {problem && (
          <span role="alert" className="ed-error">
            {problem}
          </span>
        )}
      </div>
    </Dialog>
  );
}

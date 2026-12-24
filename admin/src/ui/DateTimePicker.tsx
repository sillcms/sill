import { CalendarDays, ChevronDown, ChevronLeft, ChevronRight } from 'lucide-react';
import { type KeyboardEvent, useEffect, useId, useRef, useState } from 'react';
import { IconButton } from './Button';
import { dateTimeInZone, pickerDays, stepDate, stepMonth } from './date-time';
import { Popover } from './Overlay';
import './date-time.css';

const dayFormat = new Intl.DateTimeFormat('en-US', { weekday: 'long', month: 'long', day: 'numeric', year: 'numeric', timeZone: 'UTC' });
const shortFormat = new Intl.DateTimeFormat('en-US', { weekday: 'short', month: 'short', day: 'numeric', year: 'numeric', timeZone: 'UTC' });
const monthFormat = new Intl.DateTimeFormat('en-US', { month: 'long', year: 'numeric', timeZone: 'UTC' });
const dateValue = (day: string) => new Date(`${day}T12:00:00Z`);
const WEEKDAYS = ['Monday', 'Tuesday', 'Wednesday', 'Thursday', 'Friday', 'Saturday', 'Sunday'];

export function DateTimePicker({ label, value, onChange, timeZone, min = '', disabled = false, description, error, hideLabel = false }: {
  label: string;
  value: string;
  onChange: (value: string) => void;
  timeZone: string;
  min?: string;
  disabled?: boolean;
  description?: string;
  error?: string;
  // A form row that shows the label itself keeps this one for screen readers.
  hideLabel?: boolean;
}) {
  const id = useId();
  const today = dateTimeInZone(new Date(), timeZone).slice(0, 10);
  const selected = value.slice(0, 10);
  const time = value ? value.slice(11) : '09:00';
  const start = (selected || today) < min.slice(0, 10) ? min.slice(0, 10) : selected || today;
  const [open, setOpen] = useState(false);
  const [month, setMonth] = useState(() => start.slice(0, 7));
  const [focused, setFocused] = useState(start);
  const active = useRef<HTMLButtonElement>(null);
  const focusRequested = useRef(false);
  const cells = pickerDays(month);
  const caption = monthFormat.format(dateValue(`${month}-01`));
  const text = selected ? `${shortFormat.format(dateValue(selected))} · ${time || 'Choose time'}` : 'Choose date and time';

  useEffect(() => {
    if (focusRequested.current) {
      active.current?.focus();
      focusRequested.current = false;
    }
  }, [focused, month]);

  function move(day: string, focus: boolean) {
    const next = day < min.slice(0, 10) ? min.slice(0, 10) : day;
    focusRequested.current = focus;
    setFocused(next);
    setMonth(next.slice(0, 7));
  }

  function onKeyDown(event: KeyboardEvent<HTMLButtonElement>, day: string) {
    const weekday = (dateValue(day).getUTCDay() + 6) % 7;
    const offsets: Record<string, number> = { ArrowLeft: -1, ArrowRight: 1, ArrowUp: -7, ArrowDown: 7, Home: -weekday, End: 6 - weekday };
    const offset = offsets[event.key];
    if (event.key === 'PageUp' || event.key === 'PageDown') {
      event.preventDefault();
      move(stepMonth(day, event.key === 'PageUp' ? -1 : 1), true);
    } else if (offset !== undefined) {
      event.preventDefault();
      move(stepDate(day, offset), true);
    }
  }

  return <div className="ui-field dtp-field">
    <label id={`${id}-label`} className={hideLabel ? 'ui-sr' : 'ui-label'} htmlFor={id}>{label}</label>
    <Popover label="Choose date and time" open={open} onOpenChange={(next) => {
      if (next) move(start, false);
      setOpen(next);
    }} initialFocus={active} className="dtp-popover" trigger={
      <button id={id} type="button" className="ui-inp dtp-trigger" disabled={disabled}
        aria-labelledby={`${id}-label ${id}-value`} aria-invalid={error ? true : undefined}
        aria-describedby={`${id}-help${error ? ` ${id}-error` : ''}`}>
        <CalendarDays size={16} aria-hidden /><span id={`${id}-value`}>{text}</span><ChevronDown size={14} aria-hidden />
      </button>
    }>
      <div className="dtp-nav">
        <IconButton label="Previous month" onClick={() => move(stepMonth(focused, -1), false)}
          disabled={disabled || (!!min && month <= min.slice(0, 7))}><ChevronLeft size={16} aria-hidden /></IconButton>
        <h3 id={`${id}-month`} aria-live="polite">{caption}</h3>
        <IconButton label="Next month" disabled={disabled} onClick={() => move(stepMonth(focused, 1), false)}><ChevronRight size={16} aria-hidden /></IconButton>
      </div>
      <table role="grid" className="dtp-calendar" aria-labelledby={`${id}-month`}>
        <thead><tr>{WEEKDAYS.map((day) => <th key={day} scope="col" abbr={day}>{day.slice(0, 2)}</th>)}</tr></thead>
        <tbody>{Array.from({ length: cells.length / 7 }, (_, row) => <tr key={row}>
          {cells.slice(row * 7, row * 7 + 7).map((day, column) => <td key={day ?? `empty-${column}`} aria-selected={day ? day === selected : undefined}>
            {day && <button type="button" ref={day === focused ? active : undefined} tabIndex={day === focused ? 0 : -1}
              className="dtp-day" aria-label={dayFormat.format(dateValue(day))} aria-current={day === today ? 'date' : undefined}
              data-selected={day === selected || undefined} disabled={disabled || (!!min && day < min.slice(0, 10))}
              onKeyDown={(event) => onKeyDown(event, day)} onClick={() => { setFocused(day); onChange(`${day}T${time}`); }}>
              {Number(day.slice(-2))}
            </button>}
          </td>)}
        </tr>)}</tbody>
      </table>
      <div className="dtp-time">
        <label className="visually-hidden" htmlFor={`${id}-time`}>Time</label>
        <input id={`${id}-time`} type="time" step={60} className="ui-inp" value={time} disabled={disabled}
          onChange={(event) => onChange(`${selected || focused}T${event.target.value}`)} />
        <span>{timeZone}</span>
      </div>
      <p className="ui-help">{description || `Times are in ${timeZone}.`}</p>
    </Popover>
    <span id={`${id}-help`} className="ui-help">{description || `Time zone: ${timeZone}`}</span>
    {error && <span id={`${id}-error`} role="alert" className="ui-error">{error}</span>}
  </div>;
}

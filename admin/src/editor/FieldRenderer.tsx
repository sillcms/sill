import { useQueries, useQuery } from '@tanstack/react-query';
import { Image as ImageIcon, X } from 'lucide-react';
import { useState } from 'react';
import { ApiError, sessionQuery } from '../api';
import { scheduleTimeZone } from '../calendar';
import { can } from '../capabilities';
import { type ContentField, contentModelQuery, contentType } from '../content-model';
import { entryListQuery, entryQuery } from '../entries';
import { mediaDetailQuery } from '../media';
import { siteQuery } from '../nav';
import { Button, IconButton } from '../ui/Button';
import { Switch } from '../ui/Choice';
import { Combobox } from '../ui/Combobox';
import { dateTimeInZone, zonedInstant } from '../ui/date-time';
import { DateTimePicker } from '../ui/DateTimePicker';
import { Input, Textarea } from '../ui/Field';
import { Select } from '../ui/Select';
import { type FieldValue, isList } from './custom-fields';
import { MediaPicker } from './MediaPicker';

export type ControlProps = {
  field: ContentField;
  // The id of the element that takes focus when the field is refused.
  id: string;
  value: FieldValue;
  onChange: (value: FieldValue) => void;
  onBlur: () => void;
  disabled: boolean;
  error: string | undefined;
};

const text = (value: FieldValue) => (typeof value === 'string' ? value : '');
const list = (value: FieldValue) => (Array.isArray(value) ? value : []);

// The control of one custom field. The label, help text and error around it
// are the row's, in CustomFields.
export function FieldRenderer(props: ControlProps) {
  const { field, id, value, onChange, onBlur, disabled } = props;
  const input = { id, value: text(value), onBlur, disabled, 'aria-required': field.required || undefined };
  switch (field.kind) {
    case 'text':
      return <Input {...input} onChange={(e) => onChange(e.target.value)} />;
    case 'textarea':
      return <Textarea {...input} onChange={(e) => onChange(e.target.value)} />;
    case 'number':
      // type="number" turns text it cannot read into an empty value, which would clear the field.
      return <Input {...input} inputMode="decimal" autoComplete="off" onChange={(e) => onChange(e.target.value)} />;
    case 'date':
      return <Input {...input} type="date" className="ed-cf-date" onChange={(e) => onChange(e.target.value)} />;
    case 'url':
    case 'email':
      return <Input {...input} type={field.kind} spellCheck={false} autoCapitalize="none" onChange={(e) => onChange(e.target.value)} />;
    case 'datetime':
      return <DateTimeControl {...props} />;
    case 'boolean':
      return (
        <div id={id} className="ed-cf-line">
          <Switch checked={value === true} onCheckedChange={onChange} disabled={disabled}>
            <span className="visually-hidden">{field.label}</span>
            <span aria-hidden>{value === true ? 'Yes' : 'No'}</span>
          </Switch>
        </div>
      );
    case 'select':
      return (
        <div id={id}>
          <Select
            label={field.label}
            hideLabel
            value={text(value)}
            onValueChange={onChange}
            disabled={disabled}
            options={[{ value: '', label: field.required ? 'Choose one' : 'None' }, ...(field.options ?? [])]}
          />
        </div>
      );
    case 'multiselect':
      return (
        <div id={id}>
          <Combobox
            label={field.label}
            hideLabel
            items={field.options ?? []}
            value={list(value)}
            onValueChange={onChange}
            disabled={disabled}
            placeholder="Choose options"
          />
        </div>
      );
    case 'media':
      return <MediaControl {...props} />;
    case 'reference':
      return <ReferenceControl {...props} />;
  }
}

function DateTimeControl({ field, id, value, onChange, disabled, error }: ControlProps) {
  const { data: session } = useQuery(sessionQuery);
  const { data: site, isError, refetch } = useQuery(siteQuery);
  const timeZone = scheduleTimeZone(site?.timezone, session?.time_zone);
  const stored = text(value);
  const moment = Date.parse(stored);
  // A time the clock change skips or repeats stays as it was picked, and validation says so.
  const shown = /(Z|[+-]\d{2}:\d{2})$/i.test(stored) && Number.isFinite(moment) ? dateTimeInZone(new Date(moment), timeZone) : stored;
  return (
    <div id={id} className="ed-cf-line ed-cf-when">
      <DateTimePicker
        label={field.label}
        hideLabel
        value={shown}
        timeZone={timeZone}
        // A time picked before the site's zone is known would mean another moment.
        disabled={disabled || !site}
        {...(error && { error })}
        onChange={(picked) => {
          const result = zonedInstant(picked, timeZone);
          onChange(result.kind === 'valid' ? result.instant : picked);
        }}
      />
      {stored && !disabled && <Remove label={`Clear ${field.label}`} onClick={() => onChange('')} />}
      {isError && !site && !disabled && (
        <p className="ui-help">
          Could not load the site’s time zone.{' '}
          <Button size="sm" onClick={() => void refetch()}>
            Retry
          </Button>
        </p>
      )}
    </div>
  );
}

function Remove({ label, onClick }: { label: string; onClick: () => void }) {
  return (
    <IconButton label={label} onClick={onClick}>
      <X size={14} aria-hidden />
    </IconButton>
  );
}

// Reading a file needs media:upload, so a user without it sees that a file is
// set and cannot change it.
function MediaControl({ field, id, value, onChange, disabled }: ControlProps) {
  const { data: session } = useQuery(sessionQuery);
  const mediaId = text(value);
  const mayRead = can(session, 'media:upload');
  const file = useQuery({ ...mediaDetailQuery(mediaId), enabled: mayRead && mediaId !== '' });
  const [picking, setPicking] = useState(false);
  // The picker lists images only.
  const takesImages = !field.allowed_mime_types || field.allowed_mime_types.some((t) => t.startsWith('image/'));
  const name = file.data?.filename ?? (mayRead && file.isPending ? 'Loading…' : file.isError ? 'File not found' : 'File chosen');
  const locked = disabled || !mayRead;
  const choose = () => setPicking(true);
  return (
    <>
      <div className="ed-cf-box">
        {mediaId ? (
          <>
            {file.data?.mime.startsWith('image/') ? <img className="ed-cover-thumb" src={file.data.url} alt="" /> : <ImageIcon size={16} aria-hidden />}
            {takesImages ? (
              <button id={id} type="button" className="ed-dd-button ed-grow" onClick={choose} disabled={locked} aria-label={`${field.label}: ${name}, change`}>
                {name}
              </button>
            ) : (
              <span className="ed-grow">{name}</span>
            )}
            {!locked && takesImages && <Remove label={`Remove ${name}`} onClick={() => onChange('')} />}
          </>
        ) : takesImages && !locked ? (
          <button id={id} type="button" className="ed-dd-button ed-muted" onClick={choose} aria-label={`${field.label}: choose from media`}>
            Choose from media
          </button>
        ) : (
          <span className="ed-muted">No file</span>
        )}
      </div>
      {!mayRead && !disabled && <p className="ui-help">You can't choose files. Ask an editor or administrator to change this one.</p>}
      {mayRead && !disabled && !takesImages && <p className="ui-help">Only images can be chosen here for now.</p>}
      <MediaPicker open={picking} onOpenChange={setPicking} title={field.label} onPick={(m) => onChange(m.id)} />
    </>
  );
}

// Entries offered to link to. Search over all of them comes with #773.
const REFERENCE_CHOICES = 100;

// Linked entries as chips, chosen by title. A single reference holds one chip,
// and choosing another entry replaces it.
function ReferenceControl({ field, id, value, onChange, disabled }: ControlProps) {
  const ids = isList(field) ? list(value) : [text(value)].filter(Boolean);
  const { data: model } = useQuery(contentModelQuery);
  const target = contentType(model, field.target_type);
  const choices = useQuery({
    ...entryListQuery({ page: 1, perPage: REFERENCE_CHOICES, type: field.target_type }),
    enabled: !disabled,
  });
  const offered = (choices.data?.data ?? []).filter((e) => e.status !== 'trash');
  const listed = offered.map((e) => ({ value: e.id, label: e.title || 'Untitled', meta: e.lang.toUpperCase() }));
  const others = ids.filter((linked) => !listed.some((item) => item.value === linked));
  // Until the list is in, each linked entry is read on its own.
  const linked = useQueries({ queries: others.map((other) => ({ ...entryQuery(other), enabled: disabled || !choices.isPending })) });
  const items = [
    ...listed,
    ...others.map((other, i) => {
      const entry = linked[i];
      const gone = entry?.error instanceof ApiError && entry.error.status === 404;
      return { value: other, label: entry?.data ? entry.data.title || 'Untitled' : gone ? 'Missing entry' : entry?.isError ? "Entry you can't open" : 'Loading…' };
    }),
  ];
  const plural = target?.plural ?? 'entries';
  return (
    <div id={id} className="ed-cf-stack">
      <Combobox
        label={field.label}
        hideLabel
        items={items}
        value={ids}
        onValueChange={(next) => onChange(isList(field) ? next : (next.at(-1) ?? ''))}
        closeOnPick={!isList(field)}
        disabled={disabled}
        placeholder={disabled ? 'None' : isList(field) ? `Choose ${plural}` : `Choose a ${target?.singular ?? 'entry'}`}
        emptyText={choices.isPending ? 'Loading…' : choices.isError ? `Could not load ${plural}.` : offered.length === 0 ? `No ${plural} yet.` : 'No matches.'}
      />
      {!disabled && (choices.data?.total ?? 0) > REFERENCE_CHOICES && (
        <p className="ui-help">
          Lists the {REFERENCE_CHOICES} {plural} updated last.
        </p>
      )}
    </div>
  );
}

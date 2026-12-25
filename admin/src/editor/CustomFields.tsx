import { useQuery } from '@tanstack/react-query';
import { Link } from '@tanstack/react-router';
import {
  AlignLeft,
  AtSign,
  CalendarClock,
  CalendarDays,
  FileSymlink,
  Hash,
  Image as ImageIcon,
  Link2,
  ListChecks,
  ListTodo,
  type LucideIcon,
  ToggleLeft,
  Type,
} from 'lucide-react';
import { type ReactNode, useEffect } from 'react';
import { flushSync } from 'react-dom';
import { useController } from 'react-hook-form';
import type { ContentField } from '../content-model';
import type { Entry } from '../entries';
import { siteQuery } from '../nav';
import { entryTranslationsQuery, sharedSource } from '../translations';
import { Badge } from '../ui/Badge';
import { Button } from '../ui/Button';
import { Field } from '../ui/Field';
import type { FieldValues } from './custom-fields';
import { FieldRenderer } from './FieldRenderer';
import { type EntryText, EntryTextContext, entryText } from './entry-text';
import './custom-fields.css';

const ICONS: Record<ContentField['kind'], LucideIcon> = {
  text: Type,
  textarea: AlignLeft,
  number: Hash,
  boolean: ToggleLeft,
  date: CalendarDays,
  datetime: CalendarClock,
  select: ListTodo,
  multiselect: ListChecks,
  url: Link2,
  email: AtSign,
  media: ImageIcon,
  reference: FileSymlink,
};

// The custom fields of the entry's type, as rows under the built-in details.
export function EntryCustomFields({
  entry,
  fields,
  readOnly,
  onReveal,
}: {
  entry: Entry;
  fields: readonly ContentField[];
  readOnly: boolean;
  onReveal: () => void;
}) {
  const site = useQuery(siteQuery);
  const shared = fields.some((f) => !f.translatable);
  const translations = useQuery({ ...entryTranslationsQuery(entry.id), enabled: shared });
  // Locked while the languages load, so a value cannot be typed that the
  // answer then takes away.
  const source = shared ? sharedSource(entry, translations.data) : undefined;
  const locked = source !== undefined || (shared && (translations.isPending || translations.isError));
  const language = source && (site.data?.languages.find((l) => l.code === source.lang)?.name || source.lang.toUpperCase());
  return (
    <>
      {shared && translations.isError && (
        <p className="ui-help">
          Could not check the other languages.{' '}
          <Button size="sm" onClick={() => void translations.refetch()}>
            Retry
          </Button>
        </p>
      )}
      <CustomFields
        fields={fields}
        readOnly={readOnly}
        onReveal={onReveal}
        lockShared={locked}
        sharedText={source && entryText(source.lang, site.data)}
        sharedNote={
          source && (
            <>
              The same in every language. Change it on the{' '}
              {source.entry_id ? (
                <Link to="/entries/$id" params={{ id: source.entry_id }}>
                  {language} entry
                </Link>
              ) : (
                `${language} entry`
              )}
              .
            </>
          )
        }
      />
    </>
  );
}

export function RequiredMark() {
  return (
    <>
      <span className="ed-cf-req" aria-hidden>
        {' '}
        *
      </span>
      <span className="visually-hidden"> (required)</span>
    </>
  );
}

export function CustomFields({
  fields,
  readOnly = false,
  lockShared = false,
  sharedNote,
  sharedText,
  onReveal,
}: {
  fields: readonly ContentField[];
  readOnly?: boolean;
  lockShared?: boolean;
  sharedNote?: ReactNode;
  // The language of a shared value that another entry holds.
  sharedText?: EntryText | undefined;
  // Opens the panel the rows are in, before focus moves to one of them.
  onReveal?: () => void;
}) {
  if (fields.length === 0) return null;
  return (
    <div className="ed-cfs" id="entry-custom-fields">
      {fields.map((field) => {
        const locked = lockShared && !field.translatable;
        const row = <Row key={field.key} field={field} disabled={readOnly || locked} note={locked ? sharedNote : undefined} onReveal={onReveal} />;
        if (field.translatable || !sharedText) return row;
        return (
          <EntryTextContext.Provider key={field.key} value={sharedText}>
            {row}
          </EntryTextContext.Provider>
        );
      })}
    </div>
  );
}

function Row({
  field,
  disabled,
  note,
  onReveal,
}: {
  field: ContentField;
  disabled: boolean;
  note: ReactNode;
  onReveal: (() => void) | undefined;
}) {
  const {
    field: { ref, value, onChange, onBlur },
    fieldState: { error },
  } = useController<{ fields: FieldValues }, `fields.${string}`>({ name: `fields.${field.key}` });
  const id = `field-${field.key}`;
  // The control is not always one element that can take a ref, so the form gets
  // something it can focus instead: the first control in the row.
  useEffect(() => {
    ref({
      focus: () => {
        if (onReveal) flushSync(onReveal);
        const target = document.getElementById(id);
        // The input comes first: in a field with chips a remove button precedes it.
        const control = target?.matches('input, textarea, button')
          ? target
          : (target?.querySelector<HTMLElement>('input:not([aria-hidden])') ?? target?.querySelector<HTMLElement>('button, [role="switch"]'));
        control?.focus();
      },
    });
  }, [ref, id, onReveal]);
  const Icon = ICONS[field.kind];
  const typed = field.max_length !== undefined && typeof value === 'string' ? [...value].length : undefined;
  // The date picker shows its own error, on the button that opens it.
  const message = error?.message;
  return (
    <Field
      className="ed-cf"
      disabled={disabled}
      error={field.kind === 'datetime' ? undefined : message}
      label={
        <>
          <Icon size={16} className="ed-cf-icon" aria-hidden />
          <span>
            {field.label}
            {field.required && <RequiredMark />}
            {field.admin_only && (
              <>
                {' '}
                <Badge>Not public</Badge>
              </>
            )}
          </span>
        </>
      }
      description={
        (field.help || note) && (
          <>
            {field.help}
            {field.help && note && ' '}
            {note}
          </>
        )
      }
      {...(typed !== undefined && field.max_length !== undefined && !disabled && { count: { length: typed, max: field.max_length } })}
    >
      <FieldRenderer field={field} id={id} value={value ?? null} onChange={onChange} onBlur={onBlur} disabled={disabled} error={message} />
    </Field>
  );
}

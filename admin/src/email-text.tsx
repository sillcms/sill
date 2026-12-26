import { zodResolver } from '@hookform/resolvers/zod';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Link, useBlocker } from '@tanstack/react-router';
import { type FocusEvent, useEffect, useRef, useState } from 'react';
import { useForm, useWatch } from 'react-hook-form';
import { ApiError, errorText } from './api';
import { codePointCount, emailKeys, type EmailText, emailTextPreviewQuery, emailTextsQuery, MAX_SUBJECT, MAX_TEXT, restoreEmailText, saveEmailText, TextSchema, type TextValues } from './email';
import { EmailChange } from './email-change';
import { TextState } from './email-mails';
import { applyServerErrors } from './form-errors';
import { settingsChanged } from './settings';
import { showToast } from './toast';
import { Badge } from './ui/Badge';
import { Button } from './ui/Button';
import { Field, FormAlert, Input, Textarea } from './ui/Field';
import { Dialog } from './ui/Overlay';
import { Card, EmptyState, LoadError } from './ui/Page';

export function TextPanel({ mail }: { mail: string }) {
  const texts = useQuery(emailTextsQuery);
  const text = texts.data?.find((t) => t.key === mail);
  return (
    <div className="email-panel">
      <p><Link to="/integrations/email" search={{ view: 'mails' }}>Back to all mails</Link></p>
      {texts.isPending ? (
        <p role="status" className="pg-note">Loading the text…</p>
      ) : text ? (
        <TextEditor text={text} />
      ) : texts.isError ? (
        <LoadError what="the text" onRetry={() => void texts.refetch()} />
      ) : (
        <EmptyState title="There is no such mail" />
      )}
    </div>
  );
}

const fields = ['subject', 'text'] as const;
const valuesOf = ({ subject, text }: EmailText): TextValues => ({ subject, text });

function TextEditor({ text }: { text: EmailText }) {
  const client = useQueryClient();
  const { register, control, handleSubmit, reset, getValues, setValue, setError, formState: { errors, isDirty } } = useForm<TextValues>({
    resolver: zodResolver(TextSchema),
    defaultValues: valuesOf(text),
  });
  const [readUpdatedAt, setReadUpdatedAt] = useState(text.updated_at);
  const [conflict, setConflict] = useState(false);
  const [reloading, setReloading] = useState(false);
  const [restoring, setRestoring] = useState(false);
  const form = useRef<HTMLFormElement>(null);
  const lastField = useRef<keyof TextValues>('text');

  function store(saved: EmailText) {
    client.setQueryData(emailTextsQuery.queryKey, (list) => list?.map((t) => (t.key === saved.key ? saved : t)));
    void client.invalidateQueries({ queryKey: emailKeys.previews() });
    setReadUpdatedAt(saved.updated_at);
    setConflict(false);
  }
  // Puts current in the form. A field typed in since before stays, and counts as
  // not saved.
  function fill(current: EmailText, before: TextValues) {
    store(current);
    const typed = getValues();
    reset(valuesOf(current));
    for (const name of fields) if (typed[name] !== before[name]) setValue(name, typed[name], { shouldDirty: true });
  }
  function refused(error: unknown) {
    const changed = settingsChanged(error);
    setConflict(changed);
    if (!changed) applyServerErrors(error, setError, fields);
  }
  const save = useMutation({
    mutationFn: ({ values }: { values: TextValues; before: TextValues }) => saveEmailText(text.key, { ...values, updated_at: readUpdatedAt }),
    meta: { errorToast: false },
    onSuccess: (saved, { before }) => {
      fill(saved, before);
      showToast('Text saved.');
    },
    onError: refused,
  });
  const restore = useMutation({
    mutationFn: (_before: TextValues) => restoreEmailText(text.key, readUpdatedAt),
    meta: { errorToast: false },
    onSuccess: (saved, before) => {
      fill(saved, before);
      showToast('The built-in text is back.');
    },
    onError: refused,
    onSettled: () => setRestoring(false),
  });
  async function reload() {
    const before = getValues();
    setReloading(true);
    try {
      const fresh = (await client.query({ ...emailTextsQuery, staleTime: 0 })).find((t) => t.key === text.key);
      if (fresh) fill(fresh, before);
    } catch (error) {
      setError('root.server', { message: errorText(error) });
    } finally {
      setReloading(false);
    }
  }
  function insert(name: string, field: keyof TextValues) {
    const input = form.current?.elements.namedItem(field);
    if (!(input instanceof HTMLInputElement || input instanceof HTMLTextAreaElement)) return;
    input.setRangeText(`{${name}}`, input.selectionStart ?? input.value.length, input.selectionEnd ?? input.value.length, 'end');
    input.dispatchEvent(new Event('input', { bubbles: true }));
    input.focus();
  }
  function noteField({ target }: FocusEvent) {
    if (target instanceof HTMLInputElement) lastField.current = 'subject';
    else if (target instanceof HTMLTextAreaElement) lastField.current = 'text';
  }
  const [subjectValue, textValue] = useWatch({ control, name: fields });
  const unsaved = isDirty || save.isPending;
  // The list of mails replaces this form, so a change of ?mail= asks too.
  const blocker = useBlocker({ shouldBlockFn: () => unsaved, enableBeforeUnload: () => unsaved, withResolver: true });
  return (
    <Card title={<>{text.name} <TextState text={text} /></>} description={text.description}>
      <div className="email-text">
        <div className="email-text-cols">
          <form ref={form} className="email-text-form" aria-label="Text" noValidate onFocus={noteField} onSubmit={handleSubmit((values) => save.mutate({ values, before: getValues() }))}>
            <FormAlert errors={errors} />
            {text.problem && (
              <p className="pg-alert" role="alert">This text is not used: {text.problem}. The mail goes out with the built-in text until you correct yours or restore the built-in one.</p>
            )}
            {conflict && (
              <div className="pg-alert" role="alert">
                <p>This text changed since you opened it. Your edits are still here; reload the text to see the latest one.</p>
                <div className="pg-row"><Button size="sm" busy={reloading} onClick={() => void reload()}>{reloading ? 'Reloading…' : 'Reload text'}</Button></div>
              </div>
            )}
            <EmailChange at={text.updated_at} name={text.updated_by_name} />
            <Field label="Subject" error={errors.subject?.message} count={{ length: codePointCount(subjectValue.trim()), max: MAX_SUBJECT }}>
              <Input dir="auto" autoComplete="off" {...register('subject')} />
            </Field>
            <Field label="Text" description="Plain text. Web addresses become links in most mail programs." error={errors.text?.message} count={{ length: codePointCount(textValue.trim()), max: MAX_TEXT }}>
              <Textarea className="email-text-area" dir="auto" rows={12} {...register('text')} />
            </Field>
            <div className="pg-row">
              <Button type="submit" variant="primary" busy={save.isPending} disabled={!isDirty}>{save.isPending ? 'Saving…' : 'Save text'}</Button>
              {text.edited && <Button onClick={() => setRestoring(true)}>Restore the built-in text</Button>}
            </div>
            <section aria-labelledby="email-placeholders">
              <h3 id="email-placeholders">Placeholders</h3>
              <p className="pg-note">Each one stands for something that differs from mail to mail. Choose one to put it where you last typed.</p>
              <ul className="email-placeholders">
                {text.placeholders.map((p) => (
                  <li key={p.name}>
                    <Button size="sm" aria-label={`Insert {${p.name}}`} onClick={() => insert(p.name, p.text_only ? 'text' : lastField.current)}>{`{${p.name}}`}</Button>
                    <span>{p.description}. {p.text_only && 'Only for the text. '}{p.required && <Badge>Required</Badge>}</span>
                  </li>
                ))}
              </ul>
            </section>
          </form>
          <Preview mail={text.key} control={control} />
        </div>
      </div>
      <Dialog
        open={restoring}
        onOpenChange={(open) => !open && setRestoring(false)}
        size="sm"
        role="alertdialog"
        title="Restore the built-in text?"
        description="Your text for this mail is deleted and can’t be brought back. The mail then follows the built-in text again, also when a later version of Sill improves it."
        footer={<><Button onClick={() => setRestoring(false)}>Keep your text</Button><Button variant="danger" busy={restore.isPending} onClick={() => restore.mutate(getValues())}>{restore.isPending ? 'Restoring…' : 'Restore'}</Button></>}
      />
      <Dialog
        open={blocker.status === 'blocked'}
        onOpenChange={(open) => !open && blocker.reset?.()}
        size="sm"
        role="alertdialog"
        title="Leave without saving?"
        description={save.isPending ? 'A save is still running.' : 'Your changes to the text are not saved yet.'}
        footer={<><Button onClick={() => blocker.proceed?.()}>Leave</Button><Button variant="primary" onClick={() => blocker.reset?.()}>Stay</Button></>}
      />
    </Card>
  );
}

const PREVIEW_DELAY_MS = 400;

function Preview({ mail, control }: { mail: string; control: ReturnType<typeof useForm<TextValues>>['control'] }) {
  const [subject, text] = useWatch({ control, name: fields });
  const [typed, setTyped] = useState<TextValues>({ subject, text });
  useEffect(() => {
    const timer = setTimeout(() => setTyped({ subject, text }), PREVIEW_DELAY_MS);
    return () => clearTimeout(timer);
  }, [subject, text]);
  const preview = useQuery(emailTextPreviewQuery(mail, typed));
  const wrong = preview.error instanceof ApiError ? preview.error.errors.map((e) => e.message).join('. ') : '';
  return (
    <section className="email-preview" aria-labelledby="email-text-preview">
      <h3 id="email-text-preview">Preview</h3>
      <p className="pg-note">With made-up names and links, as the mail would go out.</p>
      {preview.isError ? (
        <p role="status" className="pg-alert">{wrong ? `No preview: ${wrong}.` : errorText(preview.error)}</p>
      ) : preview.data ? (
        <article aria-label="Mail">
          <dl className="pg-dl"><div className="pg-dl-row"><dt>Subject</dt><dd dir="auto">{preview.data.subject}</dd></div></dl>
          <pre dir="auto" tabIndex={0} aria-label="Text of the mail">{preview.data.text}</pre>
        </article>
      ) : (
        <p role="status">Loading the preview…</p>
      )}
    </section>
  );
}

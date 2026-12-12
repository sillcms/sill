import { zodResolver } from '@hookform/resolvers/zod';
import { keepPreviousData, useQuery } from '@tanstack/react-query';
import { CircleAlert } from 'lucide-react';
import { useId, useState } from 'react';
import { Controller, useForm } from 'react-hook-form';
import { z } from 'zod';
import { applyServerErrors } from '../form-errors';
import { REVIEW_NOTE_MAX } from '../review';
import { Avatar } from '../ui/Avatar';
import { Button } from '../ui/Button';
import { Radio, RadioGroup } from '../ui/Choice';
import { Field, FormAlert, Input, Textarea } from '../ui/Field';
import { Dialog } from '../ui/Overlay';
import { peopleQuery, type Person } from '../users';

const SendSchema = z.object({
  reviewer_id: z.string(),
  note: z.string().max(REVIEW_NOTE_MAX, `Keep the note to ${REVIEW_NOTE_MAX} characters.`),
});
export type SendValues = z.infer<typeof SendSchema>;
const sendFields = ['reviewer_id', 'note'] as const;

// Opens a review round. The reviewer is optional: with none, anyone who may
// edit every entry can decide it. The parent saves pending edits before it
// opens this dialog, so what is sent for review is what was typed.
export function SendForReviewDialog({
  open,
  onOpenChange,
  current,
  onSend,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  current: Person | null;
  onSend: (values: SendValues) => Promise<unknown>;
}) {
  return (
    <Dialog
      open={open}
      onOpenChange={onOpenChange}
      title="Send for review"
      description="The reviewer approves the entry or asks for changes."
      footer={
        <>
          <Button onClick={() => onOpenChange(false)}>Cancel</Button>
          <Button type="submit" form="review-send-form" variant="primary">
            Send for review
          </Button>
        </>
      }
    >
      {open && <SendForm current={current} onSend={onSend} />}
    </Dialog>
  );
}

export function SendForm({ current, onSend }: { current: Person | null; onSend: (values: SendValues) => Promise<unknown> }) {
  const [q, setQ] = useState('');
  const [picked, setPicked] = useState<Person | null>(current);
  const people = useQuery({ ...peopleQuery(q.trim()), placeholderData: keepPreviousData });
  const errorId = useId();
  const {
    register,
    control,
    handleSubmit,
    setError,
    watch,
    formState: { errors, isSubmitting },
  } = useForm<SendValues>({
    resolver: zodResolver(SendSchema),
    defaultValues: { reviewer_id: current?.id ?? '', note: '' },
  });
  const note = watch('note');
  // The chosen person stays a choice while a new search leaves them out.
  const options = [...(picked ? [picked] : []), ...(people.data ?? []).filter((p) => p.id !== picked?.id)];

  return (
    <form
      id="review-send-form"
      className="rd-form"
      noValidate
      onSubmit={handleSubmit(async (values) => {
        try {
          await onSend(values);
        } catch (err) {
          applyServerErrors(err, setError, sendFields);
        }
      })}
      aria-busy={isSubmitting}
    >
      <FormAlert errors={errors} />
      <div className="ed-reviewer">
        <Field label="Find a reviewer">
          <Input type="search" value={q} onChange={(e) => setQ(e.target.value)} placeholder="Name" autoComplete="off" />
        </Field>
        <Controller
          control={control}
          name="reviewer_id"
          render={({ field }) => (
            <RadioGroup
              label="Reviewer"
              className="ed-reviewer-list"
              value={field.value}
              onValueChange={(v) => {
                field.onChange(v);
                setPicked(options.find((p) => p.id === v) ?? null);
              }}
              aria-invalid={errors.reviewer_id ? true : undefined}
              aria-describedby={errors.reviewer_id ? errorId : undefined}
            >
              {/* The API keeps an assigned reviewer when none is sent, so
                  "no one" is offered only while nobody is assigned. */}
              {!current && <Radio value="">No one in particular</Radio>}
              {options.map((p) => (
                <Radio key={p.id} value={p.id}>
                  <span className="ed-person">
                    <Avatar name={p.name} />
                    {p.name}
                  </span>
                </Radio>
              ))}
              {people.isError && <p className="ui-help">Could not load people.</p>}
            </RadioGroup>
          )}
        />
        {errors.reviewer_id?.message && (
          <p id={errorId} className="ui-error" role="alert">
            <CircleAlert size={14} className="ui-icon" aria-hidden />
            {errors.reviewer_id.message}
          </p>
        )}
      </div>
      <Field label="Note" description="Optional, for the reviewer." error={errors.note?.message} count={{ length: note.length, max: REVIEW_NOTE_MAX }}>
        <Textarea rows={3} {...register('note')} />
      </Field>
    </form>
  );
}

const ChangesSchema = z.object({
  note: z
    .string()
    .trim()
    .min(1, 'Say what to change.')
    .max(REVIEW_NOTE_MAX, `Keep the note to ${REVIEW_NOTE_MAX} characters.`),
});
type ChangesValues = z.infer<typeof ChangesSchema>;

export function RequestChangesDialog({
  open,
  onOpenChange,
  onSend,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onSend: (note: string) => Promise<unknown>;
}) {
  return (
    <Dialog
      open={open}
      onOpenChange={onOpenChange}
      title="Request changes"
      description="The writer sees your note above the title until they send the entry again."
      footer={
        <>
          <Button onClick={() => onOpenChange(false)}>Cancel</Button>
          <Button type="submit" form="review-changes-form" variant="primary">
            Request changes
          </Button>
        </>
      }
    >
      {open && <ChangesForm onSend={onSend} />}
    </Dialog>
  );
}

function ChangesForm({ onSend }: { onSend: (note: string) => Promise<unknown> }) {
  const {
    register,
    handleSubmit,
    setError,
    watch,
    formState: { errors, isSubmitting },
  } = useForm<ChangesValues>({ resolver: zodResolver(ChangesSchema), defaultValues: { note: '' } });
  const note = watch('note');
  return (
    <form
      id="review-changes-form"
      className="rd-form"
      noValidate
      aria-busy={isSubmitting}
      onSubmit={handleSubmit(async (values) => {
        try {
          await onSend(values.note);
        } catch (err) {
          applyServerErrors(err, setError, ['note']);
        }
      })}
    >
      <FormAlert errors={errors} />
      <Field label="What to change" error={errors.note?.message} count={{ length: note.length, max: REVIEW_NOTE_MAX }}>
        <Textarea rows={4} required {...register('note')} />
      </Field>
    </form>
  );
}

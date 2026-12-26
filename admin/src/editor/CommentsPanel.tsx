import { zodResolver } from '@hookform/resolvers/zod';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { useEffect, useId, useRef, useState, useSyncExternalStore } from 'react';
import { useForm } from 'react-hook-form';
import { z } from 'zod';
import { errorText } from '../api';
import { entryKeys } from '../entries';
import { applyServerErrors } from '../form-errors';
import { formatDateTime } from '../format';
import { COMMENT_MAX, type ReviewThread, type ThreadAnchor, replyToThread, setThreadResolved, THREAD_PAGE, threadsQuery } from '../review';
import { Button } from '../ui/Button';
import { Field, FormAlert, Textarea } from '../ui/Field';
import { Dialog } from '../ui/Overlay';
import { commentDrafts } from './comment-drafts';

const CommentSchema = z.object({
  body: z
    .string()
    .refine((s) => s.trim() !== '', 'Write a comment first.')
    .refine((s) => s.length <= COMMENT_MAX, `A comment is at most ${COMMENT_MAX.toLocaleString('en')} characters.`),
});
type CommentValues = z.infer<typeof CommentSchema>;

const STATE_TEXT: Record<ReviewThread['state'], string> = {
  open: 'Open',
  resolved: 'Resolved',
  text_changed: 'Text changed',
  outdated: 'Text removed',
};

// The Comments tab: review threads oldest first, each anchored to quoted body
// text. Open threads are marked in the body; selecting a thread's quote moves
// the body's selection to that text.
export function CommentsPanel({
  entryId,
  readOnly,
  active,
  onSelect,
  onAnnounce,
}: {
  entryId: string;
  // True for a caller who may read the comments but not write any.
  readOnly: boolean;
  active: string | null;
  onSelect: (thread: ReviewThread) => void;
  onAnnounce: (text: string) => void;
}) {
  const list = useQuery(threadsQuery(entryId));
  return (
    <section className="panel" aria-labelledby="comments-title">
      <h2 id="comments-title">Comments</h2>
      {list.isPending ? (
        <p>Loading…</p>
      ) : list.isError ? (
        <p role="alert">Could not load comments.</p>
      ) : list.data.items.length === 0 ? (
        <p className="ed-muted">No comments yet.{!readOnly && ' Select text in the body and press Comment.'}</p>
      ) : (
        <>
          <ol className="ed-threads">
            {list.data.items.map((t) => (
              <li key={t.id}>
                <Thread entryId={entryId} thread={t} readOnly={readOnly} active={t.id === active} onSelect={onSelect} onAnnounce={onAnnounce} />
              </li>
            ))}
          </ol>
          {list.data.more && <MoreThreads />}
        </>
      )}
    </section>
  );
}

export function MoreThreads() {
  return <p className="ed-muted">Showing the oldest {THREAD_PAGE} threads. Newer threads are not listed here.</p>;
}

// A comment over the limit cannot be posted: the count shows by how much.
export const commentTooLong = (body: string) => body.length > COMMENT_MAX;

export function Thread({
  entryId,
  thread: t,
  readOnly = false,
  active,
  onSelect,
  onAnnounce,
}: {
  entryId: string;
  thread: ReviewThread;
  readOnly?: boolean;
  active: boolean;
  onSelect: (thread: ReviewThread) => void;
  onAnnounce: (text: string) => void;
}) {
  const queryClient = useQueryClient();
  const id = useId();
  const ref = useRef<HTMLElement>(null);
  const state = STATE_TEXT[t.state];
  const resolved = t.state === 'resolved';

  useEffect(() => {
    if (active) ref.current?.scrollIntoView({ block: 'nearest' });
  }, [active]);

  const toggle = useMutation({
    mutationFn: () => setThreadResolved(entryId, t.id, !resolved),
    meta: { errorMessage: (err) => `Not changed: ${errorText(err)}` },
    onSuccess: () => {
      onAnnounce(resolved ? 'Thread reopened.' : 'Thread resolved.');
      void queryClient.invalidateQueries({ queryKey: entryKeys.threads(entryId) });
    },
  });

  return (
    <article ref={ref} className="ed-thread" data-state={t.state} data-active={active || undefined} aria-labelledby={`${id}-h`}>
      <h3 id={`${id}-h`} className="ed-thread-h">
        <span className="ed-thread-state">{state}</span>
        <span className="visually-hidden">: </span>
        <button type="button" className="ed-thread-quote" onClick={() => onSelect(t)} title="Show this text in the body">
          “{t.anchor.quote}”
        </button>
      </h3>
      <ol className="ed-comments">
        {t.comments.map((c) => (
          <li key={c.id} className="ed-comment">
            <p className="ed-comment-meta">
              <strong>{c.author_name ?? 'Former user'}</strong>{' '}
              <time dateTime={c.created_at}>{formatDateTime(c.created_at)}</time>
            </p>
            <p className="ed-comment-body">{c.body}</p>
          </li>
        ))}
      </ol>
      {t.comment_count > t.comments.length && (
        <p className="ed-muted">
          Showing the newest {t.comments.length} of {t.comment_count}
        </p>
      )}
      {!readOnly && (
        <>
          <ReplyForm entryId={entryId} threadId={t.id} label={`Reply to the comments on “${t.anchor.quote}”`} onAnnounce={onAnnounce} />
          <div className="ed-thread-actions">
            <Button size="sm" onClick={() => toggle.mutate()} busy={toggle.isPending}>
              {resolved ? 'Reopen' : 'Resolve'}
            </Button>
          </div>
        </>
      )}
    </article>
  );
}

function ReplyForm({
  entryId,
  threadId,
  label,
  onAnnounce,
}: {
  entryId: string;
  threadId: string;
  label: string;
  onAnnounce: (text: string) => void;
}) {
  const queryClient = useQueryClient();
  const formId = useId();
  const {
    register,
    handleSubmit,
    setError,
    reset,
    watch,
    formState: { errors },
    setValue,
  } = useForm<CommentValues>({ resolver: zodResolver(CommentSchema), defaultValues: { body: commentDrafts.reply(entryId, threadId) } });
  const reply = useMutation({
    mutationFn: (body: string) => replyToThread(entryId, threadId, body),
    meta: { errorToast: false },
    onSuccess: () => {
      // Empty, not the defaults: a box mounted after a restore starts with the kept text.
      reset({ body: '' });
      commentDrafts.setReply(entryId, threadId, '');
      onAnnounce('Reply posted.');
      void queryClient.invalidateQueries({ queryKey: entryKeys.threads(entryId) });
    },
    onError: (err) => applyServerErrors(err, setError, ['body']),
  });
  const body = watch('body');
  // The text is kept in memory so a session that ends under it can save it.
  useEffect(() => commentDrafts.setReply(entryId, threadId, body), [entryId, threadId, body]);
  const restored = useSyncExternalStore(commentDrafts.subscribe, commentDrafts.epoch, commentDrafts.epoch);
  useEffect(() => {
    if (restored > 0) setValue('body', commentDrafts.reply(entryId, threadId));
  }, [restored, entryId, threadId, setValue]);
  return (
    <form id={formId} className="ed-reply" noValidate onSubmit={handleSubmit((v) => reply.mutate(v.body))}>
      <FormAlert errors={errors} />
      <Field label="Reply" error={errors.body?.message} {...(body.length > 0 && { count: { length: body.length, max: COMMENT_MAX } })}>
        <Textarea rows={2} aria-label={label} {...register('body')} />
      </Field>
      {body.trim() !== '' && (
        <Button type="submit" size="sm" variant="primary" busy={reply.isPending} disabled={commentTooLong(body)}>
          Post reply
        </Button>
      )}
    </form>
  );
}

// The first comment of a new thread, on the text selected in the body.
export function NewCommentDialog({
  entryId,
  anchor,
  onOpenChange,
  onPost,
}: {
  entryId: string;
  anchor: ThreadAnchor | null;
  onOpenChange: (open: boolean) => void;
  onPost: (body: string) => Promise<unknown>;
}) {
  const [tooLong, setTooLong] = useState(false);
  return (
    <Dialog
      open={anchor !== null}
      onOpenChange={onOpenChange}
      title="Comment"
      footer={
        <>
          <Button onClick={() => onOpenChange(false)}>Cancel</Button>
          <Button type="submit" form="new-comment-form" variant="primary" disabled={tooLong}>
            Post comment
          </Button>
        </>
      }
    >
      {anchor !== null && <NewCommentForm entryId={entryId} anchor={anchor} onPost={onPost} onTooLong={setTooLong} />}
    </Dialog>
  );
}

function NewCommentForm({
  entryId,
  anchor,
  onPost,
  onTooLong,
}: {
  entryId: string;
  anchor: ThreadAnchor;
  onPost: (body: string) => Promise<unknown>;
  onTooLong: (tooLong: boolean) => void;
}) {
  const {
    register,
    handleSubmit,
    setError,
    watch,
    formState: { errors, isSubmitting },
  } = useForm<CommentValues>({ resolver: zodResolver(CommentSchema), defaultValues: { body: commentDrafts.thread(entryId)?.body ?? '' } });
  const body = watch('body');
  // The text is kept in memory so a session that ends under it can save it.
  useEffect(() => commentDrafts.setThread(entryId, anchor, body), [entryId, anchor, body]);
  const over = commentTooLong(body);
  // The Post button sits in the dialog's footer, outside this form.
  useEffect(() => onTooLong(over), [over, onTooLong]);
  return (
    <form
      id="new-comment-form"
      className="rd-form"
      noValidate
      aria-busy={isSubmitting}
      onSubmit={handleSubmit(async (v) => {
        try {
          await onPost(v.body);
        } catch (err) {
          applyServerErrors(err, setError, ['body']);
        }
      })}
    >
      <FormAlert errors={errors} />
      <blockquote className="ed-quote">{anchor.quote}</blockquote>
      <Field label="Comment" error={errors.body?.message} count={{ length: body.length, max: COMMENT_MAX }}>
        <Textarea rows={4} autoFocus {...register('body')} />
      </Field>
    </form>
  );
}

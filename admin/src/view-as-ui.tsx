import { zodResolver } from '@hookform/resolvers/zod';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import { useNavigate } from '@tanstack/react-router';
import { useForm } from 'react-hook-form';
import { applyServerErrors } from './form-errors';
import { formatDateTime } from './format';
import {
  endCauseLabel,
  type Impersonation,
  startImpersonation,
  viewAsFields,
  ViewAsSchema,
  type ViewAsValues,
} from './impersonation';
import { pageOwner } from './session-expiry';
import { Badge } from './ui/Badge';
import { Button } from './ui/Button';
import { Field, FormAlert, Textarea } from './ui/Field';
import { Dialog } from './ui/Overlay';
import { SkeletonRows } from './ui/Page';
import { Table } from './ui/Table';

// Asks why, then switches this browser session to the user's permissions.
export function ViewAsDialog({ user, onDone }: { user: { id: string; name: string }; onDone: () => void }) {
  const queryClient = useQueryClient();
  const navigate = useNavigate();
  const {
    register,
    handleSubmit,
    setError,
    formState: { errors },
  } = useForm<ViewAsValues>({ resolver: zodResolver(ViewAsSchema), defaultValues: { reason: '' } });
  const start = useMutation({
    mutationFn: ({ reason }: ViewAsValues) => startImpersonation(user.id, reason),
    meta: { errorToast: false },
    onSuccess: async () => {
      // Every cached answer was made with the administrator's permissions.
      queryClient.clear();
      // So a write before SessionWatch notices the change is not named as the old user's.
      pageOwner.leave();
      await navigate({ to: '/' });
    },
    onError: (err) => applyServerErrors(err, setError, viewAsFields),
  });
  const formId = 'view-as-form';
  return (
    <Dialog
      open
      onOpenChange={(o) => !o && onDone()}
      size="sm"
      title={`View as ${user.name}?`}
      description="You see the admin with their permissions for up to 30 minutes. You cannot change their password, two-step, tokens, email or sessions. The start, the end and the reason are recorded."
      footer={
        <>
          <Button onClick={onDone}>Cancel</Button>
          <Button type="submit" form={formId} variant="primary" disabled={start.isPending}>
            {start.isPending ? 'Switching…' : `View as ${user.name}`}
          </Button>
        </>
      }
    >
      <form id={formId} className="rd-form" onSubmit={handleSubmit((values) => start.mutate(values))} noValidate>
        <FormAlert errors={errors} />
        <Field label="Reason" description="Required. Shown in the banner and the log." error={errors.reason?.message}>
          <Textarea rows={2} maxLength={500} {...register('reason')} />
        </Field>
      </form>
    </Dialog>
  );
}

export function ImpersonationsTable({ rows, loading, busy }: { rows: Impersonation[]; loading: boolean; busy: boolean }) {
  return (
    <Table label="View as log">
      <thead>
        <tr>
          <th scope="col">Administrator</th>
          <th scope="col">Viewed as</th>
          <th scope="col">Reason</th>
          <th scope="col">Started</th>
          <th scope="col">Ended</th>
        </tr>
      </thead>
      <tbody aria-busy={busy}>
        {loading && <SkeletonRows cols={5} />}
        {rows.map((imp) => (
          <tr key={imp.id}>
            <td>{imp.administrator_name}</td>
            <td data-label="Viewed as">{imp.target_name}</td>
            <td data-label="Reason">{imp.reason}</td>
            <td data-label="Started" className="pg-mut">
              {formatDateTime(imp.started_at)}
            </td>
            <td data-label="Ended">
              {imp.ended_at ? (
                <>
                  <span className="pg-mut">{formatDateTime(imp.ended_at)}</span>{' '}
                  <span className="pg-sub">{endCauseLabel(imp)}</span>
                </>
              ) : (
                <Badge tone="info">{endCauseLabel(imp)}</Badge>
              )}
            </td>
          </tr>
        ))}
      </tbody>
    </Table>
  );
}

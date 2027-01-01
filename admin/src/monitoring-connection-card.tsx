import { zodResolver } from '@hookform/resolvers/zod';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import { type RefObject, useEffect, useRef, useState } from 'react';
import { Controller, useForm, useWatch } from 'react-hook-form';
import { z } from 'zod';
import { ApiError, errorText } from './api';
import { applyServerErrors } from './form-errors';
import {
  type MonitoringConnection,
  type MonitoringFailure,
  monitoringFailureText,
  monitoringKeys,
  refusedTry,
  removeMonitoringConnection,
  saveMonitoringConnection,
  setMonitoringSending,
} from './monitoring';
import { Badge } from './ui/Badge';
import { Button } from './ui/Button';
import { Switch } from './ui/Choice';
import { Field, FormAlert, Input } from './ui/Field';
import { Dialog } from './ui/Overlay';
import { Card } from './ui/Page';

const isConflict = (error: unknown) => error instanceof ApiError && error.status === 409;

// True while one card makes way for the other, which then takes the keyboard focus:
// the button that had it is gone.
export type HandOver = RefObject<boolean>;

function useHandedFocus<T extends HTMLElement = HTMLButtonElement>(handOver: HandOver) {
  const target = useRef<T>(null);
  useEffect(() => {
    if (!handOver.current) return;
    handOver.current = false;
    target.current?.focus();
  }, [handOver]);
  return target;
}

export function EnvironmentNote({ handOver }: { handOver: HandOver }) {
  const note = useHandedFocus<HTMLParagraphElement>(handOver);
  return <p ref={note} tabIndex={-1} className="pg-note">The server's environment decides where logs and metrics go.</p>;
}

export function ConnectMonitoring({ handOver, onOpen, onConflict }: { handOver: HandOver; onOpen: () => void; onConflict: () => void }) {
  const [open, setOpen] = useState(false);
  const saving = useRef(false);
  const button = useHandedFocus(handOver);
  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        if (!next && saving.current) return;
        if (next) onOpen();
        setOpen(next);
      }}
      trigger={<Button ref={button} variant="primary">Connect a monitoring service</Button>}
      title="Connect a monitoring service"
      description="Sill tries the connection before it saves it. The service has to accept OpenTelemetry data over HTTP (OTLP)."
    >
      <ConnectionForm saving={saving} onSaved={() => { handOver.current = true; }} onClose={() => setOpen(false)} onConflict={onConflict} />
    </Dialog>
  );
}

// waiting: the server's environment is set too and wins over this connection.
export function MonitoringConnectionCard({
  connection,
  waiting,
  upToDate,
  handOver,
  onChangedElsewhere,
}: {
  connection: MonitoringConnection;
  waiting: boolean;
  // False while this server still runs what was stored before.
  upToDate: boolean;
  handOver: HandOver;
  onChangedElsewhere: (changed: boolean) => void;
}) {
  const queryClient = useQueryClient();
  const firstButton = useHandedFocus(handOver);
  const [changeOpen, setChangeOpen] = useState(false);
  const saving = useRef(false);
  const [removing, setRemoving] = useState<MonitoringConnection | null>(null);
  const refresh = () => queryClient.invalidateQueries({ queryKey: monitoringKeys.status() });
  const sending = useMutation({
    mutationFn: ({ enabled, version }: { enabled: boolean; version: string }) => setMonitoringSending(enabled, version),
    meta: { errorToast: false },
    onMutate: () => onChangedElsewhere(false),
    onSuccess: refresh,
    onError: (error) => {
      if (!isConflict(error)) return;
      onChangedElsewhere(true);
      void refresh();
    },
  });
  const remove = useMutation({
    mutationFn: removeMonitoringConnection,
    meta: { errorToast: false },
    onSuccess: async () => {
      handOver.current = true;
      await refresh();
      setRemoving(null);
    },
    onError: async (error) => {
      if (!isConflict(error)) return;
      onChangedElsewhere(true);
      setRemoving(null);
      await refresh();
    },
  });
  const unreadable = connection.key === 'unreadable';
  // The error is about the version it was tried with, not about a later one.
  const sendingError = sending.error && !isConflict(sending.error) && sending.variables?.version === connection.version ? sending.error : null;
  const removeError = remove.error && !isConflict(remove.error) ? remove.error : null;
  return (
    <Card
      title={connection.label}
      actions={waiting ? <Badge>Not used</Badge> : connection.enabled && !unreadable ? <Badge tone="ok">On</Badge> : <Badge tone="warn">Sending is off</Badge>}
    >
      {waiting ? (
        <p className="pg-note">This connection is not used while the environment decides.</p>
      ) : unreadable ? (
        <p role="status" className="pg-alert">The saved key can't be read any more{upToDate ? ', so nothing is sent.' : '.'} Enter the key again to continue.</p>
      ) : connection.restored ? (
        <p role="status" className="pg-note">Sending is off because this connection was restored from a backup. Turn it on when this copy should send its data too.</p>
      ) : (
        !connection.enabled && <p role="status" className="pg-note">Sending is off.{upToDate && ' No logs or metrics leave this server.'}</p>
      )}
      <dl className="pg-dl">
        <div className="pg-dl-row">
          <dt>Address</dt>
          <dd><bdi>{connection.address}</bdi></dd>
        </div>
        <div className="pg-dl-row">
          <dt>Header</dt>
          <dd>{connection.header_name}</dd>
        </div>
        <div className="pg-dl-row">
          <dt>Key</dt>
          <dd>{unreadable ? "Can't be read" : 'Saved and hidden'}</dd>
        </div>
        <div className="pg-dl-row">
          <dt>Sends</dt>
          <dd>{connection.logs && connection.metrics ? 'Logs and metrics' : connection.logs ? 'Logs' : 'Metrics'}</dd>
        </div>
      </dl>
      {sendingError && (
        <p role="alert" className="pg-alert">
          {sending.variables?.enabled ? 'Sending stays off. ' : ''}{tryErrorText(sendingError)}
        </p>
      )}
      <div className="pg-row">
        {!waiting && (
          <>
            {!unreadable && (
              <Button ref={firstButton} variant={connection.enabled ? 'secondary' : 'primary'} busy={sending.isPending} onClick={() => sending.mutate({ enabled: !connection.enabled, version: connection.version })}>
                {connection.enabled ? 'Turn sending off' : 'Turn sending on'}
              </Button>
            )}
            <Dialog
              open={changeOpen}
              onOpenChange={(next) => {
                if (!next && saving.current) return;
                if (next) onChangedElsewhere(false);
                setChangeOpen(next);
              }}
              trigger={<Button variant={unreadable ? 'primary' : 'secondary'}>{unreadable ? 'Enter the key again' : 'Change'}</Button>}
              title={`Change ${connection.label}`}
              description={connection.enabled ? 'Sill tries the connection before it saves it.' : 'Sill tries the connection before it saves it. Saving turns sending on.'}
            >
              <ConnectionForm saving={saving} connection={connection} onClose={() => setChangeOpen(false)} onConflict={() => onChangedElsewhere(true)} />
            </Dialog>
          </>
        )}
        <Dialog
          open={removing !== null}
          onOpenChange={(next) => {
            if (next) {
              onChangedElsewhere(false);
              remove.reset();
            }
            setRemoving(next ? connection : null);
          }}
          trigger={<Button variant="danger">Remove</Button>}
          role="alertdialog"
          title={`Remove ${(removing ?? connection).label}?`}
          description={waiting ? 'Sill deletes the address and the key. What the environment sends is not affected.' : 'Sill deletes the address and the key and stops sending. What the service already has stays there.'}
        >
          {removeError && <p role="alert" className="pg-alert">{errorText(removeError)}</p>}
          <div className="pg-row pg-end">
            <Button onClick={() => setRemoving(null)}>Keep it</Button>
            <Button variant="danger" busy={remove.isPending} onClick={() => removing && remove.mutate(removing.version)}>Remove</Button>
          </div>
        </Dialog>
      </div>
    </Card>
  );
}

function tryErrorText(error: unknown): string {
  const failure = refusedTry(error);
  return failure ? monitoringFailureText(failure, 'admin') : errorText(error);
}

const sameTarget = (saved: MonitoringConnection | undefined, address: string, header: string) =>
  saved?.key === 'saved' && address.trim().replace(/\/$/, '') === saved.address && header.trim() === saved.header_name;

function connectionSchema(saved: MonitoringConnection | undefined) {
  return z
    .object({
      label: z.string().trim().min(1, 'Enter a name.').max(120, 'Use at most 120 characters.'),
      address: z.string().trim().min(1, 'Enter the address.').max(500, 'Use at most 500 characters.'),
      header_name: z
        .string()
        .trim()
        .min(1, 'Enter the header name.')
        .max(120, 'Use at most 120 characters.')
        .regex(/^[!#$%&'*+.^_`|~0-9A-Za-z-]*$/, 'Enter only the name of the header, without a colon or spaces.'),
      key: z.string().max(4096, 'Use at most 4,096 characters.'),
      logs: z.boolean(),
      metrics: z.boolean(),
    })
    .superRefine((values, ctx) => {
      if (!values.logs && !values.metrics) ctx.addIssue({ code: 'custom', path: ['logs'], message: 'Send logs, metrics or both.' });
    })
    .superRefine((values, ctx) => {
      if (values.key || sameTarget(saved, values.address, values.header_name)) return;
      const message = saved?.key === 'saved' ? 'Paste the key again. A saved key is never sent to another address or in another header.' : 'Paste the key.';
      ctx.addIssue({ code: 'custom', path: ['key'], message });
    });
}
type ConnectionValues = z.infer<ReturnType<typeof connectionSchema>>;
const connectionFields = ['label', 'address', 'header_name', 'key', 'logs'] as const;

const FAILURE_FIELD: Partial<Record<MonitoringFailure, 'address' | 'key'>> = {
  key_refused: 'key',
  not_found: 'address',
  unreachable: 'address',
  certificate: 'address',
};

// The dialog unmounts this form when it closes, so a typed key lives no longer than that.
function ConnectionForm({ saving, connection, onSaved, onClose, onConflict }: { saving: RefObject<boolean>; connection?: MonitoringConnection; onSaved?: () => void; onClose: () => void; onConflict: () => void }) {
  const queryClient = useQueryClient();
  // The form belongs to the version it was opened with, also after the status refreshed behind it.
  const [saved] = useState(connection);
  const [schema] = useState(() => connectionSchema(saved));
  // Navigation can unmount the form before its save finishes.
  const open = useRef(false);
  useEffect(() => {
    open.current = true;
    return () => {
      open.current = false;
    };
  }, []);
  const {
    control,
    register,
    handleSubmit,
    setError,
    formState: { errors, isSubmitting },
  } = useForm<ConnectionValues>({
    resolver: zodResolver(schema),
    defaultValues: {
      label: saved?.label ?? '',
      address: saved?.address ?? '',
      header_name: saved?.header_name ?? '',
      key: '',
      logs: saved?.logs ?? true,
      metrics: saved?.metrics ?? true,
    },
  });
  const [address, header] = useWatch({ control, name: ['address', 'header_name'] });
  const mayKeepKey = sameTarget(saved, address, header);

  const submit = handleSubmit(async ({ key, ...details }) => {
    saving.current = true;
    try {
      try {
        await saveMonitoringConnection({ ...details, ...(key && { key }), ...(saved && { version: saved.version }) });
      } catch (error) {
        if (isConflict(error)) {
          onConflict();
          if (open.current) onClose();
          await queryClient.invalidateQueries({ queryKey: monitoringKeys.status() });
          return;
        }
        const failure = refusedTry(error);
        if (!failure) {
          applyServerErrors(error, setError, connectionFields);
          return;
        }
        const field = FAILURE_FIELD[failure];
        const message = monitoringFailureText(failure, 'admin');
        if (field) setError(field, { type: 'server', message }, { shouldFocus: true });
        else setError('root.server', { type: 'server', message: `${message} Nothing was saved.` });
        return;
      }
      if (open.current) onSaved?.();
      await queryClient.invalidateQueries({ queryKey: monitoringKeys.status() });
      if (open.current) onClose();
    } finally {
      saving.current = false;
    }
  });

  return (
    <form className="integration-analytics-form" aria-label="Monitoring connection" noValidate onSubmit={submit}>
      <FormAlert errors={errors} />
      <Field label="Name" error={errors.label?.message} description="What people see on this page and in the audit log.">
        <Input autoComplete="off" {...register('label')} />
      </Field>
      <Field label="Address" error={errors.address?.message} description="The service's OTLP address. Sill adds /v1/logs and /v1/metrics to it.">
        <Input inputMode="url" autoComplete="off" autoCapitalize="none" spellCheck={false} placeholder="https://" {...register('address')} />
      </Field>
      <Field label="Header name" error={errors.header_name?.message} description="The header that carries the key. The service's instructions name it; often it is Authorization.">
        <Input autoComplete="off" autoCapitalize="none" spellCheck={false} {...register('header_name')} />
      </Field>
      <Field
        label="Key"
        error={errors.key?.message}
        description={mayKeepKey ? 'Leave empty to keep the saved key.' : 'The whole value of the header, with a word such as Basic or Bearer in front when the service asks for it. Stored encrypted and never shown again.'}
      >
        <Input type="password" autoComplete="new-password" spellCheck={false} {...register('key')} />
      </Field>
      <div className="ui-field">
        <Controller control={control} name="logs" render={({ field }) => <Switch checked={field.value} onCheckedChange={field.onChange}>Send logs</Switch>} />
        <Controller control={control} name="metrics" render={({ field }) => <Switch checked={field.value} onCheckedChange={field.onChange}>Send metrics</Switch>} />
        {errors.logs?.message && <p role="alert" className="ui-error">{errors.logs.message}</p>}
      </div>
      <div className="pg-row">
        <Button type="submit" variant="primary" busy={isSubmitting}>{saved ? 'Save' : 'Connect'}</Button>
        <Button busy={isSubmitting} onClick={onClose}>Cancel</Button>
      </div>
    </form>
  );
}

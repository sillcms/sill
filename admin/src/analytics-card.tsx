import { zodResolver } from '@hookform/resolvers/zod';
import { type QueryClient, useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { useBlocker } from '@tanstack/react-router';
import { useId, useState } from 'react';
import { Controller, useForm } from 'react-hook-form';
import {
  ANALYTICS_PROVIDERS,
  type AnalyticsConnection,
  analyticsConnectionQuery,
  AnalyticsFormSchema,
  type AnalyticsFormValues,
  analyticsFormValues,
  analyticsKeys,
  type AnalyticsStatus,
  analyticsStatusQuery,
  disconnectAnalytics,
  providerLabel,
  saveAnalytics,
} from './analytics';
import { errorText, type Profile } from './api';
import { can } from './capabilities';
import { applyServerErrors } from './form-errors';
import { formatDateTime } from './format';
import { homeKeys } from './home';
import { integrationKeys } from './integrations';
import { showToast } from './toast';
import { Badge } from './ui/Badge';
import { Button } from './ui/Button';
import { Switch } from './ui/Choice';
import { Field, FormAlert, Input } from './ui/Field';
import { Dialog, DialogClose } from './ui/Overlay';
import { Card, LoadError } from './ui/Page';
import { Select } from './ui/Select';

// Only the Site ID is a visible field; a 422 naming any other field lands in the form alert.
const formFields = ['site_id'] as const;

// The setup checklist and the directory both read the connection, so a change refreshes them.
function connectionChanged(queryClient: QueryClient, saved: AnalyticsConnection) {
  queryClient.setQueryData(analyticsKeys.connection(), saved);
  void queryClient.invalidateQueries({ queryKey: analyticsKeys.status() });
  void queryClient.invalidateQueries({ queryKey: integrationKeys.all });
  void queryClient.invalidateQueries({ queryKey: homeKeys.setup() });
}

export function AnalyticsCard({ profile }: { profile: Profile }) {
  const manage = can(profile, 'settings:manage');
  const status = useQuery(analyticsStatusQuery);
  const connection = useQuery({ ...analyticsConnectionQuery, enabled: manage });
  return (
    <Card
      title="Analytics"
      description="Count visits to the public site. Sill loads the provider's script; no provider password or API token is entered here."
    >
      {status.isPending ? (
        <p role="status" className="pg-note">Loading analytics status…</p>
      ) : status.isError ? (
        <LoadError what="the analytics status" onRetry={() => void status.refetch()} />
      ) : (
        <AnalyticsStatusList status={status.data} />
      )}
      {!manage ? (
        <p className="pg-note">Only administrators can connect or disconnect analytics.</p>
      ) : connection.isPending ? (
        <p role="status" className="pg-note">Loading analytics settings…</p>
      ) : connection.isError ? (
        <LoadError what="the analytics settings" onRetry={() => void connection.refetch()} />
      ) : (
        <AnalyticsForm key={`${connection.data.provider}:${connection.data.site_id}:${connection.data.show_home_card}`} connection={connection.data} />
      )}
    </Card>
  );
}

function AnalyticsStatusList({ status }: { status: AnalyticsStatus }) {
  return (
    <dl className="pg-dl" aria-label="Analytics status">
      <div className="pg-dl-row">
        <dt>Status</dt>
        <dd>{status.connected ? <Badge tone="ok">Connected</Badge> : <Badge>Not connected</Badge>}</dd>
      </div>
      {status.connected && (
        <>
          <div className="pg-dl-row">
            <dt>Provider</dt>
            <dd>{providerLabel(status.provider)}</dd>
          </div>
          <div className="pg-dl-row">
            <dt>Last visit</dt>
            <dd>
              {status.last_visit_at ? (
                <>Counted <time dateTime={status.last_visit_at}>{formatDateTime(status.last_visit_at)}</time></>
              ) : (
                'No visits arriving yet.'
              )}
            </dd>
          </div>
        </>
      )}
      <div className="pg-dl-row">
        <dt>API key</dt>
        <dd>{status.api_key_set ? 'Set in the server configuration.' : 'Not set. It goes in the server configuration (ANALYTICS_API_KEY), not here.'}</dd>
      </div>
    </dl>
  );
}

function AnalyticsForm({ connection }: { connection: AnalyticsConnection }) {
  const queryClient = useQueryClient();
  const formId = useId();
  const connected = connection.provider !== null;
  const [confirming, setConfirming] = useState(false);
  const {
    register,
    control,
    handleSubmit,
    setError,
    formState: { errors, isDirty },
  } = useForm<AnalyticsFormValues>({
    resolver: zodResolver(AnalyticsFormSchema),
    defaultValues: analyticsFormValues(connection),
  });

  const save = useMutation({
    mutationFn: saveAnalytics,
    meta: { errorToast: false },
    onSuccess: (saved) => {
      connectionChanged(queryClient, saved);
      showToast(connected ? 'Analytics settings saved.' : 'Analytics connected.');
    },
    onError: (err) => applyServerErrors(err, setError, formFields),
  });
  const disconnect = useMutation({
    mutationFn: disconnectAnalytics,
    meta: { errorToast: false },
    onSuccess: (saved) => {
      setConfirming(false);
      connectionChanged(queryClient, saved);
      showToast('Analytics disconnected.');
    },
  });

  const unsaved = isDirty || save.isPending;
  const blocker = useBlocker({
    shouldBlockFn: ({ current, next }) => unsaved && next.pathname !== current.pathname,
    enableBeforeUnload: () => unsaved,
    withResolver: true,
  });

  return (
    <form id={formId} className="integration-analytics-form" aria-label="Analytics connection" noValidate onSubmit={handleSubmit((values) => save.mutate(values))}>
      <FormAlert errors={errors} />
      <Controller
        control={control}
        name="provider"
        render={({ field }) => (
          <Select
            label="Provider"
            options={[...ANALYTICS_PROVIDERS]}
            value={field.value}
            onValueChange={(value) => value === 'plausible' && field.onChange(value)}
          />
        )}
      />
      <Field label="Site ID" description="The domain the site is registered under at the provider, such as example.com." error={errors.site_id?.message}>
        <Input autoComplete="off" autoCapitalize="none" spellCheck={false} inputMode="url" maxLength={253} placeholder="example.com" {...register('site_id')} />
      </Field>
      <Controller
        control={control}
        name="show_home_card"
        render={({ field }) => (
          <div className="ui-field">
            <Switch checked={field.value} onCheckedChange={field.onChange}>
              Show the analytics card on Home
            </Switch>
          </div>
        )}
      />
      <div className="pg-row">
        <Button type="submit" variant="primary" disabled={save.isPending || (connected && !isDirty)}>
          {save.isPending ? 'Saving…' : connected ? 'Save changes' : 'Connect'}
        </Button>
        {connected && (
          <Button variant="danger" onClick={() => {
            disconnect.reset();
            setConfirming(true);
          }}>
            Disconnect
          </Button>
        )}
      </div>
      <Dialog
        open={confirming}
        onOpenChange={(open) => {
          if (!open && disconnect.isPending) return;
          disconnect.reset();
          setConfirming(open);
        }}
        size="sm"
        role="alertdialog"
        title="Disconnect analytics?"
        description="The public site stops loading the analytics script and stops counting visits."
        footer={
          <>
            <DialogClose>
              <Button disabled={disconnect.isPending}>Cancel</Button>
            </DialogClose>
            <Button variant="danger" disabled={disconnect.isPending} onClick={() => disconnect.mutate()}>
              {disconnect.isPending ? 'Disconnecting…' : 'Disconnect'}
            </Button>
          </>
        }
      >
        {disconnect.isError && (
          <p role="alert" className="pg-alert">
            {errorText(disconnect.error)}
          </p>
        )}
      </Dialog>
      <Dialog
        open={blocker.status === 'blocked'}
        onOpenChange={(open) => !open && blocker.reset?.()}
        size="sm"
        role="alertdialog"
        title="Leave without saving?"
        description={save.isPending ? 'A save is still running.' : 'Your analytics changes are not saved yet.'}
        footer={
          <>
            <Button onClick={() => blocker.proceed?.()}>Leave</Button>
            <Button variant="primary" onClick={() => blocker.reset?.()}>
              Stay
            </Button>
          </>
        }
      />
    </form>
  );
}

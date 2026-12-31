import { zodResolver } from '@hookform/resolvers/zod';
import { useMutation, useQuery, useQueryClient, useSuspenseQuery } from '@tanstack/react-query';
import { Link } from '@tanstack/react-router';
import { useEffect, useLayoutEffect, useRef, useState } from 'react';
import { Controller, useForm } from 'react-hook-form';
import { z } from 'zod';
import { ApiError, errorText, sessionQuery } from './api';
import { formatDateTime } from './format';
import { deployHistoryQuery } from './deploys';
import { can } from './capabilities';
import { applyServerErrors } from './form-errors';
import {
  publishingHosts,
  publishingHost,
  connectionFailure,
  connectPublishingHost,
  disconnectPublishingHost,
  publishingHostKeys,
  replacePublishingHostKey,
  updatePublishingHostSettings,
  publishingHostStatusQuery,
  PAGES_FAILED,
  PAGES_NOT_SIGNED_IN,
  PAGES_PROJECT_MISSING,
  PAGES_PROJECT_REPLACED,
  PAGES_TIMED_OUT,
  PAGES_TOKEN_REFUSED,
  PAGES_TOO_LARGE,
  testPublishingHostKey,
  type PublishingHostProject,
  type PublishingHost,
} from './publishing-host';
import { Badge } from './ui/Badge';
import { Button } from './ui/Button';
import { Switch } from './ui/Choice';
import { Field, FormAlert, Input } from './ui/Field';
import { Dialog } from './ui/Overlay';
import { Select } from './ui/Select';
import { Card, LoadError } from './ui/Page';


export function PublishingHostCard() {
  const { data: me } = useSuspenseQuery(sessionQuery);
  const mayRead = can(me, 'integrations:read');
  const mayManage = can(me, 'integrations:manage');
  const [connectOpen, setConnectOpen] = useState('');
  // Kept here because the refreshed state can show the other card.
  const [changedElsewhere, setChangedElsewhere] = useState(false);
  const query = useQuery({ ...publishingHostStatusQuery, enabled: mayRead });
  if (!mayRead) return null;
  if (query.isError) {
    return (
      <Card title="Publishing host">
        <LoadError what="the publishing host" onRetry={() => void query.refetch()} />
      </Card>
    );
  }
  if (!query.data) {
    return (
      <Card title="Publishing host">
        <span className="pg-skel" aria-hidden />
        <span className="pg-skel" aria-hidden />
      </Card>
    );
  }
  const uploadUnavailableReason = query.data.upload_available ? '' : query.data.upload_unavailable_reason;
  if (query.data.environment) {
    return <EnvironmentHostCard environment={query.data.environment} uploadUnavailableReason={uploadUnavailableReason} />;
  }
  if (!query.data.connected) {
    return (
      <Card title="Connect a host" description="Sill builds the pages and uploads them to the host. Visitors keep reading them there, even while this server is off.">
        {uploadUnavailableReason && <UploadUnavailableNotice reason={uploadUnavailableReason} />}
        {changedElsewhere && <ChangedElsewhereNotice />}
        <ul className="pb-hosts">
          {publishingHosts.map((host) => <li className="pb-host-row" key={host.kind}>
            <div className="pb-host-copy">
              <h3>{host.name}</h3>
              <p>{host.line}</p>
            </div>
            {mayManage && !uploadUnavailableReason && (
              <Dialog
                open={connectOpen === host.kind}
                onOpenChange={(open) => {
                  if (open) setChangedElsewhere(false);
                  setConnectOpen(open ? host.kind : '');
                }}
                trigger={<Button variant="primary">Connect {host.name}</Button>}
                size="lg"
                title={`Connect ${host.name}`}
                description="You do this once. After that, publishing is one click."
              >
                <ConnectHostForm host={host} open={connectOpen === host.kind} onClose={() => setConnectOpen('')} onConflict={() => setChangedElsewhere(true)} />
              </Dialog>
            )}
          </li>)}
        </ul>
      </Card>
    );
  }
  return (
    <ConnectedHostCard
      connection={query.data.connection}
      mayManage={mayManage}
      uploadUnavailableReason={uploadUnavailableReason}
      changedElsewhere={changedElsewhere}
      onChangedElsewhere={setChangedElsewhere}
    />
  );
}

function ChangedElsewhereNotice() {
  return (
    <p role="alert" className="pg-alert">
      Someone else changed this connection. The latest state is shown.
    </p>
  );
}

function UploadUnavailableNotice({ reason, published = false, hostName = 'Cloudflare Pages' }: { reason: string; published?: boolean; hostName?: string }) {
  if (reason === 'publisher_off') {
    return (
      <p className="pg-alert" role="status">
        This server isn't set up to upload the site. Add static and pages to PUBLISHERS in the server configuration, then restart Sill.
      </p>
    );
  }
  if (reason === 'render_mode') {
    return (
      <p className="pg-alert" role="status">
        The site isn't published as static files. Change <Link to="/settings/publishing">Render mode</Link> in Settings.
        {published && ` The copy at ${hostName} stays online as last uploaded; remove or replace it at ${hostName}.`}
      </p>
    );
  }
  return null;
}

function EnvironmentHostCard({ environment, uploadUnavailableReason }: { environment: import('./publishing-host').PublishingHostEnvironment; uploadUnavailableReason: string }) {
  const address = safeHostAddress(environment.address);
  return (
    <Card title="Cloudflare Pages" actions={<Badge tone="ok">Connected</Badge>}>
      {uploadUnavailableReason && <UploadUnavailableNotice reason={uploadUnavailableReason} />}
      <dl className="pg-dl">
        {environment.address && (
          <div className="pg-dl-row">
            <dt>Address</dt>
            <dd>{address ? <a href={address} target="_blank" rel="noreferrer">{environment.address}</a> : environment.address}</dd>
          </div>
        )}
        <div className="pg-dl-row">
          <dt>Project</dt>
          <dd>{environment.project}</dd>
        </div>
      </dl>
      <p className="pg-note">The server’s configuration decides this connection.</p>
    </Card>
  );
}

function ConnectedHostCard({
  connection,
  mayManage,
  uploadUnavailableReason,
  changedElsewhere,
  onChangedElsewhere,
}: {
  connection: import('./publishing-host').PublishingHostConnection | null;
  mayManage: boolean;
  uploadUnavailableReason: string;
  changedElsewhere: boolean;
  onChangedElsewhere: (changed: boolean) => void;
}) {
  const queryClient = useQueryClient();
  const [replaceOpen, setReplaceOpen] = useState(false);
  const [disconnectOpen, setDisconnectOpen] = useState(false);
  const [replaceVersion, setReplaceVersion] = useState('');
  const [disconnectVersion, setDisconnectVersion] = useState('');
  const historyQuery = useQuery(deployHistoryQuery(1));
  const [settingsError, setSettingsError] = useState('');
  const settingsBusy = useRef(false);
  const disconnect = useMutation({
    // A conflict is an answer to show on the card, not an error to report.
    mutationFn: async () => {
      try {
        await disconnectPublishingHost(disconnectVersion);
        return true;
      } catch (err) {
        if (err instanceof ApiError && err.status === 409) return false;
        throw err;
      }
    },
    onSuccess: async (disconnected) => {
      setDisconnectOpen(false);
      onChangedElsewhere(!disconnected);
      await queryClient.invalidateQueries({ queryKey: publishingHostKeys.status() });
    },
  });
  const settings = useMutation({
    mutationFn: (input: { auto_publish: boolean; enabled: boolean; version: string }) =>
      updatePublishingHostSettings({ auto_publish: input.auto_publish, enabled: input.enabled }, input.version),
    meta: { errorToast: false },
    onSuccess: (saved) => {
      setSettingsError('');
      onChangedElsewhere(false);
      queryClient.setQueryData(publishingHostKeys.status(), (old: import('./publishing-host').PublishingHostStatus | undefined) =>
        old ? { ...old, connection: saved, connected: true } : old,
      );
    },
    onSettled: () => {
      settingsBusy.current = false;
    },
    onError: (err) => {
      if (err instanceof ApiError && err.status === 409) {
        onChangedElsewhere(true);
        void queryClient.invalidateQueries({ queryKey: publishingHostKeys.status() });
      } else if (err instanceof ApiError) {
        setSettingsError(err.errors.find((entry) => entry.field === 'auto_publish' || entry.field === 'key')?.message ?? err.message);
        // Trying the saved key is how the server finds it can't be read.
        if (err.status === 422) void queryClient.invalidateQueries({ queryKey: publishingHostKeys.status() });
      } else {
        setSettingsError(errorText(err));
      }
    },
  });
  const firstUpload = useRef<{ id: string; at: string | null } | undefined>(undefined);
  useEffect(() => {
    // The first answer for this connection is this visit's baseline; only a
    // newer upload through it is announced as just published.
    if (!connection) return;
    if (firstUpload.current === undefined || firstUpload.current.id !== connection.id) {
      firstUpload.current = { id: connection.id, at: connection.last_published_at };
    }
  }, [connection]);

  if (!connection) return null;
  const host = publishingHost(connection.kind, connection.label);
  const openReplaceDialog = (open: boolean) => {
    if (open) {
      setReplaceVersion(connection.version);
      onChangedElsewhere(false);
    }
    setReplaceOpen(open);
  };
  const openDisconnectDialog = (open: boolean) => {
    if (open) {
      setDisconnectVersion(connection.version);
      onChangedElsewhere(false);
    }
    setDisconnectOpen(open);
  };
  const mayUseAutomatic = connection.first_publish_done;
  const address = safeHostAddress(connection.address);
  const off = connection.restored || !connection.enabled || Boolean(uploadUnavailableReason);
  const running = historyQuery.data?.runs.find((entry) => entry.status === 'running' && (entry.kind === 'publish' || entry.kind === 'republish'));
  const publishing = off || !running || (running.kind !== 'republish' && !connection.auto_publish) ? undefined : running;
  const failure = off ? null : connectionFailure(connection);
  const failed = failure !== null;
  const failureText = failed ? publishFailureText(failure, connection.last_published_at) : '';
  const keyRefused = failure === PAGES_TOKEN_REFUSED;
  const keyUnreadable = connection.key === 'unreadable';
  const liveNow = !off && !publishing && !failed && connection.last_published_at !== null;
  const justPublished = liveNow && firstUpload.current?.id === connection.id && connection.last_published_at !== firstUpload.current.at;
  return (
    <Card
      title={host.name}
      actions={
        off ? (
          <Badge tone="warn">Publishing is off</Badge>
        ) : publishing ? (
          <Badge tone="info">Publishing</Badge>
        ) : failed ? (
          <Badge tone="err">Last publish failed</Badge>
        ) : liveNow ? (
          <Badge tone="ok">Live</Badge>
        ) : (
          <Badge tone="ok">Connected</Badge>
        )
      }
    >
      {failed && (
        <p role="status" className="pg-alert">
          {failureText}
        </p>
      )}
      {justPublished && (
        <p role="status" className="pb-good">
          Published. The new version is online.
        </p>
      )}
      {keyUnreadable && (
        <div className="pg-alert" role="status">
          <p>The saved key can't be read any more, so publishing is off. Paste a new key to continue.</p>
        </div>
      )}
      {uploadUnavailableReason && <UploadUnavailableNotice reason={uploadUnavailableReason} published={connection.last_published_at !== null} hostName={host.name} />}
      {publishing && (
        <div role="status" className="pb-progress">
          <div className="pb-progress-line">
            <span>Uploading the files to {host.name}</span>
          </div>
          <div role="progressbar" aria-label="Publish progress" className="pb-progressbar">
            <span />
          </div>
          <p>Visitors keep seeing the last version until the new one is ready. You can leave this page.</p>
        </div>
      )}
      <dl className="pg-dl">
        <div className="pg-dl-row">
          <dt>Address</dt>
          <dd>{address ? <a href={address} target="_blank" rel="noreferrer">{connection.address}</a> : connection.address}</dd>
        </div>
        <div className="pg-dl-row">
          <dt>{host.projectLabel}</dt>
          <dd>{connection.project}</dd>
        </div>
        <div className="pg-dl-row">
          <dt>Last publish</dt>
          <dd>{connection.last_published_at ? <time dateTime={connection.last_published_at}>{formatDateTime(connection.last_published_at)}</time> : 'Not published yet'}</dd>
        </div>
        <div className="pg-dl-row">
          <dt>Key</dt>
          <dd>{keyUnreadable ? "Can't be read" : 'Saved and hidden'}</dd>
        </div>
      </dl>
      {connection.restored && !keyUnreadable && (
        <div className="pg-alert" role="status">
          <p>Publishing is off because this connection was restored from a backup. Turn it on again when the key should be used for publishing.</p>
          {mayManage && (
            <div className="pg-row">
              <Button variant="primary" onClick={() => settings.mutate({ auto_publish: false, enabled: true, version: connection.version })} busy={settings.isPending}>
                Turn publishing on
              </Button>
            </div>
          )}
        </div>
      )}
      {!connection.restored && !connection.enabled && !keyUnreadable && (
        <div className="pg-alert" role="status">
          <p>Publishing is off. Nothing is uploaded until publishing is turned on.</p>
          {mayManage && (
            <div className="pg-row">
              <Button variant="primary" onClick={() => settings.mutate({ auto_publish: false, enabled: true, version: connection.version })} busy={settings.isPending}>
                Turn publishing on
              </Button>
            </div>
          )}
        </div>
      )}
      <div className="pb-auto">
        <div className="pb-auto-copy">
          <span id="pb-auto-label">Publish changes automatically</span>
          <span className="pg-note">
            {uploadUnavailableReason
              ? 'Nothing is uploaded while publishing is off.'
              : connection.auto_publish
                ? 'Every change that goes live in Sill is uploaded.'
              : off
                ? 'Turn publishing on before choosing automatic publishing.'
                : mayUseAutomatic
                  ? 'Nothing is uploaded until you press Publish now.'
                  : 'Automatic publishing turns on after the first successful publish started by hand.'}
          </span>
        </div>
        <Switch
          checked={connection.auto_publish}
          disabled={!mayManage || !mayUseAutomatic || off || settings.isPending}
          onCheckedChange={(next) => {
            if (settingsBusy.current) return;
            settingsBusy.current = true;
            settings.mutate({ auto_publish: next, enabled: connection.enabled, version: connection.version });
          }}
          aria-labelledby="pb-auto-label"
        >
          <span className="ui-sr">Publish changes automatically</span>
        </Switch>
      </div>
      {changedElsewhere && <ChangedElsewhereNotice />}
      {settingsError && !keyUnreadable && (
        <p role="alert" className="pg-alert">
          {settingsError}
        </p>
      )}
      {mayManage && !publishing && (
        <div className="pg-row">
          <Dialog
            open={replaceOpen}
            onOpenChange={openReplaceDialog}
            trigger={<Button variant={keyRefused || keyUnreadable ? 'primary' : 'secondary'}>Replace key</Button>}
            title={`Replace the ${host.name} key`}
            description={`The new key is checked by ${host.name} before it replaces the saved one. It is never shown again.`}
          >
            <ReplaceKeyForm host={host} open={replaceOpen} version={replaceVersion} onClose={() => setReplaceOpen(false)} onConflict={() => onChangedElsewhere(true)} />
          </Dialog>
          <Dialog
            open={disconnectOpen}
            onOpenChange={openDisconnectDialog}
            trigger={<Button variant="danger">Disconnect</Button>}
            role="alertdialog"
            title={`Disconnect ${host.name}?`}
            description={`Sill deletes the key and stops publishing there. The site stays online at ${connection.address} until you remove it at ${host.name}.`}
          >
            <div className="pg-row pg-end">
              <Button onClick={() => setDisconnectOpen(false)}>Keep connected</Button>
              <Button variant="danger" onClick={() => disconnect.mutate()} busy={disconnect.isPending}>
                {disconnect.isPending ? 'Disconnecting…' : 'Disconnect'}
              </Button>
            </div>
          </Dialog>
        </div>
      )}
    </Card>
  );
}


function publishFailureText(reason: string, lastPublishedAt: string | null): string {
  const lastGood = lastPublishedAt ? ` Visitors still see the version from ${formatDateTime(lastPublishedAt)}.` : ' No version has been uploaded yet.';
  if (reason === PAGES_TOKEN_REFUSED) {
    return `Cloudflare Pages refused the key, so nothing was uploaded. It may have expired or been deleted. Replace the key, then publish again.${lastGood}`;
  }
  if (reason === PAGES_TOO_LARGE) {
    return `The site is too large for Cloudflare Pages, which takes at most 20,000 files of up to 25 MiB each. Make the site smaller, then publish again. For another host, create the files under Host it yourself.${lastGood}`;
  }
  if (reason === PAGES_PROJECT_MISSING) {
    return 'The Cloudflare Pages project no longer exists. Create it at Cloudflare, then disconnect and connect again, or disconnect and connect another one.';
  }
  if (reason === PAGES_PROJECT_REPLACED) {
    return 'The project at Cloudflare is not the one that was connected. Disconnect, then connect again.';
  }
  if (reason === PAGES_TIMED_OUT) {
    return `The upload to Cloudflare Pages took too long, so nothing was uploaded. Publish again. If it keeps happening, check the server’s connection to Cloudflare.${lastGood}`;
  }
  if (reason === PAGES_NOT_SIGNED_IN) {
    return `Cloudflare Pages was not signed in, so nothing was uploaded. Replace the key, then publish again.${lastGood}`;
  }
  if (reason === PAGES_FAILED) {
    return `The upload to Cloudflare Pages failed, so nothing was uploaded. Publish again. The server log has the details.${lastGood}`;
  }
  return `${reason || 'The publish failed.'}${lastGood}`;
}


const ReplaceKeySchema = z.object({ key: z.string() });
type ReplaceKeyValues = z.infer<typeof ReplaceKeySchema>;

function ReplaceKeyForm({ host, open, version, onClose, onConflict }: { host: ReturnType<typeof publishingHost>; open: boolean; version: string; onClose: () => void; onConflict: () => void }) {
  const queryClient = useQueryClient();
  const [busy, setBusy] = useState(false);
  const {
    register,
    handleSubmit,
    reset,
    setError,
    clearErrors,
    formState: { errors },
  } = useForm<ReplaceKeyValues>({ resolver: zodResolver(ReplaceKeySchema), defaultValues: { key: '' } });

  useEffect(() => {
    if (!open) reset({ key: '' });
    // reset's identity changes with each render; the dialog's open state is the boundary.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open]);

  const submit = handleSubmit(async (values) => {
    clearErrors();
    setBusy(true);
    try {
      await replacePublishingHostKey(values.key, version);
      reset({ key: '' });
      await queryClient.invalidateQueries({ queryKey: publishingHostKeys.status() });
      onClose();
    } catch (err) {
      if (err instanceof ApiError && err.status === 409) {
        onConflict();
        reset({ key: '' });
        await queryClient.invalidateQueries({ queryKey: publishingHostKeys.status() });
        onClose();
      } else {
        applyServerErrors(err, setError, ['key']);
      }
    } finally {
      setBusy(false);
    }
  });

  return (
    <form noValidate onSubmit={(event) => event.preventDefault()}>
      <FormAlert errors={errors} />
      <p className="pg-note">{host.keyNote}</p>
      {host.guide && <p><a href={host.guide} target="_blank" rel="noreferrer">{host.guideLabel}</a></p>}
      <Field label="New API token" error={errors.key?.message} description="Stored encrypted and never shown again.">
        <Input type="password" autoComplete="off" spellCheck={false} {...register('key')} />
      </Field>
      <div className="pg-row">
        <Button variant="primary" onClick={() => void submit()} busy={busy}>
          {busy ? 'Replacing…' : `Replace ${host.name} key`}
        </Button>
        <Button onClick={onClose}>Cancel</Button>
      </div>
    </form>
  );
}

function safeHostAddress(address: string): string | undefined {
  try {
    const url = new URL(address);
    return url.protocol === 'https:' ? address : undefined;
  } catch {
    return undefined;
  }
}

const ConnectSchema = z.object({
  key: z.string(),
  account_id: z.string(),
  project: z.string(),
});
type ConnectValues = z.infer<typeof ConnectSchema>;
const connectFields = ['key', 'account_id', 'project'] as const;

function ConnectHostForm({ host, open, onClose, onConflict }: { host: PublishingHost; open: boolean; onClose: () => void; onConflict: () => void }) {
  const queryClient = useQueryClient();
  const [projects, setProjects] = useState<PublishingHostProject[] | null>(null);
  const [checking, setChecking] = useState(false);
  const [connecting, setConnecting] = useState(false);
  const projectStepRef = useRef<HTMLDivElement | null>(null);
  const formRef = useRef<HTMLFormElement | null>(null);
  const {
    control,
    register,
    handleSubmit,
    reset,
    setError,
    clearErrors,
    setValue,
    formState: { errors },
  } = useForm<ConnectValues>({
    resolver: zodResolver(ConnectSchema),
    defaultValues: { key: '', account_id: '', project: '' },
  });

  // Projects and the accepted message belong to one token and account; a check
  // that answers after either changed is dropped.
  const typed = useRef(0);
  const discardCheck = () => {
    typed.current += 1;
    setProjects(null);
    setValue('project', '');
  };

  const clearSecret = () => {
    reset({ key: '', account_id: '', project: '' });
    setProjects(null);
  };

  useEffect(() => {
    if (!open) clearSecret();
    // reset's identity changes with each render; the dialog's open state is the boundary.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open]);

  // Before the paint: Check key, which had focus, is gone, and the dialog would take the focus a frame later.
  useLayoutEffect(() => {
    if (projects?.length) projectStepRef.current?.querySelector<HTMLElement>('[role="combobox"]')?.focus();
  }, [projects]);

  const keyError = errors.key?.message;
  useEffect(() => {
    if (!keyError) return;
    const input = formRef.current?.querySelector<HTMLInputElement>('input[name="key"]');
    input?.scrollIntoView({ block: 'center' });
    input?.focus();
  }, [keyError]);

  const check = handleSubmit(async (values) => {
    clearErrors();
    setChecking(true);
    const checked = typed.current;
    try {
      const result = await testPublishingHostKey({ kind: host.kind, key: values.key, ...(host.accountId ? { account_id: values.account_id } : {}) });
      if (checked !== typed.current) return;
      const list = result.projects ?? [];
      setProjects(list);
      setValue('project', list[0]?.[host.projectValue] ?? '');
    } catch (err) {
      if (checked !== typed.current) return;
      setProjects(null);
      applyServerErrors(err, setError, connectFields);
    } finally {
      setChecking(false);
    }
  });

  const connect = handleSubmit(async (values) => {
    clearErrors();
    setConnecting(true);
    try {
      await connectPublishingHost({ kind: host.kind, key: values.key, ...(host.accountId ? { account_id: values.account_id } : {}), project: values.project });
      clearSecret();
      await queryClient.invalidateQueries({ queryKey: publishingHostKeys.status() });
      onClose();
    } catch (err) {
      if (err instanceof ApiError && err.status === 409) {
        clearSecret();
        await queryClient.invalidateQueries({ queryKey: publishingHostKeys.status() });
        // The other reason for a 409 is a server that can't upload, which the card explains itself.
        if (queryClient.getQueryData(publishingHostStatusQuery.queryKey)?.upload_available !== false) onConflict();
        onClose();
      } else {
        applyServerErrors(err, setError, connectFields);
      }
    } finally {
      setConnecting(false);
    }
  });

  return (
    <form ref={formRef} className="pb-connect" noValidate onSubmit={(event) => event.preventDefault()}>
      <FormAlert errors={errors} />
      <section className="pb-step">
        <span className="pb-step-no" aria-hidden>1</span>
        <div className="pb-step-body">
          <h3>Create a key at {host.keyHost}</h3>
          <a href={host.keyPage} target="_blank" rel="noreferrer">
            Open API tokens at {host.keyHost}
          </a>
          <ol>
            {host.steps.map((step) => <li key={step}>{step}</li>)}
          </ol>
          <p className="pg-note">
            {host.keyNote}{' '}
            <a href={host.guide} target="_blank" rel="noreferrer">{host.guideLabel}</a>
          </p>
        </div>
      </section>
      <section className="pb-step">
        <span className="pb-step-no" aria-hidden>2</span>
        <div className="pb-step-body">
          <h3>Paste the key</h3>
          <Field label="API token" error={errors.key?.message} description="Stored encrypted and never shown again. You can replace or remove it at any time.">
            <Input type="password" autoComplete="off" spellCheck={false} {...register('key', { onChange: discardCheck })} />
          </Field>
          {host.accountId && <Field label="Account ID" error={errors.account_id?.message} description="Copy it from the Cloudflare dashboard's address bar.">
            <Input autoComplete="off" autoCapitalize="none" spellCheck={false} {...register('account_id', { onChange: discardCheck })} />
          </Field>}
          {projects?.length ? (
            <p role="status" className="pb-good">
              {host.accepted}
            </p>
          ) : (
            <>
              {projects && (
                <p role="status" className="pg-alert">
                  {host.empty}
                </p>
              )}
              <div className="pg-row">
                <Button variant="primary" onClick={() => void check()} busy={checking}>
                  {checking ? 'Checking…' : projects ? 'Check again' : 'Check key'}
                </Button>
              </div>
            </>
          )}
        </div>
      </section>
      {projects?.length ? (
        <section className="pb-step">
          <span className="pb-step-no" aria-hidden>3</span>
          <div className="pb-step-body">
            <h3>Choose the {host.project}</h3>
            <Controller
              control={control}
              name="project"
              render={({ field }) => (
                <div ref={projectStepRef}>
                  <Select
                    label={host.projectLabel}
                    options={projects.map((project) => ({ value: project[host.projectValue], label: project.name }))}
                    value={field.value}
                    onValueChange={field.onChange}
                    name={field.name}
                    description="Publishing replaces what is online there now."
                  />
                  {errors.project?.message && (
                    <p role="alert" className="ui-error">
                      {errors.project.message}
                    </p>
                  )}
                </div>
              )}
            />
            <div className="pg-row">
              <Button variant="primary" onClick={() => void connect()} busy={connecting}>
                {connecting ? 'Connecting…' : 'Connect'}
              </Button>
              <Button onClick={onClose}>Cancel</Button>
            </div>
          </div>
        </section>
      ) : (
        <Button onClick={onClose}>Cancel</Button>
      )}
    </form>
  );
}

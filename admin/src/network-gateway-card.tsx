import { zodResolver } from '@hookform/resolvers/zod';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import { ExternalLink } from 'lucide-react';
import { useEffect, useRef, useState } from 'react';
import { Controller, useForm } from 'react-hook-form';
import { z } from 'zod';
import { ApiError, errorText } from './api';
import {
  CHANGED_ELSEWHERE,
  checkGateway,
  confirmNetworkAccess,
  followRule,
  type Gateway,
  type GatewayCheck,
  type GatewaySettings,
  GUIDE_URL,
  type NetworkAccess,
  networkAccessKeys,
  type NetworkMode,
  refusalCode,
  saveNetworkAccess,
  shownElsewhere,
} from './network-access';
import { Attempts, ModeBadge, OffOnServer, Trial, waitOf } from './network-access-parts';
import { showToast } from './toast';
import { Badge } from './ui/Badge';
import { Button } from './ui/Button';
import { Field, FormAlert, Input } from './ui/Field';
import { Card } from './ui/Page';
import { Select } from './ui/Select';
import './network-access.css';

const GATEWAY_GUIDE = `${GUIDE_URL}#require-your-companys-sign-in-gateway`;

const PROVIDERS = [
  { value: 'cloudflare_access', label: 'Cloudflare Access' },
  { value: 'google_iap', label: 'Google Identity-Aware Proxy' },
];

// Why the person's own request would be refused, and what to compare.
const REASON: Record<Exclude<GatewayCheck['reason'], ''>, string> = {
  missing: "Your request didn't come through this gateway. Open the admin at the address your gateway protects, then check again.",
  malformed: "The gateway's pass on your request could not be read. Check that the right gateway is chosen.",
  wrong_audience: 'Your request passed the gateway for another application. Compare the audience.',
  wrong_issuer: 'Your request passed the gateway of another team. Compare the team domain.',
  expired: "The gateway's pass on your request has expired. Reload this page to sign in to the gateway again.",
  not_yet_valid: "The gateway's pass on your request is not valid yet. Check the clock of the server.",
  bad_signature: "The pass on your request was not signed by this gateway. Check that the gateway and its details are right.",
  keys_unavailable: "Sill could not get the gateway's public keys. Check the details, and that the server can reach the internet.",
};

// The API's texts for what only it checks, in words that say what to enter.
const FIELD_PROBLEM = {
  team_domain: 'Enter your team domain, such as your-team.cloudflareaccess.com.',
  cloudflare_access: 'Enter the 64 characters of the AUD tag: digits and the letters a to f.',
  google_iap: 'Enter the whole audience. It begins with /projects/ and a number.',
};

const SettingsSchema = z
  .object({ provider: z.enum(['cloudflare_access', 'google_iap']), team_domain: z.string().trim(), audience: z.string().trim().min(1, 'Enter the audience.') })
  .refine((v) => v.provider !== 'cloudflare_access' || v.team_domain !== '', { path: ['team_domain'], error: 'Enter the team domain.', when: () => true });
type SettingsValues = z.infer<typeof SettingsSchema>;

const asSettings = ({ provider, team_domain, audience }: SettingsValues): GatewaySettings =>
  provider === 'cloudflare_access' ? { provider, team_domain, audience } : { provider, audience };

// While a change waits for an answer, the question on the card says what happened.
function announce(saved: NetworkAccess) {
  if (!saved.confirm_by && saved.gateway.mode !== 'on') showToast(saved.gateway.mode === 'off' ? 'The company gateway is off.' : 'The company gateway only watches.');
}

export function CompanyGatewayCard({ access }: { access: NetworkAccess }) {
  const queryClient = useQueryClient();
  const [problem, setProblem] = useState('');
  const [ready, setReady] = useState(false);
  const now = useRef<HTMLDivElement>(null);
  const { gateway } = access;
  const fixed = access.source === 'configuration';
  const { confirmBy, shared } = waitOf(access, 'gateway');

  const follow = async (saved: NetworkAccess) => {
    await followRule(queryClient, saved);
    setReady(false);
    // The button that was pressed is gone with the state it belonged to.
    now.current?.focus();
  };
  const explain = (error: unknown) => {
    const code = refusalCode(error);
    if (error instanceof ApiError && error.status === 409) {
      // The server got its rule from the settings meanwhile, and the card says so.
      if (code !== 'network_access_configured') setProblem(CHANGED_ELSEWHERE);
      void queryClient.invalidateQueries({ queryKey: networkAccessKeys.rule() });
    } else if (code === 'gateway_pass_missing') setProblem(passProblem(error));
    else if (code === 'would_lock_out') setProblem('Your network is not in the list under Network access, so nothing was changed.');
    else if (!shownElsewhere(error)) setProblem(errorText(error));
  };
  const save = useMutation({
    mutationFn: (next: Gateway) =>
      saveNetworkAccess({ mode: access.mode, networks: access.networks.map(({ id, name, range, use }) => ({ id, name, range, use })), version: access.version, gateway: next }),
    meta: { errorToast: false },
    onMutate: () => setProblem(''),
    onSuccess: follow,
  });
  const confirm = useMutation({
    mutationFn: () => confirmNetworkAccess(access.version),
    meta: { errorToast: false },
    onMutate: () => setProblem(''),
    onSuccess: async (saved) => {
      await follow(saved);
      showToast(shared ? 'The change is kept.' : 'The company gateway stays on.');
    },
    onError: explain,
  });
  const busy = save.isPending || confirm.isPending;
  const setMode = (mode: NetworkMode) =>
    save.mutate({ ...gateway, mode }, { onSuccess: (saved) => announce(saved), onError: explain });

  return (
    <Card
      title="Company gateway"
      description="Accept only requests that passed your company's sign-in gateway. Sill checks the gateway's signature on every admin request."
      actions={ready && access.applied ? <Badge tone="vio">Ready</Badge> : <ModeBadge access={access} part="gateway" />}
      footer={
        <div className="net-foot">
          <span className="pg-note">People still sign in to Sill as usual after the gateway.</span>
          <a href={GATEWAY_GUIDE} target="_blank" rel="noreferrer">Gateway guide <ExternalLink size={13} aria-hidden /></a>
        </div>
      }
    >
      <div ref={now} role="group" aria-label="Company gateway now" tabIndex={-1} className="net-part">
        {problem && <p role="alert" className="pg-alert">{problem}</p>}
        {access.source === 'environment' && <OffOnServer />}
        {fixed && (
          <div role="note" className="net-notice net-fixed">
            <strong>Set in the server configuration</strong>
            <p>Change the gateway in <code>ADMIN_NETWORK_ACCESS</code> or <code>ADMIN_NETWORK_ACCESS_FILE</code>, then restart Sill.</p>
          </div>
        )}
        {confirmBy && (
          <Trial key={`trial ${access.version}`} access={access} part="gateway" confirmBy={confirmBy} busy={busy} onKeep={() => confirm.mutate()} onTurnOff={() => setMode('off')} />
        )}
        {access.applied && gateway.mode === 'watch' && <p className="pg-note">Nobody is refused. Sill counts the requests that come without a pass, so you can see what would stop working.</p>}
        {(fixed || gateway.mode === 'on') && <GatewayFacts gateway={gateway} />}
      </div>
      {!fixed && gateway.mode === 'on' && (
        <>
          <p className="pg-note">To change these values, choose Watch only first.</p>
          <div className="pg-row">
            <Button busy={busy} onClick={() => setMode('watch')}>Watch only</Button>
            {(!confirmBy || shared) && <Button busy={busy} onClick={() => setMode('off')}>Turn off</Button>}
          </div>
        </>
      )}
      {!fixed && gateway.mode !== 'on' && (
        <GatewayForm key={JSON.stringify(gateway)} gateway={gateway} busy={busy} onReady={setReady} onSave={(next) => save.mutateAsync(next)} onTurnOff={() => setMode('off')} onRefused={explain} />
      )}
      {access.applied && gateway.mode !== 'off' && <Attempts mode={gateway.mode} reason="gateway" />}
    </Card>
  );
}

function passProblem(error: unknown): string {
  const reason = error instanceof ApiError ? error.problem.reason : undefined;
  return Object.entries(REASON).find(([key]) => key === reason)?.[1] ?? REASON.missing;
}

function GatewayFacts({ gateway }: { gateway: Gateway }) {
  if (!gateway.provider) return <p className="net-none">No gateway in the configuration.</p>;
  return (
    <dl className="net-facts">
      <div><dt>Gateway</dt><dd>{PROVIDERS.find((p) => p.value === gateway.provider)?.label}</dd></div>
      {gateway.team_domain && <div><dt>Team domain</dt><dd className="net-range">{gateway.team_domain}</dd></div>}
      <div><dt>Audience</dt><dd className="net-range">{gateway.audience}</dd></div>
    </dl>
  );
}

type GatewayFormProps = {
  gateway: Gateway;
  busy: boolean;
  onReady: (ready: boolean) => void;
  onSave: (next: Gateway) => Promise<NetworkAccess>;
  onTurnOff: () => void;
  onRefused: (error: unknown) => void;
};

function GatewayForm({ gateway, busy, onReady, onSave, onTurnOff, onRefused }: GatewayFormProps) {
  const {
    control,
    register,
    handleSubmit,
    setError,
    setValue,
    watch,
    formState: { errors, isDirty },
  } = useForm<SettingsValues>({
    resolver: zodResolver(SettingsSchema),
    defaultValues: { provider: gateway.provider ?? 'cloudflare_access', team_domain: gateway.team_domain ?? '', audience: gateway.audience ?? '' },
  });
  const [answer, setAnswer] = useState<string | GatewayCheck>();
  const check = useMutation({ mutationFn: checkGateway, meta: { errorToast: false } });
  const provider = watch('provider');
  const passed = typeof answer === 'object' && answer.passed;
  const waiting = busy || check.isPending;

  const gone = useRef(false);
  const show = (next: string | GatewayCheck | undefined) => {
    if (gone.current) return;
    setAnswer(next);
    onReady(typeof next === 'object' && next.passed);
  };
  // The form goes when somebody else changes the gateway, and its answer with it,
  // also one that is still on its way.
  useEffect(() => {
    gone.current = false;
    return () => {
      gone.current = true;
      onReady(false);
    };
  }, [onReady]);
  // An answer is about the values it was asked for.
  const onChange = () => show(undefined);

  const refused = (error: unknown) => {
    show(undefined);
    if (refusalCode(error) === 'gateway_pass_missing') return show(passProblem(error));
    const fields = error instanceof ApiError ? error.errors.map((e) => e.field.replace(/^gateway\./, '')) : [];
    if (fields.includes('team_domain')) return setError('team_domain', { type: 'server', message: FIELD_PROBLEM.team_domain }, { shouldFocus: true });
    if (fields.includes('audience')) return setError('audience', { type: 'server', message: FIELD_PROBLEM[provider] }, { shouldFocus: true });
    onRefused(error);
  };
  const ask = handleSubmit(async (values) => {
    show(undefined);
    try {
      show(await check.mutateAsync(asSettings(values)));
    } catch (error) {
      refused(error);
    }
  });
  const store = (mode: 'watch' | 'on') =>
    handleSubmit(async (values) => {
      try {
        announce(await onSave({ mode, ...asSettings(values) }));
      } catch (error) {
        refused(error);
      }
    });

  return (
    <form className="net-form" aria-label="Company gateway" noValidate onSubmit={(event) => void ask(event)}>
      <FormAlert errors={errors} />
      <Controller
        control={control}
        name="provider"
        render={({ field }) => (
          <Select
            label="Gateway"
            options={PROVIDERS}
            value={field.value}
            disabled={waiting}
            onValueChange={(next) => {
              field.onChange(next);
              setValue('audience', next === gateway.provider ? (gateway.audience ?? '') : '', { shouldDirty: true });
              onChange();
            }}
          />
        )}
      />
      {provider === 'cloudflare_access' && (
        <Field label="Team domain" error={errors.team_domain?.message}>
          <Input autoComplete="off" autoCapitalize="none" spellCheck={false} placeholder="your-team.cloudflareaccess.com" readOnly={waiting} {...register('team_domain', { onChange })} />
        </Field>
      )}
      <Field
        label={provider === 'cloudflare_access' ? 'Application Audience (AUD) tag' : 'Audience'}
        error={errors.audience?.message}
        description={provider === 'cloudflare_access' ? 'In Cloudflare: Zero Trust, Access controls, Applications, your application, Additional settings.' : 'In Google Cloud: Identity-Aware Proxy, the menu beside the resource that serves the admin. It begins with /projects/.'}
      >
        <Input className="net-range" autoComplete="off" autoCapitalize="none" spellCheck={false} readOnly={waiting} {...register('audience', { onChange })} />
      </Field>
      <div role="status" className="net-answers">
        {typeof answer === 'object' && answer.passed && <p className="pg-ok">Your own request just passed this gateway as {answer.subject}. It is safe to turn on.</p>}
        {typeof answer === 'object' && !answer.passed && <p className="pg-alert">{answer.reason ? REASON[answer.reason] : REASON.missing}</p>}
        {typeof answer === 'string' && <p className="pg-alert">{answer}</p>}
      </div>
      <div className="pg-row">
        {passed && <Button variant="primary" busy={busy} onClick={() => void store('on')()}>Turn on</Button>}
        <Button type="submit" variant={passed ? 'secondary' : 'primary'} busy={waiting}>{answer ? 'Check again' : 'Check my request'}</Button>
        {(gateway.mode === 'off' || isDirty) && <Button busy={waiting} onClick={() => void store('watch')()}>{gateway.mode === 'off' ? 'Watch only' : 'Save'}</Button>}
        {gateway.mode === 'watch' && <Button busy={waiting} onClick={onTurnOff}>Turn off</Button>}
      </div>
    </form>
  );
}

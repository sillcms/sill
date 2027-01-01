import { zodResolver } from '@hookform/resolvers/zod';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { ExternalLink } from 'lucide-react';
import { type FormEvent, useEffect, useRef, useState } from 'react';
import { Controller, useForm } from 'react-hook-form';
import { z } from 'zod';
import { ApiError, errorText, whileOwnedBy } from './api';
import { formatDateTime } from './format';
import {
  ATTEMPTS_LIMIT,
  attemptText,
  checkNetworkAddress,
  confirmNetworkAccess,
  GUIDE_URL,
  isAddress,
  isRange,
  type NetworkAccess,
  type NetworkAccessAttempt,
  type NetworkAccessCheck,
  type NetworkAccessInput,
  networkAccessKeys,
  type NetworkAccessNetwork,
  networkAttemptsQuery,
  type NetworkMode,
  readNetworkAccess,
  refusalCode,
  saveNetworkAccess,
  shownRange,
} from './network-access';
import { isNetworkRefusal } from './network-block';
import { countdown, pageOwner } from './session-expiry';
import { showToast } from './toast';
import { Badge } from './ui/Badge';
import { Button } from './ui/Button';
import { RadioCard, RadioGroup } from './ui/Choice';
import { Field, FormAlert, Input } from './ui/Field';
import { Dialog } from './ui/Overlay';
import { Card, LoadError } from './ui/Page';
import { Select } from './ui/Select';
import './network-access.css';

const USES = [
  { value: 'all', label: 'People and API tokens' },
  { value: 'tokens', label: 'API tokens only' },
];
const isMode = (value: string): value is NetworkMode => value === 'off' || value === 'watch' || value === 'on';
const asInput = ({ id, name, range, use }: NetworkAccessNetwork) => ({ id, name, range, use });

// Errors the person already sees somewhere else: the closed proof dialog, the
// page over the admin, or the sign-in dialog.
const shownElsewhere = (error: unknown) =>
  error instanceof ApiError && (error.proofCancelled || error.status === 401 || isNetworkRefusal(error.problem));

// The rule would lock the person out, and where they are now is not known.
class AddressUnread extends Error {}

export function NetworkAccessCard({ access }: { access: NetworkAccess }) {
  const queryClient = useQueryClient();
  const [choice, setChoice] = useState<NetworkMode>();
  const [adding, setAdding] = useState<{ range: string }>();
  const [lockOut, setLockOut] = useState(false);
  const [problem, setProblem] = useState('');
  const now = useRef<HTMLDivElement>(null);
  const mode = choice ?? access.mode;

  // The footer's buttons are disabled once nothing is left to save, and a
  // disabled button loses the focus. What changed stands at the top.
  const settle = () => {
    setChoice(undefined);
    now.current?.focus();
  };
  const follow = async (saved: NetworkAccess) => {
    // A read that began before the change would bring the old rule back.
    await queryClient.cancelQueries({ queryKey: networkAccessKeys.rule() });
    queryClient.setQueryData(networkAccessKeys.rule(), saved);
    void queryClient.invalidateQueries({ queryKey: networkAccessKeys.attempts() });
  };
  // The dialog about a lock-out offers to add the person's address, and the
  // refused one may be newer than the one on the page. Reading it is part of
  // the request, so the buttons wait for it too.
  const withPresentAddress = async (request: Promise<NetworkAccess>) => {
    const owner = pageOwner.get();
    try {
      return await request;
    } catch (error) {
      if (refusalCode(error) !== 'would_lock_out') throw error;
      const present = await readNetworkAccess()
        .catch((failure: unknown) => {
          throw shownElsewhere(failure) ? failure : new AddressUnread();
        })
        .finally(() => whileOwnedBy(owner));
      await queryClient.cancelQueries({ queryKey: networkAccessKeys.rule() });
      queryClient.setQueryData(networkAccessKeys.rule(), present);
      throw error;
    }
  };
  // True when the error needs no further message from the caller.
  const explain = (error: unknown): boolean => {
    if (error instanceof AddressUnread) {
      setAdding(undefined);
      setProblem('This would lock you out, so nothing was changed. Your present address could not be read. Try again.');
      return true;
    }
    const code = refusalCode(error);
    if (code === 'would_lock_out') {
      setAdding(undefined);
      setLockOut(true);
      return true;
    }
    const conflict = error instanceof ApiError && error.status === 409;
    if (conflict || code === 'proxy_not_trusted') {
      setAdding(undefined);
      setChoice(undefined);
      // The server got its rule from the settings meanwhile, and the card says so.
      if (conflict && code !== 'network_access_configured') setProblem('Someone else changed this rule. This is the newest version; make your change again if it is still needed.');
      void queryClient.invalidateQueries({ queryKey: networkAccessKeys.rule() });
      return true;
    }
    return shownElsewhere(error);
  };

  const save = useMutation({
    mutationFn: (rule: NetworkAccessInput) => withPresentAddress(saveNetworkAccess(rule)),
    meta: { errorToast: false },
    onMutate: () => setProblem(''),
    onSuccess: follow,
  });
  const confirm = useMutation({
    mutationFn: (version: string) => withPresentAddress(confirmNetworkAccess(version)),
    meta: { errorToast: false },
    onMutate: () => setProblem(''),
    onSuccess: async (saved) => {
      await follow(saved);
      showToast('Network access stays on.');
    },
    onError: (error) => {
      if (!explain(error)) setProblem(errorText(error));
    },
  });
  const busy = save.isPending || confirm.isPending;
  const input = (change: Partial<NetworkAccessInput>): NetworkAccessInput => ({
    mode: access.mode,
    networks: access.networks.map(asInput),
    version: access.version,
    ...change,
  });
  const change = (next: Partial<NetworkAccessInput>, done?: (saved: NetworkAccess) => void) =>
    save.mutate(input(next), {
      ...(done && { onSuccess: done }),
      onError: (error) => {
        if (!explain(error)) setProblem(errorText(error));
      },
    });
  const saveMode = (next: NetworkMode) =>
    change({ mode: next }, (saved) => {
      settle();
      if (!saved.confirm_by) showToast('Network access saved.');
    });
  const turnOff = () =>
    change({ mode: 'off' }, () => {
      settle();
      showToast('Network access is off.');
    });
  const remove = (network: NetworkAccessNetwork) =>
    change({ networks: access.networks.filter((n) => n.id !== network.id).map(asInput) });

  const own = access.networks.find((n) => n.id === access.network);
  const proxy = access.proxy;
  const fixed = access.source === 'configuration';
  return (
    <Card
      title="Network access"
      description="Open the admin only from networks you trust, such as your company VPN. Your public site stays open to everyone."
      actions={<ModeBadge access={access} />}
      footer={!fixed && (
        <>
          <Button busy={busy} disabled={mode === access.mode} onClick={settle}>Discard</Button>
          <Button variant="primary" busy={busy} disabled={mode === access.mode} onClick={() => saveMode(mode)}>Save</Button>
        </>
      )}
    >
      <div ref={now} role="group" aria-label="Network access now" tabIndex={-1} className="net-part">
        {problem && <p role="alert" className="pg-alert">{problem}</p>}
        {access.source === 'environment' && (
          <p role="note" className="net-notice">
            Turned off on the server with <code>ADMIN_NETWORK_ACCESS=off</code>. The rule below is not applied. To use it again, remove that setting and restart Sill.
          </p>
        )}
        {fixed && (
          <div role="note" className="net-notice net-fixed">
            <strong>Set in the server configuration</strong>
            <p>This rule comes from <code>ADMIN_NETWORK_ACCESS</code> or <code>ADMIN_NETWORK_ACCESS_FILE</code>. Change it there, then restart Sill. Here you can read it and check an address.</p>
            <p><a href={`${GUIDE_URL}#keep-the-allowed-networks-in-code`} target="_blank" rel="noreferrer">Rules in JSON, YAML or Terraform <ExternalLink size={13} aria-hidden /></a></p>
          </div>
        )}
        {proxy && <ProxyNotice proxy={proxy} />}
        {access.applied && access.confirm_by && (
          <Trial key={`trial ${access.version}`} confirmBy={access.confirm_by} busy={busy} onKeep={() => confirm.mutate(access.version)} onTurnOff={turnOff} />
        )}
        <div className="net-you">
          <span>You are at</span>
          <span className="net-range">{access.address}</span>
          {proxy ? <Badge tone="err">Your proxy, not you</Badge> : own ? <Badge tone="ok">In {own.name}</Badge> : access.networks.length > 0 && <Badge>Not in the list</Badge>}
        </div>
      </div>
      <div className="ui-field">
        <span className="ui-label">Who can open the admin</span>
        <RadioGroup label="Who can open the admin" value={fixed ? access.mode : mode} onValueChange={(next) => isMode(next) && setChoice(next)}>
          <RadioCard value="off" disabled={fixed} title="Anyone who can sign in" description="No check of the network." />
          <RadioCard value="watch" disabled={fixed || !!proxy} title="Watch only" description="Blocks nobody. Shows who would be blocked, so you can complete the list first." />
          <RadioCard value="on" disabled={fixed || !!proxy} title="Only from allowed networks" description="Everyone else sees a page that asks them to connect to the VPN." />
        </RadioGroup>
      </div>
      <section className="net-part" aria-labelledby="net-list">
        <div className="net-head">
          <h3 id="net-list">Allowed networks</h3>
          {!fixed && <Button busy={busy} onClick={() => setAdding({ range: '' })}>Add network</Button>}
        </div>
        {access.networks.length === 0 ? (
          <p className="net-none">{fixed ? 'No networks in the configuration.' : 'No networks yet. Start with the address your company VPN uses on the internet.'}</p>
        ) : (
          <ul className="net-list net-networks">
            {access.networks.map((network) => (
              <li key={network.id}>
                <div className="net-name">
                  <strong>{network.name}</strong>
                  <span className="net-range">{shownRange(network.range)}</span>
                </div>
                <div className="net-use">
                  <span>{USES.find((u) => u.value === network.use)?.label}</span>
                  {!fixed && <span className="pg-note">{network.last_used_at ? `Used ${formatDateTime(network.last_used_at)}` : 'Not used yet'}</span>}
                </div>
                {!fixed && <Button variant="ghost" aria-label={`Remove ${network.name}`} busy={busy} onClick={() => remove(network)}>Remove</Button>}
              </li>
            ))}
          </ul>
        )}
      </section>
      {access.networks.length > 0 && <CheckAddress key={`check ${access.version}`} networks={access.networks} />}
      {access.applied && access.mode !== 'off' && <Attempts mode={access.mode} />}
      <p className="pg-note">
        Locked out? Set <code>ADMIN_NETWORK_ACCESS=off</code> on the server and restart Sill.{' '}
        <a href={GUIDE_URL} target="_blank" rel="noreferrer">Network access guide <ExternalLink size={13} aria-hidden /></a>
      </p>
      <AddNetwork
        open={adding}
        address={proxy ? undefined : access.address}
        busy={busy}
        onClose={() => setAdding(undefined)}
        onAdd={(network) => save.mutateAsync(input({ networks: [...access.networks.map(asInput), network] }))}
        onRefused={explain}
        existing={access.networks}
      />
      <Dialog
        open={lockOut}
        onOpenChange={setLockOut}
        role="alertdialog"
        size="sm"
        title="This would lock you out"
        description={<>You are at <span className="net-range">{access.address}</span>, and no network for people would include it. Connect to the VPN and try again from there, or add your address. Nothing was changed.</>}
        footer={
          <>
            <Button onClick={() => setLockOut(false)}>Cancel</Button>
            <Button
              variant="primary"
              onClick={() => {
                setLockOut(false);
                setAdding({ range: access.address });
              }}
            >
              Add my address
            </Button>
          </>
        }
      />
    </Card>
  );
}

function ModeBadge({ access }: { access: NetworkAccess }) {
  if (!access.applied) return <Badge tone="warn">Off on the server</Badge>;
  if (access.confirm_by) return <Badge tone="vio">On, not confirmed</Badge>;
  if (access.mode === 'on') return <Badge tone="ok">On</Badge>;
  return access.mode === 'watch' ? <Badge tone="vio">Watch only</Badge> : <Badge>Off</Badge>;
}

function ProxyNotice({ proxy }: { proxy: string }) {
  return (
    <div role="note" className="pg-alert net-proxy">
      <strong>Sill can't tell people apart yet</strong>
      <p>Every request seems to come from {proxy}, the address of your proxy. A list would let everyone in or lock everyone out, so it can't be turned on.</p>
      <p>
        Add <code>{proxy}{proxy.includes(':') ? '/128' : '/32'}</code> to <code>TRUSTED_PROXIES</code> on the server and restart Sill. Then this page shows your real address.
      </p>
      <p><a href={`${GUIDE_URL}#check-that-sill-sees-peoples-own-addresses`} target="_blank" rel="noreferrer">How to set up the proxy <ExternalLink size={13} aria-hidden /></a></p>
    </div>
  );
}

const WAIT_MS = 10 * 60_000;

// The server decides when the wait is over; this only shows it. A computer
// clock that is behind would otherwise promise more than the 10 minutes.
function Trial({ confirmBy, busy, onKeep, onTurnOff }: { confirmBy: string; busy: boolean; onKeep: () => void; onTurnOff: () => void }) {
  const queryClient = useQueryClient();
  const left = () => Math.min(WAIT_MS, Math.max(0, Date.parse(confirmBy) - Date.now()));
  const [remaining, setRemaining] = useState(left);
  useEffect(() => {
    const id = window.setInterval(() => {
      const next = Math.min(WAIT_MS, Math.max(0, Date.parse(confirmBy) - Date.now()));
      setRemaining(next);
      if (next > 0) return;
      window.clearInterval(id);
      void queryClient.invalidateQueries({ queryKey: networkAccessKeys.all });
    }, 1000);
    return () => window.clearInterval(id);
  }, [confirmBy, queryClient]);
  const minutes = Math.ceil(remaining / 60_000);
  return (
    <div className="net-notice net-trial">
      <div>
        <strong>It works for you. Keep it on?</strong>
        <p aria-hidden>Without your answer, Sill goes back to the rule from before in <span className="net-time">{countdown(remaining)}</span>. This is in case you locked yourself out.</p>
        {/* Changes once a minute, so a screen reader doesn't read out every second. */}
        <p className="ui-sr" role="status">Keep network access on? Without your answer, Sill goes back to the rule from before in {minutes === 1 ? '1 minute' : `${minutes} minutes`}.</p>
      </div>
      <div className="pg-row">
        <Button variant="primary" busy={busy} onClick={onKeep}>Keep it on</Button>
        <Button busy={busy} onClick={onTurnOff}>Turn off</Button>
      </div>
    </div>
  );
}

const NetworkSchema = z.object({
  name: z.string().trim().min(1, 'Give the network a name.').max(80, 'Use at most 80 characters.'),
  range: z.string().trim().refine(isRange, 'Enter an address such as 203.0.113.7 or a range such as 203.0.113.0/28.'),
  use: z.enum(['all', 'tokens']),
});
type NetworkValues = z.infer<typeof NetworkSchema>;
type NewNetwork = NetworkAccessInput['networks'][number];

// The API's short texts for what only it can know, in words that say what to do.
const RANGE_PROBLEM: Record<string, string> = {
  'duplicate network range': 'This address or range is already in the list.',
  'network overlaps a trusted proxy': "Sill treats this address as a proxy (TRUSTED_PROXIES), so it can't be in the list.",
  'range must be at least /8 for IPv4 or /16 for IPv6': 'This range is too wide. Use /8 or narrower, or /16 or narrower for IPv6.',
  'invalid network range': 'Enter an address such as 203.0.113.7 or a range such as 203.0.113.0/28.',
};

type AddNetworkProps = {
  open: { range: string } | undefined;
  address: string | undefined;
  busy: boolean;
  existing: NetworkAccessNetwork[];
  onClose: () => void;
  onAdd: (network: NewNetwork) => Promise<NetworkAccess>;
  onRefused: (error: unknown) => boolean;
};

function AddNetwork(props: AddNetworkProps) {
  const { open, busy, onClose } = props;
  return (
    <Dialog open={open !== undefined} onOpenChange={(next) => !next && !busy && onClose()} title="Add a network">
      {open && <AddNetworkForm {...props} open={open} />}
    </Dialog>
  );
}

function AddNetworkForm({ open, address, busy, existing, onClose, onAdd, onRefused }: AddNetworkProps & { open: { range: string } }) {
  const {
    control,
    register,
    handleSubmit,
    setError,
    setValue,
    formState: { errors },
  } = useForm<NetworkValues>({ resolver: zodResolver(NetworkSchema), defaultValues: { name: '', range: open.range, use: 'all' } });
  const submit = handleSubmit(async (values) => {
    try {
      await onAdd({ id: crypto.randomUUID(), ...values });
    } catch (error) {
      if (onRefused(error)) return;
      const refused = error instanceof ApiError ? error.errors[0] : undefined;
      const [, index, part] = /^networks\.(\d+)\.(name|range)$/.exec(refused?.field ?? '') ?? [];
      const message = refused ? (RANGE_PROBLEM[refused.message] ?? refused.message) : errorText(error);
      const other = index === undefined ? undefined : existing[Number(index)];
      if (!other && (part === 'name' || part === 'range')) setError(part, { type: 'server', message }, { shouldFocus: true });
      else setError('root.server', { type: 'server', message: other ? `${other.name}: ${message}` : message });
      return;
    }
    onClose();
    showToast('Network added.');
  });
  return (
    <form className="net-form" aria-label="Add a network" noValidate onSubmit={(event) => void submit(event)}>
      <FormAlert errors={errors} />
      <Field label="Name" error={errors.name?.message}>
        <Input autoComplete="off" placeholder="Office VPN" {...register('name')} />
      </Field>
      <Field
        label="Address or range"
        error={errors.range?.message}
        description="The fixed address your VPN uses on the internet. Your IT team knows it. Not one that starts with 10. or 192.168., unless the server is inside your network."
      >
        <Input className="net-range" autoComplete="off" autoCapitalize="none" spellCheck={false} placeholder="203.0.113.0/28" {...register('range')} />
      </Field>
      {address && (
        <div>
          <Button onClick={() => setValue('range', address, { shouldValidate: true })}>Use my address, {address}</Button>
        </div>
      )}
      <Controller
        control={control}
        name="use"
        render={({ field }) => <Select label="Who may use it" options={USES} value={field.value} onValueChange={field.onChange} />}
      />
      <div className="pg-row pg-end">
        <Button busy={busy} onClick={onClose}>Cancel</Button>
        <Button type="submit" variant="primary" busy={busy}>Add network</Button>
      </div>
    </form>
  );
}

function CheckAddress({ networks }: { networks: NetworkAccessNetwork[] }) {
  const [address, setAddress] = useState('');
  const [invalid, setInvalid] = useState(false);
  const check = useMutation({ mutationFn: checkNetworkAddress, meta: { errorToast: false } });
  const submit = (event: FormEvent) => {
    event.preventDefault();
    const value = address.trim();
    const wrong = !isAddress(value);
    setInvalid(wrong);
    if (wrong) check.reset();
    else check.mutate(value);
  };
  return (
    <form className="net-part" aria-label="Check an address" noValidate onSubmit={submit}>
      <div className="net-check">
        <Field label="Check an address" error={invalid ? 'Enter one IP address, such as 203.0.113.7.' : undefined}>
          <Input className="net-range" autoComplete="off" autoCapitalize="none" spellCheck={false} placeholder="203.0.113.7" value={address} onChange={(e) => setAddress(e.target.value)} />
        </Field>
        <Button type="submit" busy={check.isPending}>Check</Button>
      </div>
      <div role="status" className="net-answers">
        {check.data && check.variables && <CheckAnswer address={check.variables} answer={check.data} name={networks.find((n) => n.id === check.data.network)?.name ?? ''} />}
        {check.error && !shownElsewhere(check.error) && <p className="pg-alert">{errorText(check.error)}</p>}
      </div>
    </form>
  );
}

function CheckAnswer({ address, answer, name }: { address: string; answer: NetworkAccessCheck; name: string }) {
  if (answer.allowed_for_people) return <p className="pg-ok">{address} may open the admin. It belongs to {name}.</p>;
  if (answer.allowed_for_tokens) return <p className="net-notice">Only API tokens may connect from {address}, through {name}. People would be blocked.</p>;
  return <p className="pg-alert">{address} would be blocked. It is in none of the allowed networks.</p>;
}

const FIRST_ROWS = 10;

// What happened to the requests of a row, when the list's title doesn't say it:
// the rule can change between watching and blocking during a day.
function outcome(mode: NetworkMode, { count, blocked_count }: NetworkAccessAttempt): string | undefined {
  if (blocked_count > 0 && blocked_count < count) return `${blocked_count.toLocaleString('en-US')} blocked, ${(count - blocked_count).toLocaleString('en-US')} let in`;
  if (mode === 'on' && blocked_count === 0) return 'Let in: it was watch only then';
  return mode === 'watch' && blocked_count > 0 ? 'Blocked: the rule was on then' : undefined;
}

function Attempts({ mode }: { mode: NetworkMode }) {
  // Not refreshed on a timer: a read of this list counts as activity, and the
  // page would keep an unattended session signed in.
  const { data, isPending, isFetching, isRefetchError, refetch } = useQuery(networkAttemptsQuery);
  const [all, setAll] = useState(false);
  const rows = all ? data : data?.slice(0, FIRST_ROWS);
  return (
    <section className="net-part" aria-labelledby="net-attempts">
      <div className="net-head">
        <h3 id="net-attempts">{mode === 'watch' ? 'Would have been blocked, last 7 days' : 'Blocked, last 7 days'}</h3>
        {data && <Button busy={isFetching} onClick={() => void refetch()}>Refresh</Button>}
      </div>
      {isRefetchError && <p role="alert" className="pg-alert">Could not refresh the list. It may be out of date.</p>}
      {isPending ? (
        <span className="pg-skel" aria-hidden />
      ) : !data || !rows ? (
        <LoadError what="the list" onRetry={() => void refetch()} />
      ) : data.length === 0 ? (
        <p className="pg-note">Nobody so far. New attempts are counted once a minute.</p>
      ) : (
        <>
          <ul className="net-list">
            {rows.map((row) => (
              <li key={`${row.address} ${row.kind} ${row.subject} ${row.day} ${row.reason}`}>
                {row.kind !== 'other' && <span className="net-name net-range">{row.address}</span>}
                <span className="net-what">
                  {attemptText(row)}
                  {outcome(mode, row) && <span className="pg-note">{outcome(mode, row)}</span>}
                </span>
                <span className="pg-note net-when">{formatDateTime(row.last_at)}</span>
              </li>
            ))}
          </ul>
          {!all && data.length > FIRST_ROWS && <div><Button size="sm" onClick={() => setAll(true)}>Show all {data.length}</Button></div>}
          {all && data.length === ATTEMPTS_LIMIT && <p className="pg-note">The newest {ATTEMPTS_LIMIT} are shown.</p>}
        </>
      )}
    </section>
  );
}

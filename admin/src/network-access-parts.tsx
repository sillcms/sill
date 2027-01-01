import { useQuery, useQueryClient } from '@tanstack/react-query';
import { useEffect, useId, useState } from 'react';
import { formatDateTime } from './format';
import { ATTEMPTS_LIMIT, attemptText, type NetworkAccess, type NetworkAccessAttempt, networkAccessKeys, networkAttemptsQuery, type NetworkMode } from './network-access';
import { countdown } from './session-expiry';
import { Badge } from './ui/Badge';
import { Button } from './ui/Button';
import { LoadError } from './ui/Page';

// What the cards about allowed networks and the company gateway share. Both are
// parts of one rule, with one version and one ten-minute wait.

type Part = 'networks' | 'gateway';

// The server keeps one wait for the whole rule and doesn't say which part was
// changed. Turning the gateway off waits too when the networks are on.
function askingPart(access: NetworkAccess, part: Part): boolean {
  if (!access.applied || !access.confirm_by) return false;
  return part === 'networks' ? access.mode !== 'off' || access.networks.length > 0 : access.gateway.mode !== 'off' || !!access.gateway.provider;
}

// The deadline a part's card asks about, and whether the other card asks too.
export function waitOf(access: NetworkAccess, part: Part) {
  const confirmBy = askingPart(access, part) ? access.confirm_by : null;
  return { confirmBy, shared: askingPart(access, part === 'networks' ? 'gateway' : 'networks') };
}

const MODE_TEXT = { off: 'off', watch: 'watch only', on: 'on' } as const;

export function ModeBadge({ access, part }: { access: NetworkAccess; part: Part }) {
  const mode = part === 'networks' ? access.mode : access.gateway.mode;
  if (!access.applied) return <Badge tone="warn">Off on the server</Badge>;
  const name = { off: 'Off', watch: 'Watch only', on: 'On' }[mode];
  if (askingPart(access, part)) return <Badge tone="vio">{name}, not confirmed</Badge>;
  if (mode === 'on') return <Badge tone="ok">{name}</Badge>;
  return mode === 'watch' ? <Badge tone="vio">{name}</Badge> : <Badge>{name}</Badge>;
}

export function OffOnServer() {
  return (
    <p role="note" className="net-notice">
      Turned off on the server with <code>ADMIN_NETWORK_ACCESS=off</code>. The rule below is not applied. To use it again, remove that setting and restart Sill.
    </p>
  );
}

const WAIT_MS = 10 * 60_000;

// The server decides when the wait is over; this only shows it. A computer
// clock that is behind would otherwise promise more than the 10 minutes.
export function Trial({ access, part, confirmBy, busy, onKeep, onTurnOff }: { access: NetworkAccess; part: Part; confirmBy: string; busy: boolean; onKeep: () => void; onTurnOff: () => void }) {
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
  const { shared } = waitOf(access, part);
  const rule = `allowed networks ${MODE_TEXT[access.mode]}, company gateway ${MODE_TEXT[access.gateway.mode]}`;
  const what = part === 'networks' ? 'network access' : 'the company gateway';
  return (
    <div className="net-notice net-trial">
      <div>
        <strong>{shared ? 'It works for you. Keep this change?' : 'It works for you. Keep it on?'}</strong>
        <p>Your answer is for the whole rule: {rule}.</p>
        <p aria-hidden>Without your answer, Sill goes back to the rule from before in <span className="net-time">{countdown(remaining)}</span>. This is in case you locked yourself out.</p>
        {/* Changes once a minute, so a screen reader doesn't read out every second. */}
        <p className="ui-sr" role="status">{shared ? 'Keep this change?' : `Keep ${what} on?`} Without your answer, Sill goes back to the rule from before in {minutes === 1 ? '1 minute' : `${minutes} minutes`}.</p>
      </div>
      <div className="pg-row">
        <Button variant="primary" busy={busy} onClick={onKeep}>{shared ? 'Keep this change' : 'Keep it on'}</Button>
        {!shared && <Button busy={busy} onClick={onTurnOff}>Turn off</Button>}
      </div>
    </div>
  );
}

const FIRST_ROWS = 10;

// What happened to the requests of a row, when the list's title doesn't say it:
// the rule can change between watching and blocking during a day.
function outcome(mode: NetworkMode, { count, blocked_count }: NetworkAccessAttempt): string | undefined {
  if (blocked_count > 0 && blocked_count < count) return `${blocked_count.toLocaleString('en-US')} blocked, ${(count - blocked_count).toLocaleString('en-US')} let in`;
  if (mode === 'on' && blocked_count === 0) return 'Let in: it was watch only then';
  return mode === 'watch' && blocked_count > 0 ? 'Blocked: the rule was on then' : undefined;
}

export function Attempts({ mode, reason }: { mode: NetworkMode; reason: NetworkAccessAttempt['reason'] }) {
  // Not refreshed on a timer: a read of this list counts as activity, and the
  // page would keep an unattended session signed in.
  const { data: newest, isPending, isFetching, isRefetchError, refetch } = useQuery(networkAttemptsQuery);
  const [all, setAll] = useState(false);
  const headingId = useId();
  const data = newest?.filter((row) => row.reason === reason);
  const rows = all ? data : data?.slice(0, FIRST_ROWS);
  return (
    <section className="net-part" aria-labelledby={headingId}>
      <div className="net-head">
        <h3 id={headingId}>{mode === 'watch' ? 'Would have been blocked, last 7 days' : 'Blocked, last 7 days'}</h3>
        {data && <Button busy={isFetching} onClick={() => void refetch()}>Refresh</Button>}
      </div>
      {isRefetchError && <p role="alert" className="pg-alert">Could not refresh the list. It may be out of date.</p>}
      {isPending ? (
        <span className="pg-skel" aria-hidden />
      ) : !data || !rows ? (
        <LoadError what="the list" onRetry={() => void refetch()} />
      ) : data.length === 0 ? (
        <p className="pg-note">{newest?.length === ATTEMPTS_LIMIT ? `None among the newest ${ATTEMPTS_LIMIT} attempts.` : 'Nobody so far. New attempts are counted once a minute.'}</p>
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
          {(all || data.length <= FIRST_ROWS) && newest?.length === ATTEMPTS_LIMIT && <p className="pg-note">Taken from the newest {ATTEMPTS_LIMIT} attempts.</p>}
        </>
      )}
    </section>
  );
}

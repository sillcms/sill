import { keepPreviousData, useMutation, useQuery, useQueryClient, useSuspenseQuery } from '@tanstack/react-query';
import { createFileRoute, Link } from '@tanstack/react-router';
import { Download } from 'lucide-react';
import { z } from 'zod';
import {
  dismissSignInAlert,
  exportLoginHistory,
  LOGIN_HISTORY_PAGE_SIZE,
  LOGIN_METHODS,
  type LoginHistoryEntry,
  type LoginHistoryFilters,
  loginHistoryQuery,
  securityKeys,
  type SignInAlert,
  signInAlertsQuery,
} from '../../../account-security';
import { AccountSecurityPage } from '../../../account-security-layout';
import { sessionQuery } from '../../../api';
import { type OIDCProviderSummary, ssoProviderQuery } from '../../../sso';
import { isCalendarDate } from '../../../calendar';
import { saveFile } from '../../../entry-markdown';
import { formatDateTime } from '../../../format';
import { showToast } from '../../../toast';
import { Badge } from '../../../ui/Badge';
import { Button } from '../../../ui/Button';
import { Segmented } from '../../../ui/Choice';
import { Field, Input } from '../../../ui/Field';
import { Card, EmptyState, LoadError, PrevNext, Toolbar } from '../../../ui/Page';
import { Select } from '../../../ui/Select';
import '../../../account.css';

const day = z.string().refine(isCalendarDate).optional().catch(undefined);
const Search = z.object({
  page: z.number().int().positive().default(1).catch(1),
  result: z.enum(['signed_in', 'failed']).optional().catch(undefined),
  method: z.enum(['password', 'totp', 'recovery_code', 'reauth_password', 'reauth_totp', 'passkey', 'trusted_browser', 'oidc']).optional().catch(undefined),
  from: day,
  to: day,
});

export const Route = createFileRoute('/_app/account/login-history')({ validateSearch: Search, component: LoginHistoryPage });

function LoginHistoryPage() {
  const { data: profile } = useSuspenseQuery(sessionQuery);
  const search = Route.useSearch();
  const navigate = Route.useNavigate();
  const { page, ...filters } = search;
  const history = useQuery({ ...loginHistoryQuery(search), placeholderData: keepPreviousData });
  const alerts = useQuery(signInAlertsQuery);
  const sso = useQuery(ssoProviderQuery);
  const download = useMutation({
    mutationFn: () => exportLoginHistory(filters),
    onSuccess: saveFile,
    meta: { errorMessage: 'Could not download your login history.' },
  });
  // Typing a year sends one change per digit; replace keeps them out of Back.
  const setFilter = (patch: LoginHistoryFilters, replace = false) =>
    void navigate({ search: (prev) => ({ ...prev, ...patch, page: 1 }), replace });
  const goTo = (next: number) => void navigate({ search: (prev) => ({ ...prev, page: next }) });
  const filtered = Object.values(filters).some(Boolean);
  const { data: rows = [], totals, export_limit: limit = 0 } = history.data ?? {};
  const first = (page - 1) * LOGIN_HISTORY_PAGE_SIZE + 1;

  return (
    <AccountSecurityPage
      profile={profile}
      title="Login history"
      sub="Every time someone tried to sign in as you."
      actions={
        <Button size="sm" onClick={() => download.mutate()} busy={download.isPending} disabled={!totals?.total}>
          <Download size={14} aria-hidden />{download.isPending ? 'Downloading…' : 'Download CSV'}
        </Button>
      }
    >
      {alerts.isError && !alerts.data ? (
        <LoadError what="your sign-in alerts" onRetry={() => void alerts.refetch()} />
      ) : (
        alerts.data?.map((alert) => <AlertNote key={alert.id} alert={alert} viewingAs={Boolean(profile.impersonation)} />)
      )}
      <Toolbar>
        <Segmented
          label="Filter by result"
          value={search.result ?? ''}
          options={[{ value: '', label: 'All' }, { value: 'signed_in', label: 'Signed in' }, { value: 'failed', label: 'Failed' }]}
          onValueChange={(value) => setFilter({ result: Search.shape.result.parse(value || undefined) })}
        />
        <Select
          hideLabel
          label="Filter by method"
          value={search.method ?? ''}
          options={[{ value: '', label: 'All methods' }, ...Object.entries(LOGIN_METHODS).map(([value, label]) => ({ value, label }))]}
          onValueChange={(value) => setFilter({ method: Search.shape.method.parse(value || undefined) })}
        />
        <Field label="From" className="history-date">
          <Input type="date" value={search.from ?? ''} max={search.to} onChange={(e) => setFilter({ from: e.target.value || undefined }, true)} />
        </Field>
        <Field label="To" className="history-date">
          <Input type="date" value={search.to ?? ''} min={search.from} onChange={(e) => setFilter({ to: e.target.value || undefined }, true)} />
        </Field>
        {filtered && <Button size="sm" variant="ghost" onClick={() => void navigate({ search: { page: 1 } })}>Clear filters</Button>}
      </Toolbar>
      {history.isError && !history.data ? (
        <LoadError what="your login history" onRetry={() => void history.refetch()} />
      ) : !totals ? (
        <Card title="Login history">{[0, 1, 2].map((i) => <span key={i} className="pg-skel" />)}</Card>
      ) : (
        <>
          <p className="ui-help" role="status">
            {totals.total} {totals.total === 1 ? 'attempt' : 'attempts'}: {totals.signed_in} signed in, {totals.failed} failed.
            {totals.total > limit && ` The CSV has the newest ${limit.toLocaleString()}.`}
          </p>
          <div className="security-list" aria-busy={history.isPlaceholderData}>
            <div className="security-row security-row-head history-row" aria-hidden>
              <span>Time</span><span>Device</span><span>IP address</span><span>Method</span><span>Result</span>
            </div>
            {rows.length === 0 ? (
              <EmptyState title={filtered ? 'No sign-in attempts match these filters.' : 'No sign-in attempts yet.'} />
            ) : rows.map((entry) => (
              <div key={entry.id} className="security-row history-row">
                <span className="security-meta"><time dateTime={entry.created_at}>{formatDateTime(entry.created_at)}</time></span>
                <div className="security-device"><div><strong>{entry.device}</strong><small>{entry.user_agent || 'Device details unavailable'}</small></div></div>
                <span className="security-meta">{entry.ip_address || 'Not recorded'}</span>
                <span className="security-meta history-method">
                  {LOGIN_METHODS[entry.method]}
                  {loginProviderSuffix(entry.provider_key, sso.data?.providers)}
                </span>
                <span>{entry.success ? <Badge tone="ok">Signed in</Badge> : <Badge tone="err">Failed</Badge>}</span>
              </div>
            ))}
          </div>
          <PrevNext
            label={rows.length > 0 ? `${first}–${first + rows.length - 1} of ${totals.total}` : `Page ${page}`}
            onPrev={() => goTo(page - 1)}
            onNext={() => goTo(page + 1)}
            prevDisabled={page === 1}
            busy={history.isPlaceholderData}
            nextDisabled={page * LOGIN_HISTORY_PAGE_SIZE >= totals.total}
          />
        </>
      )}
    </AccountSecurityPage>
  );
}

function loginProviderSuffix(key: LoginHistoryEntry['provider_key'], providers: OIDCProviderSummary[] | undefined): string {
  if (!key) return '';
  return ' · ' + (providers?.find((provider) => provider.key === key)?.name ?? key);
}

function AlertNote({ alert, viewingAs }: { alert: SignInAlert; viewingAs: boolean }) {
  const queryClient = useQueryClient();
  const dismiss = useMutation({
    mutationFn: () => dismissSignInAlert(alert.id),
    onSuccess: () => {
      showToast('Alert dismissed.');
      return queryClient.invalidateQueries({ queryKey: securityKeys.signInAlerts });
    },
    meta: { errorMessage: 'Could not dismiss the alert.' },
  });
  return (
    <section className="security-note" aria-labelledby={`alert-${alert.id}`}>
      <div>
        <h3 id={`alert-${alert.id}`}>
          {alert.succeeded_at ? `Someone signed in after ${alert.failed_attempts} failed tries` : `${alert.failed_attempts} failed sign-ins on your account`}
        </h3>
        <p>
          {formatDateTime(alert.first_failed_at)} to {formatDateTime(alert.last_failed_at)}.
          {alert.succeeded_at && ` The sign-in at ${formatDateTime(alert.succeeded_at)} succeeded.`} If this was not you, change your password.
        </p>
      </div>
      <div className="security-actions">
        {!viewingAs && <Button size="sm" busy={dismiss.isPending} onClick={() => dismiss.mutate()}>It was me</Button>}
        <Link to="/account/sign-in" className="ui-btn ui-btn-sm">Change password</Link>
      </div>
    </section>
  );
}

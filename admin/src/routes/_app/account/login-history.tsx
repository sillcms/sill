import { useQuery, useSuspenseQuery } from '@tanstack/react-query';
import { createFileRoute, Link } from '@tanstack/react-router';
import { Download } from 'lucide-react';
import { useMemo, useState } from 'react';
import { loginHistoryQuery } from '../../../account-security';
import { AccountSecurityPage } from '../../../account-security-layout';
import { sessionQuery } from '../../../api';
import { formatDateTime } from '../../../format';
import { Badge } from '../../../ui/Badge';
import { Button } from '../../../ui/Button';
import { Segmented } from '../../../ui/Choice';
import { Card, LoadError } from '../../../ui/Page';
import '../../../account.css';

const LIMIT = 100;
const METHODS = {
  password: 'Password',
  totp: 'Authenticator',
  recovery_code: 'Recovery code',
  reauth_password: 'Password check',
  reauth_totp: 'Authenticator check',
  passkey: 'Passkey',
} as const;

export const Route = createFileRoute('/_app/account/login-history')({ component: LoginHistoryPage });

function LoginHistoryPage() {
  const { data: profile } = useSuspenseQuery(sessionQuery);
  const [offset, setOffset] = useState(0);
  const [result, setResult] = useState<'all' | 'signed' | 'failed'>('all');
  const history = useQuery(loginHistoryQuery(offset, LIMIT));
  const rows = useMemo(
    () => (history.data ?? []).filter((entry) => result === 'all' || (result === 'signed') === entry.success),
    [history.data, result],
  );
  const failed = (history.data ?? []).filter((entry) => !entry.success).length;

  function exportCsv() {
    const csv = ['Time,Device,IP address,Method,Result']
      .concat(rows.map((r) => [r.created_at, r.device, r.ip_address ?? '', METHODS[r.method], r.success ? 'Signed in' : 'Failed'].map(csvCell).join(',')))
      .join('\n');
    const url = URL.createObjectURL(new Blob([csv], { type: 'text/csv' }));
    const a = document.createElement('a');
    a.href = url;
    a.download = 'login-history.csv';
    a.click();
    URL.revokeObjectURL(url);
  }

  return (
    <AccountSecurityPage
      profile={profile}
      title="Login history"
      sub="Every time someone tried to sign in as you."
      actions={<Button size="sm" onClick={exportCsv} disabled={rows.length === 0}><Download size={14} aria-hidden />Export CSV</Button>}
    >
      {history.isError && !history.data ? (
        <LoadError what="your login history" onRetry={() => void history.refetch()} />
      ) : history.isPending ? (
        <Card title="Login history">{[0, 1, 2].map((i) => <span key={i} className="pg-skel" />)}</Card>
      ) : (
        <>
          {failed > 0 && (
            <section className="security-note">
              <div>
                <h3>{failed} failed sign-in {failed === 1 ? 'attempt' : 'attempts'} in this page</h3>
                <p>If this was not you, change your password.</p>
              </div>
              <Link to="/account/sign-in" className="ui-btn ui-btn-sm">Change password</Link>
            </section>
          )}
          <Segmented
            label="Filter login history"
            value={result}
            options={[{ value: 'all', label: 'All' }, { value: 'signed', label: 'Signed in' }, { value: 'failed', label: 'Failed' }]}
            onValueChange={(value) => { if (value === 'all' || value === 'signed' || value === 'failed') setResult(value); }}
          />
          <div className="security-list">
            <div className="security-row security-row-head history-row" aria-hidden>
              <span>Time</span><span>Device</span><span>IP address</span><span>Method</span><span>Result</span>
            </div>
            {rows.length === 0 ? (
              <p className="pg-empty">No sign-in attempts match this filter.</p>
            ) : rows.map((entry) => (
              <div key={entry.id} className="security-row history-row">
                <span className="security-meta"><time dateTime={entry.created_at}>{formatDateTime(entry.created_at)}</time></span>
                <div className="security-device"><div><strong>{entry.device}</strong><small>{entry.user_agent || 'Device details unavailable'}</small></div></div>
                <span className="security-meta">{entry.ip_address || 'Not recorded'}</span>
                <span className="security-meta">{METHODS[entry.method]}</span>
                <span>{entry.success ? <Badge tone="ok">Signed in</Badge> : <Badge tone="err">Failed</Badge>}</span>
              </div>
            ))}
          </div>
          <div className="pg-pager">
            <span className="ui-help">Showing {rows.length} of {history.data.length} loaded attempts</span>
            <span>
              <Button size="sm" disabled={offset === 0} onClick={() => setOffset((n) => Math.max(0, n - LIMIT))}>Previous</Button>
              <Button size="sm" disabled={history.data.length < LIMIT} onClick={() => setOffset((n) => n + LIMIT)}>Next</Button>
            </span>
          </div>
        </>
      )}
    </AccountSecurityPage>
  );
}

function csvCell(value: string): string {
  return `"${value.replaceAll('"', '""')}"`;
}

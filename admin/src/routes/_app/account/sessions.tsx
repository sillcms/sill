import { useMutation, useQuery, useQueryClient, useSuspenseQuery } from '@tanstack/react-query';
import { createFileRoute } from '@tanstack/react-router';
import { Monitor, Smartphone, Terminal } from 'lucide-react';
import { useState } from 'react';
import { type AdminSession, adminSessionsQuery, deleteAdminSession, deleteOtherSessions, securityKeys } from '../../../account-security';
import { AccountSecurityPage } from '../../../account-security-layout';
import { sessionQuery } from '../../../api';
import { relativeTime } from '../../../entry-list';
import { showToast } from '../../../toast';
import { Badge } from '../../../ui/Badge';
import { Button } from '../../../ui/Button';
import { Dialog } from '../../../ui/Overlay';
import { Card, LoadError } from '../../../ui/Page';
import '../../../account.css';

export const Route = createFileRoute('/_app/account/sessions')({ component: SessionsPage });

// Device labels are "<browser> on <system>"; anything else is a named client
// (curl, Bun, …) or an unrecognized agent, where the raw string helps more.
function browserLine(device: string) {
  return device.includes(' on ');
}

const SIGNED_IN_WITH = {
  password: 'a password',
  totp: 'an authenticator code',
  recovery_code: 'a recovery code',
  passkey: 'a passkey',
  trusted_browser: 'a password on a trusted browser',
  oidc: 'single sign-on',
} as const satisfies Record<NonNullable<AdminSession['method']>, string>;

function sessionDetails(session: AdminSession): string {
  return [
    !browserLine(session.device) && (session.user_agent || 'Not a browser'),
    session.method ? `Signed in with ${SIGNED_IN_WITH[session.method]}` : browserLine(session.device) && 'Browser session',
    session.keep_signed_in && 'Kept signed in',
  ].filter(Boolean).join(' · ');
}

function SessionsPage() {
  const { data: profile } = useSuspenseQuery(sessionQuery);
  const queryClient = useQueryClient();
  const sessions = useQuery(adminSessionsQuery);
  const [confirm, setConfirm] = useState<'all' | AdminSession | undefined>();
  const remove = useMutation({
    mutationFn: async (session: AdminSession | 'all') => {
      if (session === 'all') await deleteOtherSessions();
      else await deleteAdminSession(session.id);
    },
    onSuccess: () => {
      setConfirm(undefined);
      showToast(confirm === 'all' ? 'Other sessions signed out.' : 'Session signed out.');
      return queryClient.invalidateQueries({ queryKey: securityKeys.sessions });
    },
    meta: { errorMessage: 'Could not sign out the session.' },
  });

  return (
    <AccountSecurityPage profile={profile} title="Sessions" sub="Where you are signed in right now.">
      {sessions.isError && !sessions.data ? (
        <LoadError what="your sessions" onRetry={() => void sessions.refetch()} />
      ) : sessions.isPending ? (
        <Card title="Sessions">{[0, 1, 2].map((i) => <span key={i} className="pg-skel" />)}</Card>
      ) : (
        <>
          <div className="security-list">
            <div className="security-row security-row-head" aria-hidden>
              <span>Device</span><span>IP address</span><span>Last active</span><span />
            </div>
            {sessions.data.map((session) => (
              <div key={session.id} className="security-row">
                <div className="security-device">
                  {/phone|mobile|iphone|android|ios/i.test(session.device) ? <Smartphone size={18} aria-hidden /> : browserLine(session.device) ? <Monitor size={18} aria-hidden /> : <Terminal size={18} aria-hidden />}
                  <div>
                    <strong title={session.user_agent || undefined}>{session.device}</strong>
                    <small>{sessionDetails(session)}</small>
                  </div>
                </div>
                <span className="security-meta">{session.ip_address || 'Not recorded'}</span>
                <span className="security-meta"><time dateTime={session.last_seen_at}>{session.current ? 'Active now' : relativeTime(session.last_seen_at, new Date())}</time></span>
                <div className="security-actions">
                  {session.current ? <Badge tone="ok">This device</Badge> : <Button size="sm" onClick={() => setConfirm(session)}>Sign out</Button>}
                </div>
              </div>
            ))}
          </div>
          <section className="security-note">
            <div>
              <h3>Do not recognise one?</h3>
              <p>Sign out everywhere else, then change your password.</p>
            </div>
            <Button variant="danger" onClick={() => setConfirm('all')} disabled={sessions.data.every((s) => s.current)}>Sign out all other sessions</Button>
          </section>
        </>
      )}
      <Dialog
        open={confirm !== undefined}
        onOpenChange={(open) => !open && setConfirm(undefined)}
        size="sm"
        role="alertdialog"
        title={confirm === 'all' ? 'Sign out all other sessions?' : 'Sign out this session?'}
        description="The device will need to sign in again. This device stays signed in."
        footer={
          <>
            <Button onClick={() => setConfirm(undefined)}>Cancel</Button>
            <Button variant="danger" busy={remove.isPending} onClick={() => confirm && remove.mutate(confirm)}>
              {remove.isPending ? 'Signing out…' : 'Sign out'}
            </Button>
          </>
        }
      />
    </AccountSecurityPage>
  );
}

import { zodResolver } from '@hookform/resolvers/zod';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import { useNavigate, useRouter, useRouterState } from '@tanstack/react-router';
import { useEffect, useRef, useState, useSyncExternalStore } from 'react';
import { useForm } from 'react-hook-form';
import { z } from 'zod';
import { ApiError, checkSessionExpiry, errorText, login, logout, sessionQuery } from './api';
import { leaveAfterSignOut } from './auth';
import { AuthError, PasswordInput } from './auth-ui';
import { loginSearch } from './return-path';
import { announcement, CheckBackoff, countdown, phase, readShared, sessionState, warningRemaining } from './session-expiry';
import { browserStorage, clearAllDrafts } from './editor/draft-store';
import { Button } from './ui/Button';
import { Dialog } from './ui/Overlay';
import './session.css';

export function useSessionState() {
  return useSyncExternalStore(sessionState.subscribe, sessionState.get);
}

// Removes every cached answer of the old session, reloads the route data and
// remounts the page under the shell, so a screen shows the server's copy and
// the editor can offer the edits it kept.
async function afterSignIn(queryClient: ReturnType<typeof useQueryClient>, router: ReturnType<typeof useRouter>) {
  await queryClient.fetchQuery({ ...sessionQuery, staleTime: 0 });
  if (!sessionState.get().ended) return;
  // Reset, not remove: the shell's own observers stay on these queries.
  void queryClient.resetQueries({ predicate: (q) => q.queryKey[0] !== sessionQuery.queryKey[0] });
  if (sessionState.signedIn()) await router.invalidate();
}

// Watches the session every second in every tab: warns five minutes before it
// ends, opens the sign-in dialog once it has, and follows a sign-in or
// sign-out in another tab.
export function SessionWatch() {
  const queryClient = useQueryClient();
  const router = useRouter();
  const { ended } = useSessionState();
  const [remaining, setRemaining] = useState<number | null>(null);
  const checking = useRef(false);
  const showing = useRef(false);
  const backoff = useRef(new CheckBackoff());

  useEffect(() => {
    const recheck = () => {
      if (checking.current || !backoff.current.due(Date.now())) return;
      checking.current = true;
      void checkSessionExpiry()
        .then(() => backoff.current.succeeded())
        .catch((err: unknown) => {
          if (err instanceof ApiError && err.status === 401) sessionState.end();
          // Any other failure: try again later, and meanwhile the warning stays.
          else backoff.current.failed(Date.now());
        })
        .finally(() => {
          checking.current = false;
        });
    };
    const tick = () => {
      const shared = readShared();
      const p = phase(shared, Date.now());
      // Signed out in another tab: the browser keeps no draft, and this tab's
      // open text goes to this tab's memory only, so signing in here still
      // offers it but closing or reloading the tab loses it.
      if (p.kind === 'ended' && sessionState.followSignOut(shared, () => clearAllDrafts(browserStorage()))) {
        showing.current = false;
        setRemaining(null);
        return;
      }
      if (sessionState.get().ended) {
        showing.current = false;
        setRemaining(null);
        // Another tab signed in: the cookie is shared, so this one is too.
        if (p.kind !== 'ended' && shared.checkedAt > 0 && !checking.current) {
          checking.current = true;
          void afterSignIn(queryClient, router)
            .catch(() => {})
            .finally(() => {
              checking.current = false;
            });
        }
        return;
      }
      if (p.kind === 'ended') {
        sessionState.end();
        return;
      }
      if (p.kind === 'recheck') recheck();
      const next = warningRemaining(p, shared, Date.now(), showing.current);
      showing.current = next !== null;
      setRemaining(next);
    };
    tick();
    const id = window.setInterval(tick, 1000);
    return () => window.clearInterval(id);
  }, [queryClient, router]);

  if (ended) return <SignInDialog onSignedIn={() => afterSignIn(queryClient, router)} />;
  if (remaining === null) return null;
  return <ExpiryWarning remainingMs={remaining} />;
}

function ExpiryWarning({ remainingMs }: { remainingMs: number }) {
  const queryClient = useQueryClient();
  const navigate = useNavigate();
  // Stay asks the server once; the new expiry it stores closes the dialog in
  // every tab on their next tick.
  const stay = useMutation({
    mutationFn: () => queryClient.fetchQuery({ ...sessionQuery, staleTime: 0 }),
    meta: { errorToast: false },
  });
  const signOut = useMutation({
    mutationFn: logout,
    meta: { errorToast: false },
    onSuccess: () => leaveAfterSignOut((opts) => navigate(opts), () => queryClient.clear()),
  });
  const time = countdown(remainingMs);
  return (
    <Dialog
      open
      // Esc and a click outside count as Stay signed in: the safe answer,
      // and never a sign-out.
      onOpenChange={(open) => {
        if (!open && !stay.isPending) stay.mutate();
      }}
      role="alertdialog"
      size="sm"
      title="Are you still there?"
      description={
        <>
          You will be signed out in <span className="session-countdown">{time}</span>
        </>
      }
      footer={
        <>
          <Button onClick={() => signOut.mutate()} disabled={signOut.isPending}>
            Sign out now
          </Button>
          <Button variant="primary" onClick={() => stay.mutate()} disabled={stay.isPending} autoFocus>
            Stay signed in
          </Button>
        </>
      }
    >
      <p className="visually-hidden" aria-live="assertive">
        {announcement(remainingMs)}
      </p>
      {(stay.error || signOut.error) && <AuthError>{errorText(stay.error ?? signOut.error)}</AuthError>}
    </Dialog>
  );
}

const SignInSchema = z.object({
  email: z.email('Enter your email address.'),
  password: z.string().min(1, 'Enter your password.'),
});
type SignInForm = z.infer<typeof SignInSchema>;

// Opens over the page when the session has ended, so the page and its unsaved
// text stay where they are. A two-step account and single sign-on continue on
// the sign-in page; the editor keeps its edits in the browser for that.
function SignInDialog({ onSignedIn }: { onSignedIn: () => Promise<void> }) {
  const navigate = useNavigate();
  const href = useRouterState({ select: (s) => s.location.href });
  const [twoStep, setTwoStep] = useState(false);
  const {
    register,
    handleSubmit,
    formState: { errors },
  } = useForm<SignInForm>({ resolver: zodResolver(SignInSchema), defaultValues: { email: '', password: '' } });
  const signIn = useMutation({
    mutationFn: (values: SignInForm) => login(values.email, values.password),
    gcTime: 0,
    meta: { errorToast: false },
    onSuccess: (result) => ('user' in result ? onSignedIn() : setTwoStep(true)),
  });
  const toLoginPage = () => void navigate({ to: '/login', search: loginSearch(href), ignoreBlocker: true });
  const serverError = signIn.error ? errorText(signIn.error) : '';

  return (
    // The session is over: nothing but signing in closes this dialog.
    <Dialog open onOpenChange={() => {}} role="alertdialog" size="sm" title="Your session ended" description="Sign in again to keep working. Your unsaved changes are kept in this browser.">
      {twoStep ? (
        <div className="session-signin">
          <p>This account needs a second step. Finish signing in on the sign-in page; your changes are offered again when you come back.</p>
          <Button variant="primary" onClick={toLoginPage}>
            Continue to the sign-in page
          </Button>
        </div>
      ) : (
        <form className="session-signin" noValidate onSubmit={handleSubmit((values) => signIn.mutate(values))}>
          <div role="alert">{serverError && <AuthError id="session-signin-error">{serverError}</AuthError>}</div>
          <div className="ui-field">
            <label className="ui-label" htmlFor="session-email">
              Email
            </label>
            <input
              id="session-email"
              className="ui-inp"
              type="email"
              autoComplete="username"
              {...register('email')}
              {...((serverError || errors.email) && { 'data-invalid': '' })}
              aria-invalid={Boolean(serverError || errors.email) || undefined}
              aria-describedby={serverError ? 'session-signin-error' : errors.email ? 'session-email-error' : undefined}
            />
            {errors.email && <AuthError id="session-email-error">{errors.email.message}</AuthError>}
          </div>
          <div className="ui-field">
            <label className="ui-label" htmlFor="session-password">
              Password
            </label>
            <PasswordInput
              id="session-password"
              autoComplete="current-password"
              {...register('password')}
              invalid={Boolean(serverError || errors.password)}
              aria-describedby={serverError ? 'session-signin-error' : errors.password ? 'session-password-error' : undefined}
            />
            {errors.password && <AuthError id="session-password-error">{errors.password.message}</AuthError>}
          </div>
          <div className="session-signin-actions">
            <Button type="button" variant="ghost" onClick={toLoginPage}>
              Use the sign-in page
            </Button>
            <Button type="submit" variant="primary" disabled={signIn.isPending}>
              {signIn.isPending ? 'Signing in…' : 'Sign in'}
            </Button>
          </div>
        </form>
      )}
    </Dialog>
  );
}

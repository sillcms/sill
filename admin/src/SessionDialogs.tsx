import { zodResolver } from '@hookform/resolvers/zod';
import { type Query, type QueryClient, useMutation, useQueryClient } from '@tanstack/react-query';
import { Link, useNavigate, useRouter } from '@tanstack/react-router';
import { type RefObject, useEffect, useRef, useState, useSyncExternalStore } from 'react';
import { useForm } from 'react-hook-form';
import { z } from 'zod';
import { ApiError, checkSessionExpiry, errorText, login, logout, sessionQuery } from './api';
import { leaveAfterSignOut } from './auth';
import { AuthError, KeepSignedIn, PasswordInput } from './auth-ui';
import { announcement, CheckBackoff, countdown, noteEnded, noteStayed, noteWarningClosed, pageOwner, phase, readShared, sessionState, warningRemaining } from './session-expiry';
import { browserStorage, clearAllDrafts, pruneDrafts } from './editor/draft-store';
import { typistOf } from './entry-save';
import { formatTime } from './format';
import { useNetworkBlock } from './network-block';
import { closeToasts, showToast } from './toast';
import { Button } from './ui/Button';
import { Dialog } from './ui/Overlay';
import './session.css';

export function useSessionState() {
  return useSyncExternalStore(sessionState.subscribe, sessionState.get);
}

// What this tab's page was loaded for: the user, and the last session end it
// has seen. A difference from the shared state means the session ended and
// another began, also when the tab slept through all of it.
type PageSession = { userId: string | undefined; impersonationId: string; endedAt: number };

// Writes of a page that is gone never finish (see api), and those of one scope
// wait for each other.
const clearWrites = (queryClient: QueryClient) => queryClient.getMutationCache().clear();

// Brings the page in line with whoever is signed in now. The same user keeps
// the page and everything typed in it, with fresh data under it; another user
// gets a new page and none of the old answers.
async function followSession(queryClient: ReturnType<typeof useQueryClient>, router: ReturnType<typeof useRouter>, page: RefObject<PageSession>) {
  const user = await queryClient.fetchQuery({ ...sessionQuery, staleTime: 0 });
  const was = page.current;
  const { endedAt, signedOutAt } = readShared();
  page.current = { userId: user.id, impersonationId: user.impersonation?.id ?? '', endedAt };
  const predicate = (q: Query) => q.queryKey[0] !== sessionQuery.queryKey[0];
  // A view that started and ended between two ticks leaves the same user, but
  // the writes asked for meanwhile never finish: that page starts over too.
  if (!pageOwner.get().changing && user.id === was.userId && (user.impersonation?.id ?? '') === was.impersonationId) {
    sessionState.signedIn();
    pageOwner.release();
    void queryClient.invalidateQueries({ predicate });
    return;
  }
  pageOwner.leave();
  pageOwner.open(typistOf(user));
  sessionState.userChanged(signedOutAt > was.endedAt);
  pruneDrafts(browserStorage(), user);
  closeToasts();
  clearWrites(queryClient);
  // Reset, not remove: the shell's own observers stay on these queries.
  void queryClient.resetQueries({ predicate });
  await router.invalidate();
}

export function SessionWatch() {
  const queryClient = useQueryClient();
  const router = useRouter();
  const { ended } = useSessionState();
  const blocked = useNetworkBlock() !== undefined;
  const [remaining, setRemaining] = useState<number | null>(null);
  const page = useRef<PageSession>({ userId: undefined, impersonationId: '', endedAt: 0 });
  const checking = useRef(false);
  const showing = useRef(false);
  const backoff = useRef(new CheckBackoff());

  useEffect(() => {
    const user = queryClient.getQueryData(sessionQuery.queryKey);
    page.current = { userId: user?.id, impersonationId: user?.impersonation?.id ?? '', endedAt: readShared().endedAt };
    // Only followSession ends a change of hands, because it starts the page
    // over: this effect can run again beside a page that stays, or after an
    // error screen.
    if (user && !pageOwner.get().changing) pageOwner.open(typistOf(user));
    return () => {
      if (pageOwner.get().changing) return;
      pageOwner.leave();
      clearWrites(queryClient);
    };
  }, [queryClient]);
  useEffect(() => {
    const recheck = () => {
      if (checking.current || !backoff.current.due(Date.now())) return;
      checking.current = true;
      void checkSessionExpiry()
        .then(() => {
          // A session answer whose end is already past starts this again on
          // the next tick: the computer's clock runs ahead of the server's.
          if (phase(readShared(), Date.now()).kind === 'recheck') backoff.current.failed(Date.now());
          else backoff.current.succeeded();
        })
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
      // Signed out in another tab: the browser keeps no draft. This tab's text
      // stays on its page, for the same user signing in again here.
      const forget = () => {
        pageOwner.hold();
        clearAllDrafts(browserStorage());
        closeToasts();
      };
      if (p.kind === 'ended' && sessionState.followSignOut(shared, forget)) {
        showing.current = false;
        setRemaining(null);
        return;
      }
      if (p.kind === 'ended') sessionState.end();
      const { userId, impersonationId, endedAt } = page.current;
      const userMismatch = shared.userId !== '' && (shared.userId !== userId || shared.impersonationId !== impersonationId);
      if (userMismatch) {
        sessionState.stopSaves();
        // Answers wait too, until followSession knows whose page this is.
        pageOwner.hold();
      }
      // Saves stay stopped after a failed check, also when the first user is back.
      const another = sessionState.get().savesStopped || shared.endedAt > endedAt || userMismatch || pageOwner.get().changing;
      if (p.kind !== 'ended' && shared.checkedAt > 0 && another && !checking.current && backoff.current.due(Date.now())) {
        checking.current = true;
        void followSession(queryClient, router, page)
          .then(() => backoff.current.succeeded())
          .catch((err: unknown) => {
            if (err instanceof ApiError && err.status === 401) noteEnded();
            else backoff.current.failed(Date.now());
          })
          .finally(() => {
            checking.current = false;
          });
      }
      if (sessionState.get().ended) {
        showing.current = false;
        setRemaining(null);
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

  // The page for people outside covers the admin; a dialog under it would take the focus.
  if (blocked) return null;
  if (ended) return <SignInDialog onSignedIn={() => followSession(queryClient, router, page)} />;
  if (remaining === null) return null;
  return <ExpiryWarning remainingMs={remaining} />;
}

function ExpiryWarning({ remainingMs }: { remainingMs: number }) {
  const queryClient = useQueryClient();
  const navigate = useNavigate();
  const { fixed } = readShared();
  // Stay asks the server once; what it stores closes the dialog in every tab
  // on their next tick, also when the session cannot get more time.
  const stay = useMutation({
    mutationFn: async () => {
      const before = readShared();
      try {
        await queryClient.fetchQuery({ ...sessionQuery, staleTime: 0 });
      } catch (err) {
        noteWarningClosed(before);
        throw err;
      }
      return noteStayed(before);
    },
    meta: { errorToast: false },
    onError: (err) => showToast(`Stay signed in failed: ${errorText(err)}`),
    onSuccess: (short) => {
      if (!short) return;
      const until = formatTime(new Date(short.endsAt));
      showToast(
        short.fixed
          ? `This session can't be extended. It ends at ${until}: save your work before then.`
          : `You are signed in until ${until}. Save your work before then.`,
      );
    },
  });
  const signOut = useMutation({
    mutationFn: logout,
    meta: { errorToast: false },
    onSuccess: () => leaveAfterSignOut((opts) => navigate(opts), () => queryClient.clear()),
  });
  const stayButton = useRef<HTMLButtonElement>(null);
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
      initialFocus={stayButton}
      keepMessages
      size="sm"
      title="Are you still there?"
      description={
        <>
          You will be signed out in <span className="session-countdown">{time}</span>
          {fixed && ". This session can't be extended: save your work now."}
        </>
      }
      footer={
        <>
          <Button onClick={() => signOut.mutate()} busy={signOut.isPending}>
            Sign out now
          </Button>
          <Button variant="primary" onClick={() => stay.mutate()} busy={stay.isPending} ref={stayButton}>
            {fixed ? 'Keep working' : 'Stay signed in'}
          </Button>
        </>
      }
    >
      <p className="visually-hidden" aria-live="assertive">
        {announcement(remainingMs)}
      </p>
      {signOut.error && <AuthError>{errorText(signOut.error)}</AuthError>}
    </Dialog>
  );
}

const SignInSchema = z.object({
  email: z.email('Enter your email address.'),
  password: z.string().min(1, 'Enter your password.'),
  keepSignedIn: z.boolean(),
});
type SignInForm = z.infer<typeof SignInSchema>;

// Opens over the page when the session has ended, so the page and its unsaved
// text stay where they are. A two-step account and single sign-on continue on
// the sign-in page in a new tab: leaving this one would lose what was typed in
// it, and the watcher sees the new session.
function SignInDialog({ onSignedIn }: { onSignedIn: () => Promise<void> }) {
  const user = useQueryClient().getQueryData(sessionQuery.queryKey);
  const { signedOut } = useSessionState();
  const [twoStep, setTwoStep] = useState(false);
  const {
    register,
    handleSubmit,
    reset,
    setValue,
    watch,
    formState: { errors },
  } = useForm<SignInForm>({ resolver: zodResolver(SignInSchema), defaultValues: { email: '', password: '', keepSignedIn: false } });
  const signIn = useMutation({
    mutationFn: (values: SignInForm) => login(values.email, values.password, values.keepSignedIn),
    gcTime: 0,
    meta: { errorToast: false },
    onSuccess: async (result): Promise<void> => {
      if ('user' in result) return onSignedIn();
      // The dialog stays open for the second step, which needs no password.
      reset();
      signIn.reset();
      setTwoStep(true);
    },
  });
  const checkAgain = useMutation({ mutationFn: () => onSignedIn(), meta: { errorToast: false } });
  const [latest, setLatest] = useState<'signIn' | 'checkAgain'>('signIn');
  const startSignIn = (values: SignInForm) => {
    setLatest('signIn');
    signIn.mutate(values);
  };
  const startCheckAgain = () => {
    setLatest('checkAgain');
    checkAgain.mutate();
  };
  const failed = latest === 'signIn' ? signIn.error : checkAgain.error;
  const serverError = failed ? errorText(failed) : '';
  // Nobody can sign in as the user they were viewing as.
  const description =
    user && !user.impersonation && !signedOut
      ? `Sign in again as ${user.email} to keep working. Your unsaved changes stay on this page.`
      : 'Sign in again to keep working.';

  return (
    // The session is over: nothing but signing in closes this dialog.
    <Dialog open onOpenChange={() => {}} role="alertdialog" size="sm" title="Your session ended" description={description} opaqueBackdrop={signedOut} keepMessages>
      <div role="alert">{serverError && <AuthError id="session-signin-error">{serverError}</AuthError>}</div>
      {twoStep ? (
        <div className="session-signin">
          <p>This account needs a second step. Finish signing in on the sign-in page, then come back to this tab.</p>
          <div className="session-signin-actions">
            <Link to="/login" target="_blank" className="ui-btn ui-btn-primary">
              Open the sign-in page in a new tab
            </Link>
            <Button type="button" onClick={startCheckAgain} busy={checkAgain.isPending}>
              Check sign-in again
            </Button>
          </div>
        </div>
      ) : (
        <form className="session-signin" noValidate onSubmit={handleSubmit(startSignIn)}>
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
          <KeepSignedIn checked={watch('keepSignedIn')} onCheckedChange={(checked) => setValue('keepSignedIn', checked)} />
          <div className="session-signin-actions">
            <Link to="/login" target="_blank" className="ui-btn ui-btn-ghost">
              Use the sign-in page in a new tab
            </Link>
            <Button type="button" onClick={startCheckAgain} busy={checkAgain.isPending}>
              Check sign-in again
            </Button>
            <Button type="submit" variant="primary" busy={signIn.isPending}>
              {signIn.isPending ? 'Signing in…' : 'Sign in'}
            </Button>
          </div>
        </form>
      )}
    </Dialog>
  );
}

import { mutationOptions, type QueryClient } from '@tanstack/react-query';
import { redirect } from '@tanstack/react-router';
import { z } from 'zod';
import { ApiError, completeTwoFactorLogin, sessionQuery, startTwoFactorEnrollment } from './api';
import { DEFAULT_RETURN_PATH, loginSearch } from './return-path';
import { showToast } from './toast';

// requireSession is the session guard in routes/_app.tsx. Signed out, it
// sends the editor to /login with href as the page to come back to.
export async function requireSession(queryClient: QueryClient, href: string): Promise<void> {
  try {
    await queryClient.ensureQueryData(sessionQuery);
  } catch (err) {
    if (err instanceof ApiError && err.status === 401) throw redirect({ to: '/login', search: loginSearch(href) });
    throw err;
  }
}

// leaveExpiredSession sends the editor to /login when the session ends while
// the admin is open, with the current page to come back to. An unsaved-changes
// guard may hold the page: on "Stay" the editor can sign in from another tab,
// which shares the cookie, and the editor's autosave retry then goes through.
// The cached user goes only once the page is /login: removed while the shell
// is still mounted, its useSuspenseQuery would refetch, get a 401 and throw to
// the error screen, and the typed text with it. Already on /login, after
// "Stay" and a manual sign-in visit, it only drops the cached user.
export async function leaveExpiredSession(
  router: {
    state: { location: { href: string; pathname: string } };
    navigate: (opts: { to: '/login'; search: { redirect?: string } }) => Promise<void>;
  },
  queryClient: QueryClient,
): Promise<void> {
  const removeSession = () => queryClient.removeQueries({ queryKey: sessionQuery.queryKey, exact: true });
  if (router.state.location.pathname === '/login') return removeSession();
  showToast('Your session ended. Sign in again to save your changes.');
  await router.navigate({ to: '/login', search: loginSearch(router.state.location.href) });
  if (router.state.location.pathname === '/login') removeSession();
}

// finishSignIn ends every sign-in route: password, two-step code and single
// sign-on. The sign-in answer is the bare user; dropping any cached session
// makes the shell load the full profile, which carries the password-change
// reminder. href, not to: a return path is any admin path, not a typed route.
export function finishSignIn(
  queryClient: QueryClient,
  navigate: (options: { href: string }) => Promise<void>,
  returnPath: string | undefined,
): Promise<void> {
  queryClient.removeQueries({ queryKey: sessionQuery.queryKey });
  return navigate({ href: returnPath ?? DEFAULT_RETURN_PATH });
}

// Lengths copy the two-step request body in api/openapi/admin.json.
export const CodeSchema = z
  .object({ code: z.string().trim(), recovery: z.boolean() })
  .superRefine(({ code, recovery }, ctx) => {
    if (recovery && code.length !== 12) {
      ctx.addIssue({ code: 'custom', path: ['code'], message: 'Enter a 12-character recovery code.' });
    } else if (!recovery && code.length !== 6) {
      ctx.addIssue({ code: 'custom', path: ['code'], message: 'Enter the 6-digit code from your authenticator app.' });
    }
  });
export type CodeForm = z.infer<typeof CodeSchema>;

// The key from an otpauth:// URI, in groups of four so it is easier to type
// into an authenticator app by hand.
export function setupKey(uri: string): string {
  let secret = '';
  try {
    secret = new URL(uri).searchParams.get('secret') ?? '';
  } catch {
    return '';
  }
  return secret.match(/.{1,4}/g)?.join(' ') ?? '';
}

// Codes, recovery codes and the password must not stay in the query client's
// mutation cache once the screen is done with them: the default gcTime keeps a
// finished mutation's variables and data for five minutes after unmount. The
// password travels as a variable, not in a closure the options would keep.
export const verifyMutation = mutationOptions({
  mutationFn: (values: CodeForm) => completeTwoFactorLogin(values.code, values.recovery),
  gcTime: 0,
  meta: { errorToast: false },
});

export const enrollMutation = mutationOptions({
  mutationFn: (password: string) => startTwoFactorEnrollment(password),
  gcTime: 0,
  meta: { errorToast: false },
});

// The two-step endpoints answer 401 both for a wrong code or password and for a
// pending sign-in that expired or is missing; the problem's code is
// "unauthorized" for all of them, so only the detail tells them apart.
const wrongInputDetails = new Set(['invalid two-step verification code', 'invalid password']);

export function signInExpired(err: unknown): boolean {
  return err instanceof ApiError && err.status === 401 && !wrongInputDetails.has(String(err.problem.detail));
}

export const signInTimedOut = 'Your sign-in timed out. Enter your password again.';

type LoginNavigate = (opts: { to: '/login'; ignoreBlocker: true }) => Promise<void>;

// Called once DELETE /session has succeeded. The session is already gone, so
// an unsaved-changes guard must not hold the page: "Stay" would leave the
// admin signed out on a screen whose next request fails.
export async function leaveAfterSignOut(navigate: LoginNavigate, clear: () => void): Promise<void> {
  await navigate({ to: '/login', ignoreBlocker: true });
  clear();
}

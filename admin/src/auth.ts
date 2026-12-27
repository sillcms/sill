import { mutationOptions, type QueryClient } from '@tanstack/react-query';
import { redirect } from '@tanstack/react-router';
import { z } from 'zod';
import { ApiError, completeTwoFactorLogin, sessionQuery, startTwoFactorEnrollment } from './api';
import { DEFAULT_RETURN_PATH, loginSearch } from './return-path';
import { commentDrafts } from './editor/comment-drafts';
import { browserStorage, clearAllDrafts } from './editor/draft-store';
import { noteSignedOut, pageOwner, sessionState } from './session-expiry';
import { closeToasts } from './toast';

// requireSession is the session guard in routes/_app.tsx. Signed out, it
// sends the editor to /login with href as the page to come back to.
export async function requireSession(queryClient: QueryClient, href: string): Promise<void> {
  try {
    await queryClient.ensureQueryData(sessionQuery);
  } catch (err) {
    if (err instanceof ApiError && err.status === 401) {
      // Nobody is signed in, so the sign-in pages may write also after a view
      // as another user that never opened.
      pageOwner.leave();
      throw redirect({ to: '/login', search: loginSearch(href) });
    }
    throw err;
  }
}

// endExpiredSession runs when the session ends while the admin is open. The
// shell then opens a sign-in dialog over the page, which stays mounted with
// its unsaved text. Already on /login, it only drops the cached user.
export function endExpiredSession(router: { state: { location: { pathname: string } } }, queryClient: QueryClient): void {
  if (router.state.location.pathname === '/login') {
    queryClient.removeQueries({ queryKey: sessionQuery.queryKey, exact: true });
    return;
  }
  sessionState.end();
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
  sessionState.signedIn();
  return navigate({ href: returnPath ?? DEFAULT_RETURN_PATH });
}

// Lengths copy the two-step request body in api/openapi/admin.json.
export const CodeSchema = z
  .object({ code: z.string().trim(), recovery: z.boolean(), trustBrowser: z.boolean(), keepSignedInChoice: z.boolean().nullable().optional() })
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
  mutationFn: (values: CodeForm) => completeTwoFactorLogin(values.code, values.recovery, values.trustBrowser, values.keepSignedInChoice ?? undefined),
  gcTime: 0,
  meta: { errorToast: false },
});

export const enrollMutation = mutationOptions({
  mutationFn: (password: string) => startTwoFactorEnrollment({ password }),
  gcTime: 0,
  meta: { errorToast: false },
});

// The two-step endpoints answer 401 both for a wrong code, password or passkey
// and for a pending sign-in that expired or is missing; the problem's code is
// "unauthorized" for all of them, so only the detail tells them apart.
const otherAccountDetail = 'this passkey belongs to another account';
const wrongInputDetails = new Set([
  otherAccountDetail,
  'invalid two-step verification code',
  'invalid password',
  'passkey verification failed',
  'passkey challenge invalid, used or expired',
]);

export function signInExpired(err: unknown): boolean {
  return err instanceof ApiError && err.status === 401 && !wrongInputDetails.has(String(err.problem.detail));
}

export function passkeyOfOtherAccount(err: unknown): boolean {
  return err instanceof ApiError && err.problem.detail === otherAccountDetail;
}

export const signInTimedOut = 'Your sign-in timed out. Enter your password again.';

type LoginNavigate = (opts: { to: '/login'; ignoreBlocker: true }) => Promise<void>;

// Called once DELETE /session has succeeded. The session is already gone, so
// an unsaved-changes guard must not hold the page: "Stay" would leave the
// admin signed out on a screen whose next request fails.
export async function leaveAfterSignOut(navigate: LoginNavigate, clear: () => void): Promise<void> {
  noteSignedOut();
  pageOwner.leave();
  clearAllDrafts(browserStorage());
  commentDrafts.clearAll();
  closeToasts();
  await navigate({ to: '/login', ignoreBlocker: true });
  clear();
}

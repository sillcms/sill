import { queryOptions } from '@tanstack/react-query';
import type { components, operations } from '../../web/src/lib/api/admin-schema';
import type { TwoFactorProof } from './account-security';
import { isNetworkRefusal, networkBlock } from './network-block';
import { secondStepProofHasListener, waitForSecondStepProof } from './second-step-proof-requests';
import { noteActivity, type PageOwner, pageOwner, recordExpiry } from './session-expiry';

export type PasswordRequirements = components['schemas']['PasswordRequirements'];
export type SignInOptions = components['schemas']['SignInOptions'];

export type User = {
  id: string;
  email: string;
  name: string;
  role: string;
};

export type FieldProblem = { field: string; message: string };

export class ApiError extends Error {
  readonly status: number;
  readonly field: string | undefined;
  readonly errors: FieldProblem[];
  readonly problem: Record<string, unknown>;
  // Seconds from a 429's Retry-After header, when the server sent one.
  readonly retryAfter: number | undefined;
  // True when the person closed the second-step proof instead of proving it.
  readonly proofCancelled: boolean;

  constructor(
    status: number,
    message: string,
    field?: string,
    errors: FieldProblem[] = [],
    problem: Record<string, unknown> = {},
    retryAfter?: number,
    proofCancelled = false,
  ) {
    super(message);
    this.status = status;
    this.field = field;
    this.errors = errors;
    this.problem = problem;
    this.retryAfter = retryAfter;
    this.proofCancelled = proofCancelled;
  }
}

// An id from a custom field as a path segment. An older declaration may have
// left any text there, and a URL drops the segments "." and "..", so the
// request would read a list instead.
export function storedIdSegment(id: string): string {
  if (/^\.{0,2}$/.test(id)) throw new ApiError(404, 'not found');
  return encodeURIComponent(id);
}

// What to tell the editor about a failed request: the Problem detail, or that
// the request never got an answer.
export function errorText(err: unknown): string {
  return err instanceof ApiError ? err.message : 'Could not reach the server.';
}

export type Fetcher = (url: string, init: RequestInit) => Promise<Response>;

// Signing in and out is about whoever's session the browser holds, not about
// the page's user. The profile lives under /session too, and its writes are
// about that user.
const changesSession = (path: string, method: string) =>
  path === '/session' ? method === 'POST' || method === 'DELETE' : /^\/session\/(two-factor|passkey)(\/|$)/.test(path);

// Starting or ending a view as another user.
const changesView = (path: string) => /^\/(impersonation|users\/[^/]+\/impersonate)$/.test(path);

const never = () => new Promise<never>(() => {});

// Settles while the page still belongs to owner, and never once it does not. A
// change that waits for anything but a write of its own, such as a read or an
// upload to storage, takes the owner before that step and ends the step with
// this, so its next write is not sent as the next user.
export async function whileOwnedBy(owner: PageOwner): Promise<void> {
  // A page without a user has nobody to protect.
  if (owner.typist === undefined && !owner.changing) return;
  await owner.held;
  if (pageOwner.get() !== owner) await never();
}

// Every write names the user its page was opened for. Once that page is over,
// after a sign-out or for another user, its answer reaches nobody: the promise
// never settles, so no message appears, nothing goes back into the cache and
// the next step of a longer change is not sent as the next user. While another
// tab's sign-out covers the page, the answer waits for the same user. A write
// asked for while the page changes hands is not sent: it could only belong to
// the page that is going away.
export async function api<T>(path: string, init: RequestInit = {}, fetcher: Fetcher = fetch, read: (res: Response) => Promise<T> = readJSON): Promise<T> {
  const owner = pageOwner.get();
  if (!init.method || init.method === 'GET' || changesSession(path, init.method)) return request(path, init, fetcher, read);
  if (owner.changing && !changesView(path)) return never();
  if (owner.typist === undefined) return request(path, init, fetcher, read);
  try {
    return await request(path, { ...init, headers: { 'X-CMS-User': owner.typist, ...init.headers } }, fetcher, read);
  } finally {
    await whileOwnedBy(owner);
  }
}

export type ApiFile = { file: Blob; name: string; headers: Headers };

// Reads a file the API sends as an attachment, under the name it gives. The
// caller saves it to disk, so like the answer to a write it reaches only the
// page that asked for it, also when the request is a GET.
export function apiFile(path: string, init: RequestInit = {}): Promise<ApiFile> {
  const owner = pageOwner.get();
  return api(path, init, fetch, async (res) => ({
    file: await res.blob(),
    name: /filename="([^"]+)"/.exec(res.headers.get('Content-Disposition') ?? '')?.[1] ?? 'download',
    headers: res.headers,
  })).finally(() => whileOwnedBy(owner));
}

// Every request sends X-CMS-CSRF: the API refuses cookie-authenticated
// writes without it.
async function request<T>(path: string, init: RequestInit, fetcher: Fetcher, read: (res: Response) => Promise<T>, retried = false): Promise<T> {
  const startedAt = Date.now();
  const res = await fetcher(`/api/v1/admin${path}`, {
    ...init,
    credentials: 'same-origin',
    // A FormData body needs the browser to write its multipart boundary.
    headers: {
      ...(init.body instanceof FormData ? {} : { 'Content-Type': 'application/json' }),
      'X-CMS-CSRF': '1',
      ...init.headers,
    },
  });
  if (!res.ok) {
    let detail = 'Something went wrong. Please try again.';
    let errors: FieldProblem[] = [];
    let problem: Record<string, unknown> = {};
    try {
      const body = await res.json();
      detail = body.detail || detail;
      if (Array.isArray(body.errors)) errors = body.errors;
      problem = body;
    } catch {
      // not a problem+json body; keep the generic message
    }
    let retryAfter: number | undefined;
    if (res.status === 429) {
      detail = 'Too many attempts. Wait a few minutes and try again.';
      const secs = Number.parseInt(res.headers.get('Retry-After') ?? '', 10);
      if (secs > 0) retryAfter = secs;
    }
    const failure = new ApiError(res.status, detail, errors[0]?.field, errors, problem, retryAfter);
    if (res.status === 403 && isNetworkRefusal(problem)) networkBlock.set(String(problem.address ?? ''));
    if (!retried && !(path === '/session/proof' && init.method === 'POST') && failure.status === 403 && problem.code === 'second_step_required') {
      if (!secondStepProofHasListener()) throw failure;
      if (await waitForSecondStepProof(startedAt)) return request(path, init, fetcher, read, true);
      throw new ApiError(failure.status, 'Nothing changed.', undefined, [], failure.problem, failure.retryAfter, true);
    }
    throw failure;
  }
  noteActivity();
  return read(res);
}

async function readJSON<T>(res: Response): Promise<T> {
  // A 202 from c.SendStatus carries the status text, or no body at all, whatever
  // Content-Type it claims; a 202 with a JSON body (the two-step sign-in) decodes.
  const noBody = res.status === 202 && ['', 'Accepted'].includes((await res.clone().text()).trim());
  if (res.status === 204 || noBody) {
    return undefined as T;
  }
  return res.json() as Promise<T>;
}

export type Profile = components['schemas']['Profile'];

export const sessionQuery = queryOptions({
  queryKey: ['session'],
  queryFn: async () => {
    const startedAt = Date.now();
    const { data } = await api<{ data: Profile }>('/session');
    if (data.session_expires_at) recordExpiry(data.session_expires_at, undefined, undefined, data.id, startedAt, data.impersonation?.id ?? '');
    return data;
  },
  retry: false,
  staleTime: 60_000,
});

// Asks when the session ends without counting as activity, so checking does
// not keep an idle session alive.
export async function checkSessionExpiry(): Promise<void> {
  const startedAt = Date.now();
  const { data } = await api<operations['getSessionExpiry']['responses'][200]['content']['application/json']>('/session/expiry');
  recordExpiry(data.expires_at, undefined, undefined, undefined, startedAt);
}

export const passwordRequirementsQuery = queryOptions({
  queryKey: ['password-requirements'],
  queryFn: async ({ signal }) => (await api<{ data: PasswordRequirements }>('/password-reset/requirements', { signal })).data,
  staleTime: 60_000,
});

// Answers without a session: the sign-in page and the dialog over an ended
// session ask it whether to show Keep me signed in.
export const signInOptionsQuery = queryOptions({
  queryKey: ['sign-in-options'],
  queryFn: async ({ signal }) => (await api<{ data: SignInOptions }>('/session/options', { signal })).data,
});

export type TwoFactorChallenge = components['schemas']['TwoFactorChallenge'];
export type TwoFactorEnrollment = components['schemas']['TwoFactorEnrollment'];
export type LoginResult = { user: User } | { challenge: TwoFactorChallenge };

// A 202 means the password or passkey was right but the account needs a second
// step; the cookie it sets is a pending session that only the two-step endpoints
// accept.
export function loginResult(data: User | TwoFactorChallenge): LoginResult {
  return 'two_factor_required' in data ? { challenge: data } : { user: data };
}

export async function login(email: string, password: string, keepSignedIn: boolean): Promise<LoginResult> {
  const { data } = await api<{ data: User | TwoFactorChallenge }>('/session', {
    method: 'POST',
    body: JSON.stringify({ email, password, keep_signed_in: keepSignedIn }),
  });
  return loginResult(data);
}

export function completeTwoFactorLogin(code: string, recovery: boolean, trustBrowser: boolean, keepSignedIn?: boolean): Promise<LoginResult> {
  return api<{ data: User | TwoFactorChallenge }>('/session/two-factor', {
    method: 'POST',
    body: JSON.stringify({
      ...(recovery ? { recovery_code: code } : { code }),
      trust_browser: trustBrowser,
      ...(keepSignedIn === undefined ? {} : { keep_signed_in: keepSignedIn }),
    }),
  }).then((r) => loginResult(r.data));
}

export function startTwoFactorEnrollment(proof: TwoFactorProof) {
  return api<{ data: TwoFactorEnrollment }>('/security/two-factor', {
    method: 'POST',
    body: JSON.stringify(proof),
  }).then((r) => r.data);
}

// A 401 means the cookie session is already gone, which is the state sign-out asks for.
export async function logout() {
  try {
    await api<void>('/session', { method: 'DELETE' });
  } catch (err) {
    if (!(err instanceof ApiError && err.status === 401)) throw err;
  }
}

export function resetPassword(token: string, password: string) {
  return api<void>('/password-reset', {
    method: 'POST',
    body: JSON.stringify({ token, password }),
  });
}

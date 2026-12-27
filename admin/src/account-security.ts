import { queryOptions } from '@tanstack/react-query';
import qrcode from 'qrcode-generator';
import type { components, paths } from '../../web/src/lib/api/admin-schema';
import { ApiError, api, apiFile, errorText, type LoginResult, loginResult, type TwoFactorChallenge, type User } from './api';
import { localMidnight } from './calendar';

export type TwoFactorStatus = components['schemas']['TwoFactorStatus'];
export type Passkey = components['schemas']['Passkey'];
export type PasskeyCreationOptions = components['schemas']['PasskeyCreationOptions'];
export type PasskeyAssertionOptions = components['schemas']['PasskeyAssertionOptions'];
export type PasskeyCredential = components['schemas']['PasskeyCredential'];
export type TrustedBrowser = components['schemas']['TrustedBrowser'];
export type ConnectedAccount = components['schemas']['ConnectedAccount'];
export type AdminSession = components['schemas']['AdminSession'];
export type LoginHistoryEntry = components['schemas']['LoginHistoryEntry'];
export type LoginHistoryPage = paths['/api/v1/admin/login-history']['get']['responses']['200']['content']['application/json'];
export type SignInAlert = components['schemas']['SignInAlert'];
export type EmailChange = components['schemas']['EmailChange'];
export type OAuthClientGrant = { client_id: string; name: string; scopes: string[] };
export type TwoFactorProof =
  | { password: string; code?: never; passkey?: never }
  | { code: string; password?: never; passkey?: never }
  | { password: string; code: string; passkey?: never }
  | { password: string; passkey: PasskeyCredential; code?: never };

export const accountSecurityKeys = {
  all: ['account-security'] as const,
  twoFactor: () => [...accountSecurityKeys.all, 'two-factor'] as const,
  passkeys: () => [...accountSecurityKeys.all, 'passkeys'] as const,
  trustedBrowsers: () => [...accountSecurityKeys.all, 'trusted-browsers'] as const,
  connectedAccounts: () => [...accountSecurityKeys.all, 'connected-accounts'] as const,
};

export const twoFactorStatusQuery = queryOptions({
  queryKey: accountSecurityKeys.twoFactor(),
  queryFn: async ({ signal }) => (await api<{ data: TwoFactorStatus }>('/security/two-factor', { signal })).data,
  staleTime: 30_000,
});

export const passkeysQuery = queryOptions({
  queryKey: accountSecurityKeys.passkeys(),
  queryFn: async ({ signal }) => {
    try {
      return (await api<{ data: Passkey[] }>('/security/passkeys', { signal })).data;
    } catch (err) {
      // The passkeys API is 404 when the server has no WebAuthn origin set.
      if (err instanceof ApiError && err.status === 404) return null;
      throw err;
    }
  },
  staleTime: 30_000,
});

export const connectedAccountsQuery = queryOptions({
  queryKey: accountSecurityKeys.connectedAccounts(),
  queryFn: async ({ signal }) =>
    (await api<{ data: ConnectedAccount[] }>('/session/identities?include=without_email', { signal })).data,
  staleTime: 30_000,
});

export const trustedBrowsersQuery = queryOptions({
  queryKey: accountSecurityKeys.trustedBrowsers(),
  queryFn: async ({ signal }) => (await api<{ data: TrustedBrowser[] }>('/security/trusted-browsers?limit=100', { signal })).data,
});


export function startConnectedAccount(proof: TwoFactorProof, provider: string, signal?: AbortSignal) {
  return api<{ data: { url: string } }>('/session/identities', {
    method: 'POST',
    body: JSON.stringify({ ...proof, ...(provider !== 'main' && { provider }) }),
    ...(signal && { signal }),
  }).then((r) => r.data.url);
}

export function disconnectConnectedAccount(id: string, proof: TwoFactorProof) {
  return api<void>(`/session/identities/${encodeURIComponent(id)}`, {
    method: 'DELETE',
    body: JSON.stringify(proof),
  });
}

// Fails with second_step_required, which opens the proof, until this session
// may make a lasting change.
export function checkSecondStep() {
  return api<void>('/session/proof');
}

export function proveSecondStep(proof: TwoFactorProof, signal: AbortSignal) {
  return api<void>('/session/proof', {
    method: 'POST',
    signal,
    body: JSON.stringify(proof),
  });
}

export function removeTrustedBrowser(id: string) {
  return api<void>(`/security/trusted-browsers/${encodeURIComponent(id)}`, { method: 'DELETE' });
}

export function removeTrustedBrowsers() {
  return api<void>('/security/trusted-browsers', { method: 'DELETE' });
}

export function verifyAuthenticatorEnrollment(code: string) {
  return api<void>('/security/two-factor/verify', {
    method: 'POST',
    body: JSON.stringify({ code }),
  });
}

export function regenerateRecoveryCodes(proof: TwoFactorProof) {
  return api<{ data: { recovery_codes: string[] } }>('/security/two-factor/recovery-codes', {
    method: 'POST',
    body: JSON.stringify(proof),
  }).then((r) => r.data.recovery_codes);
}

export function disableTwoFactor(proof: TwoFactorProof) {
  return api<void>('/security/two-factor', {
    method: 'DELETE',
    body: JSON.stringify(proof),
  });
}

export function beginPasskeyRegistration(proof: TwoFactorProof, signal?: AbortSignal) {
  return api<{ data: PasskeyCreationOptions }>('/security/passkeys/register/begin', {
    method: 'POST',
    body: JSON.stringify(proof),
    ...(signal && { signal }),
  }).then((r) => r.data);
}

export function finishPasskeyRegistration(name: string, credential: PasskeyCredential) {
  return api<{ data: Passkey }>('/security/passkeys/register/finish', {
    method: 'POST',
    body: JSON.stringify({ name, credential }),
  }).then((r) => r.data);
}

// The same assertion a passkey sign-in uses, as the second proof of a sensitive
// change in a session from a trusted browser. It does not sign in again.
export async function getPasskeyProof(signal: AbortSignal): Promise<PasskeyCredential> {
  const { data: options } = await api<{ data: PasskeyAssertionOptions }>('/session/passkey/begin', { method: 'POST', signal });
  const credential = await getPasskey(options, signal);
  signal.throwIfAborted();
  return credential;
}

// A passkey signs in on its own. second_step makes the server refuse one that is
// not of the person whose sign-in waits.
export async function signInWithPasskey(keepSignedIn: boolean, trustBrowser: boolean): Promise<LoginResult> {
  const { data: options } = await api<{ data: PasskeyAssertionOptions }>('/session/passkey/begin', { method: 'POST' });
  const credential = await getPasskey(options);
  const { data } = await api<{ data: User | TwoFactorChallenge }>('/session/passkey/finish', {
    method: 'POST',
    body: JSON.stringify({ ...credential, second_step: true, keep_signed_in: keepSignedIn, trust_browser: trustBrowser }),
  });
  return loginResult(data);
}

export function renamePasskey(id: string, name: string) {
  return api<{ data: Passkey }>(`/security/passkeys/${encodeURIComponent(id)}`, {
    method: 'PATCH',
    body: JSON.stringify({ name }),
  }).then((r) => r.data);
}

export function deletePasskey(id: string, proof: TwoFactorProof) {
  return api<void>(`/security/passkeys/${encodeURIComponent(id)}`, {
    method: 'DELETE',
    body: JSON.stringify(proof),
  });
}

export function base64urlToArrayBuffer(value: string): ArrayBuffer {
  const base64 = value.replaceAll('-', '+').replaceAll('_', '/');
  const padded = base64 + '='.repeat((4 - (base64.length % 4)) % 4);
  const binary = atob(padded);
  const buffer = new ArrayBuffer(binary.length);
  const bytes = new Uint8Array(buffer);
  for (let i = 0; i < binary.length; i++) bytes[i] = binary.charCodeAt(i);
  return buffer;
}

export function arrayBufferToBase64url(buffer: ArrayBuffer): string {
  const bytes = new Uint8Array(buffer);
  let binary = '';
  for (let i = 0; i < bytes.length; i++) binary += String.fromCharCode(bytes[i] ?? 0);
  return btoa(binary).replaceAll('+', '-').replaceAll('/', '_').replace(/=+$/, '');
}

const authenticatorTransports = ['usb', 'nfc', 'ble', 'hybrid', 'internal'] as const;

function transports(values: string[] | undefined): AuthenticatorTransport[] | undefined {
  if (!values) return undefined;
  return values.flatMap((value) => {
    const transport = authenticatorTransports.find((candidate) => candidate === value);
    return transport ? [transport] : [];
  });
}

export function creationOptionsFromJSON(options: PasskeyCreationOptions): PublicKeyCredentialCreationOptions {
  const source = options.publicKey;
  if (!source.challenge || !source.rp || !source.user || !source.pubKeyCredParams) {
    throw new Error('The server sent incomplete passkey options.');
  }
  const publicKey: PublicKeyCredentialCreationOptions = {
    challenge: base64urlToArrayBuffer(source.challenge),
    rp: { id: source.rp.id, name: source.rp.name },
    user: {
      id: base64urlToArrayBuffer(source.user.id),
      name: source.user.name,
      displayName: source.user.displayName,
    },
    pubKeyCredParams: source.pubKeyCredParams.map((param) => ({ type: param.type, alg: param.alg })),
  };
  if (source.timeout !== undefined) publicKey.timeout = source.timeout;
  if (source.excludeCredentials) {
    publicKey.excludeCredentials = source.excludeCredentials.map((credential) => {
      const descriptor: PublicKeyCredentialDescriptor = {
        type: credential.type,
        id: base64urlToArrayBuffer(credential.id),
      };
      const credentialTransports = transports(credential.transports);
      if (credentialTransports) descriptor.transports = credentialTransports;
      return descriptor;
    });
  }
  if (source.authenticatorSelection) {
    const selection: AuthenticatorSelectionCriteria = {};
    if (source.authenticatorSelection.authenticatorAttachment) {
      selection.authenticatorAttachment = source.authenticatorSelection.authenticatorAttachment;
    }
    if (source.authenticatorSelection.requireResidentKey !== undefined) {
      selection.requireResidentKey = source.authenticatorSelection.requireResidentKey;
    }
    if (source.authenticatorSelection.residentKey) selection.residentKey = source.authenticatorSelection.residentKey;
    if (source.authenticatorSelection.userVerification) {
      selection.userVerification = source.authenticatorSelection.userVerification;
    }
    publicKey.authenticatorSelection = selection;
  }
  if (source.attestation) publicKey.attestation = source.attestation;
  return publicKey;
}

export function passkeysSupported(): boolean {
  return (
    typeof navigator !== 'undefined' &&
    typeof window !== 'undefined' &&
    Boolean(navigator.credentials) &&
    typeof window.PublicKeyCredential === 'function'
  );
}

const userVerifications = ['required', 'preferred', 'discouraged'] as const;

async function getPasskey({ publicKey }: PasskeyAssertionOptions, signal?: AbortSignal): Promise<PasskeyCredential> {
  if (!publicKey.challenge) throw new Error('The server sent incomplete passkey options.');
  const userVerification = userVerifications.find((value) => value === publicKey.userVerification);
  const credential = await navigator.credentials.get({
    ...(signal && { signal }),
    publicKey: {
      challenge: base64urlToArrayBuffer(publicKey.challenge),
      ...(publicKey.timeout !== undefined && { timeout: publicKey.timeout }),
      ...(publicKey.rpId !== undefined && { rpId: publicKey.rpId }),
      ...(userVerification && { userVerification }),
    },
  });
  if (!(credential instanceof PublicKeyCredential) || !(credential.response instanceof AuthenticatorAssertionResponse)) {
    throw new Error('The browser sent an unexpected passkey answer.');
  }
  const { authenticatorData, clientDataJSON, signature, userHandle } = credential.response;
  return {
    id: credential.id,
    rawId: arrayBufferToBase64url(credential.rawId),
    type: 'public-key',
    response: {
      authenticatorData: arrayBufferToBase64url(authenticatorData),
      clientDataJSON: arrayBufferToBase64url(clientDataJSON),
      signature: arrayBufferToBase64url(signature),
      ...(userHandle && { userHandle: arrayBufferToBase64url(userHandle) }),
    },
  };
}

export async function createPasskey(options: PasskeyCreationOptions, signal?: AbortSignal): Promise<PasskeyCredential> {
  signal?.throwIfAborted();
  const credential = await navigator.credentials.create({ ...(signal && { signal }), publicKey: creationOptionsFromJSON(options) });
  if (!(credential instanceof PublicKeyCredential) || credential.type !== 'public-key') {
    throw new Error('The browser did not create a passkey.');
  }
  if (!(credential.response instanceof AuthenticatorAttestationResponse)) {
    throw new Error('The browser sent an unexpected passkey answer.');
  }
  const response: PasskeyCredential['response'] = {
    attestationObject: arrayBufferToBase64url(credential.response.attestationObject),
    clientDataJSON: arrayBufferToBase64url(credential.response.clientDataJSON),
  };
  if (typeof credential.response.getTransports === 'function') {
    response.transports = credential.response.getTransports();
  }
  return {
    id: credential.id,
    rawId: arrayBufferToBase64url(credential.rawId),
    type: 'public-key',
    response,
  };
}

export function qrPicture(value: string): { size: number; path: string } {
  const qr = qrcode(0, 'M');
  qr.addData(value);
  qr.make();
  const modules = qr.getModuleCount();
  const margin = 4;
  let path = '';
  for (let y = 0; y < modules; y++) {
    for (let x = 0; x < modules; x++) {
      if (qr.isDark(y, x)) path += `M${x + margin} ${y + margin}h1v1h-1z`;
    }
  }
  return { size: modules + margin * 2, path };
}

export function trustedProofRequired(err: unknown): boolean {
  return err instanceof ApiError && err.status === 401 && err.problem.detail === 'enter a current authenticator code or use a passkey';
}

export function securityErrorText(err: unknown): string {
  if (err instanceof ApiError) {
    const detail = String(err.problem.detail);
    if (err.status === 401 && detail === 'invalid password') return 'Wrong password';
    if (err.status === 401 && detail === 'invalid two-step verification code') return 'Wrong code';
    if (err.status === 401 && detail === 'passkey verification failed') return 'That passkey did not work. Try again.';
    if (err.status === 401 && detail === 'passkey challenge invalid, used or expired') return 'The passkey prompt took too long. Try again.';
    return errorText(err);
  }
  if (err instanceof DOMException) {
    if (err.name === 'InvalidStateError') return 'This passkey is already registered.';
    if (err.name === 'NotAllowedError') return 'The passkey prompt was cancelled or timed out.';
    if (err.name === 'SecurityError') return 'This browser cannot use a passkey for this site.';
    if (err.name === 'AbortError') return 'The passkey prompt was interrupted.';
  }
  if (err instanceof Error && err.message) return err.message;
  return errorText(err);
}

// Sessions, login history, email change, connected apps, password and account
// deletion for the signed-in account; the screens under /account use these.
export const securityKeys = {
  sessions: ['security', 'sessions'] as const,
  loginHistory: (filters: LoginHistoryFilters & { page: number }) => ['security', 'login-history', 'list', filters] as const,
  signInAlerts: ['security', 'login-history', 'alerts'] as const,
  emailChange: ['security', 'email-change'] as const,
  oauthGrants: ['security', 'oauth-grants'] as const,
};

export const adminSessionsQuery = queryOptions({
  queryKey: securityKeys.sessions,
  queryFn: async ({ signal }) => (await api<{ data: AdminSession[] }>('/sessions', { signal })).data,
});

export const LOGIN_HISTORY_PAGE_SIZE = 100;
export const LOGIN_METHODS = {
  password: 'Password',
  totp: 'Authenticator',
  recovery_code: 'Recovery code',
  reauth_password: 'Password check',
  reauth_totp: 'Authenticator check',
  passkey: 'Passkey',
  trusted_browser: 'Trusted browser',
  oidc: 'Single sign-on',
} as const satisfies Record<LoginHistoryEntry['method'], string>;

export type LoginHistoryFilters = {
  result?: 'signed_in' | 'failed' | undefined;
  method?: LoginHistoryEntry['method'] | undefined;
  from?: string | undefined;
  to?: string | undefined;
};

// The list shows times in the browser's time zone, so its days start at that
// zone's midnight. The API leaves out the end of the range, hence the day after.
export function loginHistoryParams({ result, method, from, to }: LoginHistoryFilters): URLSearchParams {
  return new URLSearchParams({
    ...(result && { result }),
    ...(method && { method }),
    ...(from && { from: localMidnight(from) }),
    ...(to && { to: localMidnight(to, 1) }),
  });
}

export const loginHistoryQuery = ({ page, ...filters }: LoginHistoryFilters & { page: number }) =>
  queryOptions({
    queryKey: securityKeys.loginHistory({ page, ...filters }),
    queryFn: ({ signal }) => {
      const query = loginHistoryParams(filters);
      query.set('limit', String(LOGIN_HISTORY_PAGE_SIZE));
      query.set('offset', String((page - 1) * LOGIN_HISTORY_PAGE_SIZE));
      return api<LoginHistoryPage>(`/login-history?${query}`, { signal });
    },
  });

export function exportLoginHistory(filters: LoginHistoryFilters) {
  return apiFile(`/login-history/export?${loginHistoryParams(filters)}`);
}

export const signInAlertsQuery = queryOptions({
  queryKey: securityKeys.signInAlerts,
  queryFn: async ({ signal }) => (await api<{ data: SignInAlert[] }>('/login-history/alerts', { signal })).data,
});

export function dismissSignInAlert(id: string) {
  return api<void>(`/login-history/alerts/${id}/dismiss`, { method: 'POST' });
}

export const emailChangeQuery = queryOptions({
  queryKey: securityKeys.emailChange,
  queryFn: async ({ signal }) => {
    try {
      return (await api<{ data: EmailChange | null }>('/session/email-change', { signal })).data;
    } catch (err) {
      if (err instanceof ApiError && err.status === 404) return null;
      throw err;
    }
  },
});

export const oauthGrantsQuery = queryOptions({
  queryKey: securityKeys.oauthGrants,
  queryFn: async ({ signal }) => (await api<{ data: OAuthClientGrant[] }>('/oauth/grants', { signal })).data,
});

export function requestEmailChange(new_email: string, current_password: string) {
  return api<{ data: EmailChange }>('/session/email-change', {
    method: 'POST',
    body: JSON.stringify({ new_email, current_password }),
  }).then((r) => r.data);
}

export function resendEmailChange() {
  return api<{ data: EmailChange }>('/session/email-change/resend', { method: 'POST' }).then((r) => r.data);
}

export function cancelEmailChange() {
  return api<void>('/session/email-change', { method: 'DELETE' });
}

export function revokeOAuthGrant(clientID: string) {
  return api<void>(`/oauth/grants/${encodeURIComponent(clientID)}`, { method: 'DELETE' });
}

export function deleteAccount(current_password: string) {
  return api<void>('/session/account', {
    method: 'DELETE',
    body: JSON.stringify({ current_password }),
  });
}

export function changePassword(current_password: string, new_password: string) {
  return api<void>('/session/password', {
    method: 'PUT',
    body: JSON.stringify({ current_password, new_password }),
  });
}

export function deleteAdminSession(id: string) {
  return api<void>(`/sessions/${id}`, { method: 'DELETE' });
}

export function deleteOtherSessions() {
  return api<void>('/sessions', { method: 'DELETE' });
}

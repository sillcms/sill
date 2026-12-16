import { queryOptions } from '@tanstack/react-query';
import type { components } from '../../web/src/lib/api/admin-schema';
import { api, ApiError } from './api';

export type AdminSession = components['schemas']['AdminSession'];
export type LoginHistoryEntry = components['schemas']['LoginHistoryEntry'];
export type Passkey = components['schemas']['Passkey'];
export type TwoFactorStatus = components['schemas']['TwoFactorStatus'];
export type TwoFactorEnrollment = components['schemas']['TwoFactorEnrollment'];
export type EmailChange = components['schemas']['EmailChange'];
export type OAuthClientGrant = { client_id: string; name: string; scopes: string[] };
export type PasskeyCreationOptions = {
  publicKey: {
    challenge: string;
    rp: { id?: string; name: string };
    user: { id: string; name: string; displayName: string };
    pubKeyCredParams: { type: PublicKeyCredentialType; alg: number }[];
    timeout?: number;
    excludeCredentials?: { id: string; type: PublicKeyCredentialType; transports?: AuthenticatorTransport[] }[];
    authenticatorSelection?: {
      authenticatorAttachment?: AuthenticatorAttachment;
      residentKey?: ResidentKeyRequirement;
      requireResidentKey?: boolean;
      userVerification?: UserVerificationRequirement;
    };
    attestation?: AttestationConveyancePreference;
  };
};
export type PasskeyCredential = {
  id: string;
  rawId: string;
  type: 'public-key';
  response: { attestationObject: string; clientDataJSON: string };
  clientExtensionResults?: AuthenticationExtensionsClientOutputs;
};

export const securityKeys = {
  sessions: ['security', 'sessions'] as const,
  loginHistory: (offset: number) => ['security', 'login-history', offset] as const,
  passkeys: ['security', 'passkeys'] as const,
  twoFactor: ['security', 'two-factor'] as const,
  emailChange: ['security', 'email-change'] as const,
  oauthGrants: ['security', 'oauth-grants'] as const,
};

export const adminSessionsQuery = queryOptions({
  queryKey: securityKeys.sessions,
  queryFn: async ({ signal }) => (await api<{ data: AdminSession[] }>('/sessions', { signal })).data,
});

export const loginHistoryQuery = (offset: number, limit = 20) =>
  queryOptions({
    queryKey: securityKeys.loginHistory(offset),
    queryFn: async ({ signal }) =>
      (await api<{ data: LoginHistoryEntry[] }>(`/login-history?limit=${limit}&offset=${offset}`, { signal })).data,
  });

export const passkeysQuery = queryOptions({
  queryKey: securityKeys.passkeys,
  queryFn: async ({ signal }) => (await api<{ data: Passkey[] }>('/security/passkeys', { signal })).data,
});

export const twoFactorQuery = queryOptions({
  queryKey: securityKeys.twoFactor,
  queryFn: async ({ signal }) => (await api<{ data: TwoFactorStatus }>('/security/two-factor', { signal })).data,
});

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
  return api<void>(`/oauth/grants/${clientID}`, { method: 'DELETE' });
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

export function renamePasskey(id: string, name: string) {
  return api<{ data: Passkey }>(`/security/passkeys/${id}`, {
    method: 'PATCH',
    body: JSON.stringify({ name }),
  }).then((r) => r.data);
}

export function deletePasskey(id: string, password: string) {
  return api<void>(`/security/passkeys/${id}`, {
    method: 'DELETE',
    body: JSON.stringify({ password }),
  });
}

export function beginPasskeyRegistration(password: string) {
  return api<{ data: PasskeyCreationOptions }>('/security/passkeys/register/begin', {
    method: 'POST',
    body: JSON.stringify({ password }),
  }).then((r) => r.data);
}

export function finishPasskeyRegistration(name: string, credential: PasskeyCredential) {
  return api<{ data: Passkey }>('/security/passkeys/register/finish', {
    method: 'POST',
    body: JSON.stringify({ name, credential }),
  }).then((r) => r.data);
}

export function disableTwoFactor(password: string) {
  return api<void>('/security/two-factor', {
    method: 'DELETE',
    body: JSON.stringify({ password }),
  });
}

export function verifyTwoFactor(code: string) {
  return api<void>('/security/two-factor/verify', {
    method: 'POST',
    body: JSON.stringify({ code }),
  });
}

export function regenerateRecoveryCodes(password: string) {
  return api<{ data: { recovery_codes: string[] } }>('/security/two-factor/recovery-codes', {
    method: 'POST',
    body: JSON.stringify({ password }),
  }).then((r) => r.data.recovery_codes);
}

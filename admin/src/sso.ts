import { queryOptions } from '@tanstack/react-query';
import type { components } from '../../web/src/lib/api/admin-schema';
import { api } from './api';

export type OIDCProvider = components['schemas']['OIDCProvider'];
export type OIDCProviderSummary = components['schemas']['OIDCProviderSummary'];
export type OIDCSettings = components['schemas']['OIDCSettings'];
export type OIDCPolicyInput = components['schemas']['OIDCPolicyInput'];

export const ssoKeys = {
  all: ['sso'] as const,
  provider: () => [...ssoKeys.all, 'provider'] as const,
  policy: () => [...ssoKeys.all, 'policy'] as const,
};

export const ssoProviderQuery = queryOptions({
  queryKey: ssoKeys.provider(),
  queryFn: async ({ signal }) => (await api<{ data: OIDCProvider }>('/session/oidc', { signal })).data,
  staleTime: Infinity,
});

export const ssoPolicyQuery = queryOptions({
  queryKey: ssoKeys.policy(),
  queryFn: async ({ signal }) => (await api<{ data: OIDCSettings }>('/security/oidc-policy', { signal })).data,
});

export function saveSSOPolicy(input: OIDCPolicyInput) {
  return api<{ data: OIDCSettings }>('/security/oidc-policy', { method: 'PUT', body: JSON.stringify(input) }).then(
    (r) => r.data,
  );
}

// The start route is a browser navigation, not an API call: it sets the
// binding cookie and redirects to the provider.
export function ssoStartURL(returnPath = '/', keepSignedIn = false, providerKey?: string): string {
  const query = new URLSearchParams({
    redirect: returnPath,
    ...(keepSignedIn && { keep_signed_in: 'true' }),
    ...(providerKey && providerKey !== 'main' && { provider: providerKey }),
  });
  return `/api/v1/admin/session/oidc/start?${query}`;
}

// One domain per line or comma; the server lowercases and deduplicates.
export function parseDomains(text: string): string[] {
  return text
    .split(/[\s,]+/)
    .map((d) => d.trim())
    .filter(Boolean);
}

// The callback sends failures back to /login?sso=<reason>; these are the
// reasons it can send (see oidcFailureReason and auth.OIDCRefused*).
const SSO_MESSAGES: Record<string, string> = {
  expired: 'That sign-in link expired or was opened in another browser. Start again.',
  cancelled: 'Sign-in was cancelled at the provider.',
  rate_limited: 'Too many sign-in attempts. Try again in a few minutes.',
  locked: 'Too many failed sign-ins. Try again later.',
  email_unverified: 'Your provider account has no verified email address.',
  domain_not_allowed: 'Your email domain is not allowed to sign in here.',
  not_invited: 'There is no account for your email. Ask an administrator to add you.',
  not_linked:
    'An account with your email exists but is not connected to this provider. Sign in with your password, or ask an administrator.',
  two_factor_setup_required:
    'Your role needs two-step verification. Sign in with your password once to set it up.',
  account_unavailable: 'This account cannot sign in. Ask an administrator.',
  invite_email_mismatch:
    'SSO email does not match the invite. Sign in to your provider with the invited email, or open your invite link again and set a password.',
  invite_unavailable: 'This invite was used, revoked or expired. Ask the administrator who invited you for a new one.',
  failed: 'Sign-in with the provider failed. Try again.',
};

// What the callback says when the sign-in only waits for its second step.
export const SECOND_STEP_REASONS: ReadonlySet<string> = new Set(['two_factor', 'two_factor_app', 'two_factor_passkey']);

export function ssoMessage(reason: string | undefined): string {
  if (!reason || SECOND_STEP_REASONS.has(reason)) return '';
  // hasOwn keeps ?sso=__proto__ or constructor from reading Object.prototype.
  return (Object.hasOwn(SSO_MESSAGES, reason) ? SSO_MESSAGES[reason] : undefined) ?? SSO_MESSAGES.failed ?? '';
}

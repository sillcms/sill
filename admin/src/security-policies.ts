import { queryOptions } from '@tanstack/react-query';
import type { components } from '../../web/src/lib/api/admin-schema';
import { api } from './api';

export type PasswordPolicy = components['schemas']['PasswordPolicy'];
export type PasswordPolicyInput = components['schemas']['PasswordPolicyInput'];
export type SessionPolicy = components['schemas']['SessionPolicy'];
export type SessionPolicyInput = components['schemas']['SessionPolicyInput'];
export type TwoFactorPolicy = components['schemas']['TwoFactorPolicy'];
export type TwoFactorPolicyInput = components['schemas']['TwoFactorPolicyInput'];
export type SecondStepMethod = NonNullable<TwoFactorPolicy['allowed_methods']>[number];

export const policyKeys = {
  password: ['security', 'password-policy'] as const,
  session: ['security', 'session-policy'] as const,
  twoFactor: ['security', 'two-factor-policy'] as const,
};

export const passwordPolicyQuery = queryOptions({
  queryKey: policyKeys.password,
  queryFn: async ({ signal }) => (await api<{ data: PasswordPolicy }>('/security/password-policy', { signal })).data,
});

export function savePasswordPolicy(input: PasswordPolicyInput) {
  return api<{ data: PasswordPolicy }>('/security/password-policy', { method: 'PUT', body: JSON.stringify(input) }).then((r) => r.data);
}

export const sessionPolicyQuery = queryOptions({
  queryKey: policyKeys.session,
  queryFn: async ({ signal }) => (await api<{ data: SessionPolicy }>('/security/session-policy', { signal })).data,
});

export function saveSessionPolicy(input: SessionPolicyInput) {
  return api<{ data: SessionPolicy }>('/security/session-policy', { method: 'PUT', body: JSON.stringify(input) }).then((r) => r.data);
}

export const twoFactorPolicyQuery = queryOptions({
  queryKey: policyKeys.twoFactor,
  queryFn: async ({ signal }) => (await api<{ data: TwoFactorPolicy }>('/security/two-factor-policy', { signal })).data,
});

export function saveTwoFactorPolicy(input: TwoFactorPolicyInput) {
  return api<{ data: TwoFactorPolicy }>('/security/two-factor-policy', { method: 'PUT', body: JSON.stringify(input) }).then((r) => r.data);
}

// Friendly whole units for session lifetimes: the API stores seconds.
export const TIME_UNITS = [
  { value: 60, label: 'minutes' },
  { value: 3600, label: 'hours' },
  { value: 86400, label: 'days' },
] as const;

export function secondsToUnit(seconds: number): { value: number; unit: number } {
  for (let i = TIME_UNITS.length - 1; i >= 0; i--) {
    const unit = TIME_UNITS[i]?.value ?? 60;
    if (seconds >= unit && seconds % unit === 0) return { value: seconds / unit, unit };
  }
  return { value: Math.max(1, Math.round(seconds / 60)), unit: 60 };
}

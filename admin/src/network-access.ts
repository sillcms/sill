import { type QueryClient, queryOptions } from '@tanstack/react-query';
import type { components } from '../../web/src/lib/api/admin-schema';
import { ApiError, api } from './api';
import { isNetworkRefusal } from './network-block';

export type NetworkAccess = components['schemas']['NetworkAccess'];
export type NetworkAccessNetwork = components['schemas']['NetworkAccessNetwork'];
export type NetworkAccessInput = components['schemas']['NetworkAccessInput'];
export type NetworkAccessCheck = components['schemas']['NetworkAccessCheck'];
export type NetworkAccessAttempt = components['schemas']['NetworkAccessAttempt'];
export type Gateway = components['schemas']['NetworkAccessGateway'];
export type GatewayCheck = components['schemas']['NetworkAccessGatewayCheck'];
export type GatewaySettings = components['schemas']['NetworkAccessGatewayCheckInput'];
export type NetworkMode = NetworkAccess['mode'];

export const networkAccessKeys = {
  all: ['security', 'network-access'] as const,
  rule: () => [...networkAccessKeys.all, 'rule'] as const,
  attempts: () => [...networkAccessKeys.all, 'attempts'] as const,
};

export const GUIDE_URL = 'https://sill-docs-4am.pages.dev/guides/secure-the-admin/';

const BASE = '/security/network-access';

export const readNetworkAccess = async (signal?: AbortSignal) => (await api<{ data: NetworkAccess }>(BASE, signal && { signal })).data;

export const networkAccessQuery = queryOptions({
  queryKey: networkAccessKeys.rule(),
  queryFn: ({ signal }) => readNetworkAccess(signal),
  // The former rule returns by itself when nobody confirms, here or elsewhere.
  refetchInterval: ({ state }) => (state.data?.confirm_by ? 10_000 : false),
});

// The API's largest page. The list is a hint about who is missing from the rule, not a record.
export const ATTEMPTS_LIMIT = 100;

export const networkAttemptsQuery = queryOptions({
  queryKey: networkAccessKeys.attempts(),
  queryFn: async ({ signal }) => (await api<{ data: NetworkAccessAttempt[] }>(`${BASE}/blocked?limit=${ATTEMPTS_LIMIT}`, { signal })).data,
});

export function saveNetworkAccess(input: NetworkAccessInput) {
  return api<{ data: NetworkAccess }>(BASE, { method: 'PUT', body: JSON.stringify(input) }).then((r) => r.data);
}

export function confirmNetworkAccess(version: string) {
  return api<{ data: NetworkAccess }>(`${BASE}/confirm`, { method: 'POST', body: JSON.stringify({ version }) }).then((r) => r.data);
}

export function checkNetworkAddress(address: string) {
  return api<{ data: NetworkAccessCheck }>(`${BASE}/check`, { method: 'POST', body: JSON.stringify({ address }) }).then((r) => r.data);
}

// Whether the request it is sent with carries a pass these settings accept.
export function checkGateway(settings: GatewaySettings) {
  return api<{ data: GatewayCheck }>(`${BASE}/gateway/check`, { method: 'POST', body: JSON.stringify(settings) }).then((r) => r.data);
}

export async function followRule(queryClient: QueryClient, saved: NetworkAccess) {
  // A read that began before the change would bring the old rule back.
  await queryClient.cancelQueries({ queryKey: networkAccessKeys.rule() });
  queryClient.setQueryData(networkAccessKeys.rule(), saved);
  void queryClient.invalidateQueries({ queryKey: networkAccessKeys.attempts() });
}

export const CHANGED_ELSEWHERE = 'Someone else changed this rule. This is the newest version; make your change again if it is still needed.';

// Errors the person already sees somewhere else: the closed proof dialog, the
// page over the admin, or the sign-in dialog.
export const shownElsewhere = (error: unknown) =>
  error instanceof ApiError && (error.proofCancelled || error.status === 401 || isNetworkRefusal(error.problem));

export const refusalCode = (error: unknown) => (error instanceof ApiError ? error.problem.code : undefined);

const IPV4 = /^(?:(?:25[0-5]|2[0-4]\d|1\d\d|[1-9]?\d)(?:\.(?!$)|$)){4}$/;

// The API answers "not allowed" for a text that is no address, so a typing
// mistake has to be caught here.
export function isAddress(value: string): boolean {
  if (IPV4.test(value)) return true;
  if (!value.includes(':') || !/^[0-9a-fA-F:.]+$/.test(value)) return false;
  return URL.canParse(`http://[${value}]`);
}

// One address or a range, as the API accepts it. Whether the range is too wide
// or already there is the API's answer.
export function isRange(value: string): boolean {
  const [address = '', bits, ...rest] = value.split('/');
  return rest.length === 0 && isAddress(address) && (bits === undefined || /^\d{1,3}$/.test(bits));
}

// A single address without the /32 or /128 the API adds to it.
export const shownRange = (range: string) => range.replace(range.includes(':') ? /\/128$/ : /\/32$/, '');

const KIND: Record<NetworkAccessAttempt['kind'], string> = {
  sign_in: 'Sign-in page',
  admin: 'Admin',
  token: 'API token',
  mcp: 'AI tools (MCP)',
  oauth: 'Connecting an app',
  other: 'More attempts, not listed one by one',
};

export function attemptText({ kind, subject, count }: NetworkAccessAttempt): string {
  const what = !subject ? KIND[kind] : kind === 'token' ? `API token “${subject}”` : kind === 'mcp' ? `${subject}, with AI tools (MCP)` : `${subject}, opened the admin`;
  return count > 1 ? `${what}, ${count.toLocaleString('en-US')} requests` : what;
}

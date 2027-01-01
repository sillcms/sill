import { queryOptions } from '@tanstack/react-query';
import type { components } from '../../web/src/lib/api/admin-schema';
import { ApiError, api } from './api';

export type MonitoringOverview = components['schemas']['MonitoringOverview'];
export type MonitoringConnection = components['schemas']['MonitoringConnection'];
export type MonitoringConnectionInput = components['schemas']['MonitoringConnectionInput'];
export type MonitoringSignalStatus = components['schemas']['MonitoringSignalStatus'];
export type MonitoringTestResult = components['schemas']['MonitoringTestResult'];
export type MonitoringFailure = NonNullable<MonitoringTestResult['failure']>;

const FAILURE_TEXT: Record<MonitoringFailure, string> = {
  key_refused: 'The service refused the key.',
  not_found: 'The service has nothing at this address.',
  rejected: 'The service refused the data.',
  rate_limited: 'The service gets more than it allows.',
  service_error: 'The service had an error of its own.',
  unreachable: "Sill can't reach the service.",
  certificate: "Sill doesn't trust the service's certificate.",
  timeout: "The service didn't answer in time.",
};

// What to check depends on where the connection was set.
const ENVIRONMENT_HINT: Partial<Record<MonitoringFailure, string>> = {
  key_refused: 'Check the key in OTEL_EXPORTER_OTLP_HEADERS.',
  not_found: 'Check OTEL_EXPORTER_OTLP_ENDPOINT.',
};
const CONNECTION_HINT: Partial<Record<MonitoringFailure, string>> = {
  key_refused: 'Check the key and the header name.',
  not_found: 'Check the address.',
  unreachable: 'Check the address.',
};

export function monitoringFailureText(failure: MonitoringFailure, source: MonitoringOverview['source']): string {
  const hint = (source === 'environment' ? ENVIRONMENT_HINT : CONNECTION_HINT)[failure];
  return hint ? `${FAILURE_TEXT[failure]} ${hint}` : FAILURE_TEXT[failure];
}

// The fixed code of a try the service did not accept, or undefined for any other error.
export function refusedTry(error: unknown): MonitoringFailure | undefined {
  if (!(error instanceof ApiError)) return undefined;
  return failureCodes.find((code) => code === error.problem.failure);
}
const failureCodes: MonitoringFailure[] = ['key_refused', 'not_found', 'rejected', 'rate_limited', 'service_error', 'unreachable', 'certificate', 'timeout'];

export const monitoringKeys = {
  all: ['monitoring'] as const,
  status: () => [...monitoringKeys.all, 'status'] as const,
};

export const monitoringQuery = queryOptions({
  queryKey: monitoringKeys.status(),
  queryFn: async ({ signal }) => (await api<{ data: MonitoringOverview }>('/monitoring', { signal })).data,
  // A change reaches this server within moments, or within a minute when it missed the notice.
  refetchInterval: ({ state }) => (state.data?.up_to_date === false ? 2_000 : 10_000),
});

// With the version of the stored connection, only a server that runs it sends the test.
export function sendMonitoringTestLog(version: string | undefined) {
  return api<{ data: MonitoringTestResult }>('/monitoring/test', { method: 'POST', headers: version === undefined ? {} : ifMatch(version) });
}

// Whether this server follows a connection that is on and still sends less than it asks for.
export function cannotUse({ source, connection, logs, metrics, up_to_date }: MonitoringOverview): boolean {
  return source === 'admin' && up_to_date && !!connection?.enabled && connection.key === 'saved' && ((connection.logs && !logs.on) || (connection.metrics && !metrics.on));
}

export function saveMonitoringConnection(input: MonitoringConnectionInput) {
  return api<{ data: MonitoringConnection }>('/monitoring/connection', { method: 'PUT', body: JSON.stringify(input) });
}

const ifMatch = (version: string) => ({ 'If-Match': `"${version}"` });

export function setMonitoringSending(enabled: boolean, version: string) {
  return api<{ data: MonitoringConnection }>('/monitoring/connection', { method: 'PATCH', body: JSON.stringify({ enabled }), headers: ifMatch(version) });
}

export function removeMonitoringConnection(version: string) {
  return api<void>('/monitoring/connection', { method: 'DELETE', headers: ifMatch(version) });
}

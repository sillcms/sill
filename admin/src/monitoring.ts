import { queryOptions } from '@tanstack/react-query';
import type { components } from '../../web/src/lib/api/admin-schema';
import { api } from './api';

export type MonitoringStatus = components['schemas']['MonitoringStatus'];
export type MonitoringSignalStatus = components['schemas']['MonitoringSignalStatus'];
export type MonitoringTestResult = components['schemas']['MonitoringTestResult'];
export type MonitoringFailure = NonNullable<MonitoringTestResult['failure']>;

export const MONITORING_FAILURE_TEXT: Record<MonitoringFailure, string> = {
  key_refused: 'The service refused the key. Check the key in OTEL_EXPORTER_OTLP_HEADERS.',
  not_found: 'The service has nothing at this address. Check OTEL_EXPORTER_OTLP_ENDPOINT.',
  rejected: 'The service refused the data.',
  rate_limited: 'The service gets more than it allows. Sill tries again.',
  service_error: 'The service had an error of its own. Sill tries again.',
  unreachable: "Sill can't reach the service.",
  certificate: "Sill doesn't trust the service's certificate.",
  timeout: "The service didn't answer in time.",
};

export const monitoringKeys = {
  all: ['monitoring'] as const,
  status: () => [...monitoringKeys.all, 'status'] as const,
};

export const monitoringQuery = queryOptions({
  queryKey: monitoringKeys.status(),
  queryFn: async ({ signal }) => (await api<{ data: MonitoringStatus }>('/monitoring', { signal })).data,
  refetchInterval: 10_000,
});

export function sendMonitoringTestLog() {
  return api<{ data: MonitoringTestResult }>('/monitoring/test', { method: 'POST' });
}

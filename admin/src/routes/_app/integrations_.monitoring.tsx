import { useMutation, useQuery, useQueryClient, useSuspenseQuery } from '@tanstack/react-query';
import { createFileRoute } from '@tanstack/react-router';
import type { ReactNode } from 'react';
import { sessionQuery } from '../../api';
import { can } from '../../capabilities';
import { formatDateTime } from '../../format';
import { MONITORING_FAILURE_TEXT, monitoringKeys, monitoringQuery, sendMonitoringTestLog, type MonitoringSignalStatus } from '../../monitoring';
import { Badge, type BadgeTone } from '../../ui/Badge';
import { Button } from '../../ui/Button';
import { Card, EmptyState, LoadError, Page, PageHeader } from '../../ui/Page';
import '../../integrations.css';

export const Route = createFileRoute('/_app/integrations_/monitoring')({ component: MonitoringPage });

const GUIDE_URL = 'https://github.com/sillcms/sill/blob/main/docs/guides/logging.md';

function MonitoringPage() {
  const { data: profile } = useSuspenseQuery(sessionQuery);
  const queryClient = useQueryClient();
  const allowed = can(profile, 'integrations:manage');
  const status = useQuery({ ...monitoringQuery, enabled: allowed });
  const testLog = useMutation({
    mutationFn: sendMonitoringTestLog,
    onSuccess: () => void queryClient.invalidateQueries({ queryKey: monitoringKeys.status() }),
  });
  if (!allowed) return <Page><PageHeader title="Monitoring" /><EmptyState title="Your role cannot view monitoring" /></Page>;
  return <Page label="Monitoring" className="integration-page">
    <PageHeader title="Monitoring" sub="Send Sill's logs and metrics to the monitoring service you use." />
    <p className="pg-note">Each server keeps its own status.</p>
    {status.isPending ? <p role="status">Loading the monitoring status…</p> : status.isError ? <LoadError what="the monitoring status" onRetry={() => void status.refetch()} /> : !status.data.logs.on && !status.data.metrics.on ? (
      <EmptyState title="Nothing is sent. Set OTEL_EXPORTER_OTLP_ENDPOINT on the server and restart Sill.">
        <a href={GUIDE_URL} target="_blank" rel="noreferrer">Logging guide</a>
      </EmptyState>
    ) : (
      <Card title="Arrival" className="integration-category">
        <ul>
          <SignalRow name="Logs" signal={status.data.logs}
            action={status.data.logs.on && <Button busy={testLog.isPending} onClick={() => testLog.mutate()}>Send a test log</Button>}
            result={<div role="status" aria-live="polite">
              {testLog.data && <p>{testLog.data.data.accepted ? 'The service accepted the test log. Search for "Test log from Sill".' : `The test log was not accepted. ${testLog.data.data.failure ? MONITORING_FAILURE_TEXT[testLog.data.data.failure] : ''}`}</p>}
            </div>} />
          <SignalRow name="Metrics" signal={status.data.metrics} />
        </ul>
      </Card>
    )}
  </Page>;
}

function SignalRow({ name, signal, action, result }: { name: string; signal: MonitoringSignalStatus; action?: ReactNode; result?: ReactNode }) {
  const state = signalState(signal);
  return <li className="integration-row">
    <div className="integration-copy">
      <h3>{name}</h3>
      <p>{signal.host ? <bdi>{signal.host}</bdi> : 'No address.'}</p>
      <p>{signal.last_accepted_at ? <>Last accepted <time dateTime={signal.last_accepted_at}>{formatDateTime(signal.last_accepted_at)}</time></> : 'No answer accepted yet.'}</p>
      {signal.failure !== '' && <p>{MONITORING_FAILURE_TEXT[signal.failure]}</p>}
    </div>
    <div className="integration-status">
      <Badge tone={state.tone}>{state.label}</Badge>
      {action}
      {result}
    </div>
  </li>;
}

function signalState(signal: MonitoringSignalStatus): { label: string; tone: BadgeTone } {
  if (!signal.on) return { label: 'Off', tone: 'default' };
  if (signal.failure !== '') return { label: 'Not accepted', tone: 'err' };
  if (signal.last_accepted_at !== null) return { label: 'Accepted', tone: 'ok' };
  return { label: 'Waiting for the first answer', tone: 'warn' };
}

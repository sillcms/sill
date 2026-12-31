import { useMutation, useQuery, useQueryClient, useSuspenseQuery, type UseQueryResult } from '@tanstack/react-query';
import { createFileRoute } from '@tanstack/react-router';
import type { ReactNode } from 'react';
import { sessionQuery } from '../../api';
import { can } from '../../capabilities';
import { formatDateTime } from '../../format';
import { MONITORING_FAILURE_TEXT, monitoringKeys, monitoringQuery, sendMonitoringTestLog, type MonitoringSignalStatus, type MonitoringStatus, type MonitoringTestResult } from '../../monitoring';
import { Badge, type BadgeTone } from '../../ui/Badge';
import { Button } from '../../ui/Button';
import { Card, EmptyState, LoadError, Page, PageHeader } from '../../ui/Page';
import '../../integrations.css';

export const Route = createFileRoute('/_app/integrations_/monitoring')({ component: MonitoringPage });

const GUIDE_URL = 'https://github.com/sillcms/sill/blob/main/docs/guides/logging.md';

// Both times are the server's, in UTC, without trailing zeros. Date would drop
// everything below a millisecond; as text without the Z they sort in full.
function isLater(time: string | null | undefined, than: string) {
  return !!time && time.replace('Z', '') > than.replace('Z', '');
}

function MonitoringPage() {
  const { data: profile } = useSuspenseQuery(sessionQuery);
  const queryClient = useQueryClient();
  const allowed = can(profile, 'integrations:manage');
  const status = useQuery({ ...monitoringQuery, enabled: allowed });
  const testLog = useMutation({
    mutationFn: async () => (await sendMonitoringTestLog()).data,
    onSuccess: () => void queryClient.invalidateQueries({ queryKey: monitoringKeys.status() }),
  });
  // A refused test is old news once the service has accepted logs after it.
  const outdated = testLog.data?.accepted === false && isLater(status.data?.logs.last_accepted_at, testLog.data.answered_at);
  if (!allowed) return <Page><PageHeader title="Monitoring" /><EmptyState title="Your role cannot view monitoring" /></Page>;
  return <Page label="Monitoring" className="integration-page">
    <PageHeader title="Monitoring" sub="Send Sill's logs and metrics to the monitoring service you use." />
    <p className="pg-note">Each server keeps its own status.</p>
    <MonitoringContent status={status} testAnswer={outdated ? undefined : testLog.data} testing={testLog.isPending} onTest={() => testLog.mutate()} />
  </Page>;
}

function MonitoringContent({ status, testAnswer, testing, onTest }: { status: UseQueryResult<MonitoringStatus>; testAnswer: MonitoringTestResult | undefined; testing: boolean; onTest: () => void }) {
  if (status.isPending) return <p role="status">Loading the monitoring status…</p>;
  const failed = status.isError && <LoadError what="the monitoring status" onRetry={() => void status.refetch()} />;
  if (!status.data) return failed;
  if (!status.data.logs.on && !status.data.metrics.on) {
    return <>{failed}<EmptyState title="Nothing is sent. Set OTEL_EXPORTER_OTLP_ENDPOINT on the server and restart Sill.">
      <a href={GUIDE_URL} target="_blank" rel="noreferrer">Logging guide</a>
    </EmptyState></>;
  }
  return <>{failed}<Card title="Status" className="integration-category">
    <ul>
      <SignalRow name="Logs" signal={status.data.logs}
        action={status.data.logs.on && <Button busy={testing} onClick={onTest}>Send a test log</Button>}
        resultFailure={testAnswer?.failure}
        result={<div role="status" aria-live="polite">{testAnswer && <p>{testAnswerText(testAnswer)}</p>}</div>} />
      <SignalRow name="Metrics" signal={status.data.metrics} />
    </ul>
  </Card></>;
}

function testAnswerText(answer: MonitoringTestResult): string {
  if (answer.accepted) return 'The service accepted the test log. Search for "Test log from Sill".';
  return `The test log was not accepted. ${answer.failure ? MONITORING_FAILURE_TEXT[answer.failure] : ''}`;
}

function SignalRow({ name, signal, action, result, resultFailure }: { name: string; signal: MonitoringSignalStatus; action?: ReactNode; result?: ReactNode; resultFailure?: MonitoringTestResult['failure'] }) {
  const state = signalState(signal);
  return <li className="integration-row">
    <div className="integration-copy">
      <h3>{name}</h3>
      {signal.on && <p>{signal.host ? <bdi>{signal.host}</bdi> : 'The address on the server is not valid.'}</p>}
      {signal.on && <p>{signal.last_accepted_at ? <>Last accepted <time dateTime={signal.last_accepted_at}>{formatDateTime(signal.last_accepted_at)}</time></> : 'Nothing was accepted yet.'}</p>}
      {signal.failure !== '' && signal.failure !== resultFailure && <p>{MONITORING_FAILURE_TEXT[signal.failure]}</p>}
      {result}
    </div>
    <div className="integration-status">
      <Badge tone={state.tone}>{state.label}</Badge>
      {action}
    </div>
  </li>;
}

function signalState(signal: MonitoringSignalStatus): { label: string; tone: BadgeTone } {
  if (!signal.on) return { label: 'Off', tone: 'default' };
  if (signal.failure !== '') return { label: 'Not accepted', tone: 'err' };
  if (signal.last_accepted_at !== null) return { label: 'Accepted', tone: 'ok' };
  return { label: 'Waiting for the first answer', tone: 'warn' };
}

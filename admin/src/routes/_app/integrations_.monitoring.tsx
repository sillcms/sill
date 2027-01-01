import { useMutation, useQuery, useQueryClient, useSuspenseQuery, type UseQueryResult } from '@tanstack/react-query';
import { createFileRoute } from '@tanstack/react-router';
import { type ReactNode, useRef, useState } from 'react';
import { sessionQuery } from '../../api';
import { can } from '../../capabilities';
import { formatDateTime } from '../../format';
import { monitoringFailureText, monitoringKeys, monitoringQuery, notPickedUp, sendMonitoringTestLog, type MonitoringOverview, type MonitoringSignalStatus, type MonitoringTestResult } from '../../monitoring';
import { ConnectMonitoring, MonitoringConnectionCard } from '../../monitoring-connection-card';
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
    mutationFn: async (_connection: string | undefined) => (await sendMonitoringTestLog()).data,
    onSuccess: () => void queryClient.invalidateQueries({ queryKey: monitoringKeys.status() }),
  });
  const connectionVersion = status.data?.connection?.version;
  // A test is old news once the connection changed, and a refused one once the service has accepted logs after it.
  const outdated = testLog.variables !== connectionVersion || testLog.data?.accepted === false && isLater(status.data?.logs.last_accepted_at, testLog.data.answered_at);
  if (!allowed) return <Page><PageHeader title="Monitoring" /><EmptyState title="Your role cannot view monitoring" /></Page>;
  return <Page label="Monitoring" className="integration-page">
    <PageHeader title="Monitoring" sub="Send Sill's logs and metrics to the monitoring service you use." />
    <p className="pg-note">Each server keeps its own status.</p>
    <MonitoringContent status={status} testAnswer={outdated ? undefined : testLog.data} testing={testLog.isPending} onTest={() => testLog.mutate(connectionVersion)} />
  </Page>;
}

function MonitoringContent({ status, testAnswer, testing, onTest }: { status: UseQueryResult<MonitoringOverview>; testAnswer: MonitoringTestResult | undefined; testing: boolean; onTest: () => void }) {
  // Kept here because the refreshed state can show the other card.
  const handOver = useRef(false);
  const [changedElsewhere, setChangedElsewhere] = useState(false);
  if (status.isPending) return <p role="status">Loading the monitoring status…</p>;
  const failed = status.isError && <LoadError what="the monitoring status" onRetry={() => void status.refetch()} />;
  if (!status.data) return failed;
  const { source, connection, logs, metrics } = status.data;
  const changed = changedElsewhere && <p role="alert" className="pg-alert">Someone else changed this connection. The latest state is shown.</p>;
  if (source === '') {
    return <>{failed}{changed}<EmptyState title="Nothing is sent. Connect the monitoring service you use.">
      <div className="pg-row">
        <ConnectMonitoring handOver={handOver} onOpen={() => setChangedElsewhere(false)} onConflict={() => setChangedElsewhere(true)} />
        <a href={GUIDE_URL} target="_blank" rel="noreferrer">Logging guide</a>
      </div>
    </EmptyState></>;
  }
  return <>{failed}{changed}
    {source === 'environment' && <p className="pg-note">The server's environment decides where logs and metrics go.</p>}
    {connection && <MonitoringConnectionCard connection={connection} waiting={source === 'environment'} handOver={handOver} onChangedElsewhere={setChangedElsewhere} />}
    {(source === 'environment' || connection?.enabled) && <Card title="Status" className="integration-category">
      {notPickedUp(status.data) && <p role="status" className="pg-note">This server doesn't use the connection yet. That takes a minute at most; after that, look in the server's log.</p>}
      <ul>
        <SignalRow name="Logs" signal={logs} source={source}
          action={logs.on && <Button busy={testing} onClick={onTest}>Send a test log</Button>}
          resultFailure={testAnswer?.failure}
          result={<div role="status" aria-live="polite">{testAnswer && <p>{testAnswerText(testAnswer, source)}</p>}</div>} />
        <SignalRow name="Metrics" signal={metrics} source={source} />
      </ul>
    </Card>}
  </>;
}

function testAnswerText(answer: MonitoringTestResult, source: MonitoringOverview['source']): string {
  if (answer.accepted) return 'The service accepted the test log. Search for "Test log from Sill".';
  return `The test log was not accepted. ${answer.failure ? monitoringFailureText(answer.failure, source) : ''}`;
}

function SignalRow({ name, signal, source, action, result, resultFailure }: { name: string; signal: MonitoringSignalStatus; source: MonitoringOverview['source']; action?: ReactNode; result?: ReactNode; resultFailure?: MonitoringTestResult['failure'] }) {
  const state = signalState(signal);
  return <li className="integration-row">
    <div className="integration-copy">
      <h3>{name}</h3>
      {signal.on && <p>{signal.host ? <bdi>{signal.host}</bdi> : 'The address on the server is not valid.'}</p>}
      {signal.on && <p>{signal.last_accepted_at ? <>Last accepted <time dateTime={signal.last_accepted_at}>{formatDateTime(signal.last_accepted_at)}</time></> : 'Nothing was accepted yet.'}</p>}
      {signal.failure !== '' && signal.failure !== resultFailure && <p>{monitoringFailureText(signal.failure, source)}</p>}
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

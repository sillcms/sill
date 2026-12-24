import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  applyRunResult,
  checkCard,
  groupChecks,
  type ReadinessCheck,
  readinessQuery,
  runErrorText,
  runReadiness,
} from './agent-readiness';
import { errorText } from './api';
import { formatDateTime } from './format';
import { Badge } from './ui/Badge';
import { Button } from './ui/Button';

// The id of an agent card's article, so a failing check can open it.
export function agentCardId(card: string): string {
  return `ag-card-${card}`;
}

// Scrolls to the card and moves focus there, so keyboard and screen reader
// users carry on from the card. The router owns the URL, so the hash is not set.
function openCard(card: string) {
  const el = document.getElementById(agentCardId(card));
  if (!el) return;
  const smooth = !window.matchMedia('(prefers-reduced-motion: reduce)').matches;
  el.scrollIntoView({ behavior: smooth ? 'smooth' : 'auto', block: 'start' });
  el.focus({ preventScroll: true });
}

// The readiness score from the last run of the checks against the live site,
// and a button that runs them again. Check text can carry what the site sent,
// so it is only ever rendered as text.
export function ReadinessPanel() {
  const client = useQueryClient();
  const { data, isPending, isError, error } = useQuery(readinessQuery);
  const run = useMutation({
    mutationFn: runReadiness,
    meta: { errorToast: false },
    onSuccess: (result) => applyRunResult(client, result),
  });
  let summary: string;
  if (isPending) summary = 'Loading the last result…';
  else if (isError) summary = errorText(error);
  else if (!data) summary = 'Not run yet';
  else summary = `${data.passed} of ${data.total} checks pass. Checked ${formatDateTime(data.ran_at)} against ${data.target}.`;
  return (
    <section className="ag-score" aria-labelledby="ag-score-title" aria-busy={run.isPending}>
      <header className="ag-score-head">
        <div>
          <h2 id="ag-score-title">Readiness score</h2>
          <p className="ag-score-summary" aria-live="polite">
            {data && (
              <span className="ag-score-value">
                {data.score}
                <span className="ag-score-of">/100</span>
              </span>
            )}
            <span>{summary}</span>
          </p>
        </div>
        <div className="ag-score-run">
          <Button variant="primary" onClick={() => run.mutate()} disabled={run.isPending}>
            {run.isPending ? 'Running…' : data ? 'Run again' : 'Run'}
          </Button>
          {run.isError && (
            <p className="ag-score-error" role="alert">
              {runErrorText(run.error)}
            </p>
          )}
        </div>
      </header>
      {data && groupChecks(data.checks).map((group) => (
        <div key={group.id} className="ag-score-group">
          <h3>{group.title}</h3>
          <ul>
            {group.checks.map((check) => <CheckRow key={check.id} check={check} />)}
          </ul>
        </div>
      ))}
    </section>
  );
}

function CheckRow({ check }: { check: ReadinessCheck }) {
  const failed = check.status === 'fail';
  const card = checkCard[check.id];
  return (
    <li className="ag-check">
      <div className="ag-check-head">
        <Badge tone={failed ? 'err' : 'ok'}>{failed ? 'Fail' : 'Pass'}</Badge>
        <strong>{check.title}</strong>
      </div>
      {check.message && <p className="ag-check-message">{check.message}</p>}
      <p className="ag-check-meaning">{check.meaning}</p>
      {failed && (
        <p className="ag-check-fix">
          {check.fix}
          {!card && ' No setting in the admin changes this.'}
          {card && (
            <>
              {' '}
              <a
                href={`#${agentCardId(card)}`}
                className="ag-check-link"
                onClick={(event) => {
                  event.preventDefault();
                  openCard(card);
                }}
              >
                How to fix<span className="visually-hidden"> {check.title}</span>
              </a>
            </>
          )}
        </p>
      )}
    </li>
  );
}

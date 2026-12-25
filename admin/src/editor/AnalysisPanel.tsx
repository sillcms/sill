import { useEffect, useMemo, useState } from 'react';
import { useFormContext, useWatch } from 'react-hook-form';
import { analyze, type CheckStatus } from './analysis';
import type { EntryFormValues } from './form';

const LABEL: Record<CheckStatus, string> = { good: 'Good', warn: 'Improve', bad: 'Problem' };
// A long body takes tens of milliseconds to analyse, too slow to repeat on
// every keystroke.
const ANALYSIS_DELAY = 300;

function useSettled<T>(value: T, delay: number): T {
  const [settled, setSettled] = useState(value);
  useEffect(() => {
    const timer = setTimeout(() => setSettled(value), delay);
    return () => clearTimeout(timer);
  }, [value, delay]);
  return settled;
}

export function AnalysisPanel({ readOnly }: { readOnly: boolean }) {
  const {
    control,
    register,
    formState: { errors },
  } = useFormContext<EntryFormValues>();
  const [title, slug, body, seoTitle, description, keyword] = useWatch({
    control,
    name: ['title', 'slug', 'body', 'seo.title', 'seo.description', 'focus_keyword'],
  });
  const input = useMemo(
    () => ({ title, slug, body, seoTitle, description, keyword }),
    [title, slug, body, seoTitle, description, keyword],
  );
  const settled = useSettled(input, ANALYSIS_DELAY);
  const { metrics, checks } = useMemo(() => analyze(settled), [settled]);

  return (
    <section className="panel" aria-labelledby="analysis-title">
      <h2 id="analysis-title">Content analysis</h2>
      <p className="hint">
        {metrics.words} words · {metrics.characters} characters · {metrics.readingMinutes} min read
      </p>
      <label htmlFor="focus-keyword">Focus keyword</label>
      <input
        id="focus-keyword"
        dir="auto"
        {...register('focus_keyword')}
        readOnly={readOnly}
        aria-invalid={errors.focus_keyword ? true : undefined}
        aria-describedby={`focus-keyword-help${errors.focus_keyword ? ' focus-keyword-error' : ''}`}
      />
      <p id="focus-keyword-help" className="hint">
        Checks where the page uses it. Saved with the entry and shown only in the admin.
      </p>
      {errors.focus_keyword && (
        <p id="focus-keyword-error" className="ed-error">
          {errors.focus_keyword.message}
        </p>
      )}
      <ul className="checks">
        {checks.map((c) => (
          <li key={c.id} className={`check check-${c.status}`}>
            <strong>{LABEL[c.status]}:</strong> {c.message}
          </li>
        ))}
      </ul>
    </section>
  );
}

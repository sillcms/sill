import { useState } from 'react';
import { useFormContext, useWatch } from 'react-hook-form';
import { analyze, type CheckStatus } from './analysis';
import type { EntryFormValues } from './form';

const LABEL: Record<CheckStatus, string> = { good: 'Good', warn: 'Improve', bad: 'Problem' };

export function AnalysisPanel() {
  const { control } = useFormContext<EntryFormValues>();
  const [title, slug, body, seoTitle, description] = useWatch({
    control,
    name: ['title', 'slug', 'body', 'seo.title', 'seo.description'],
  });
  // Not saved with the entry: the seo object is public, and a focus keyword is
  // an editor's note.
  const [keyword, setKeyword] = useState('');
  const { metrics, checks } = analyze({ title, slug, body, seoTitle, description, keyword });

  return (
    <section className="panel" aria-labelledby="analysis-title">
      <h2 id="analysis-title">Content analysis</h2>
      <p className="hint">
        {metrics.words} words · {metrics.characters} characters · {metrics.readingMinutes} min read
      </p>
      <label htmlFor="focus-keyword">Focus keyword</label>
      <input id="focus-keyword" value={keyword} onChange={(e) => setKeyword(e.target.value)} aria-describedby="focus-keyword-help" />
      <p id="focus-keyword-help" className="hint">
        Checks where the page uses it. Not saved with the entry.
      </p>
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

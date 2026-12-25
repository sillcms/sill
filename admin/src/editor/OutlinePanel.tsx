import type { OutlineHeading } from './outline';
import { useEntryText } from './entry-text';

export function OutlinePanel({
  headings,
  onSelect,
}: {
  headings: readonly OutlineHeading[];
  onSelect: (heading: OutlineHeading) => void;
}) {
  const text = useEntryText();
  return (
    <section className="panel" aria-labelledby="outline-title">
      <h2 id="outline-title">Document outline</h2>
      {headings.length === 0 ? (
        <p className="hint">No headings yet. Add Heading 2, 3 or 4 blocks to build an outline.</p>
      ) : (
        <ol className="outline">
          {headings.map((h) => (
            <li key={`${h.pos} ${h.section?.field ?? ''} ${h.section?.nth ?? ''}`} className={`outline-item outline-depth-${h.depth}${h.skipped ? ' outline-skipped' : ''}`}>
              <button type="button" className="outline-button" onClick={() => onSelect(h)}>
                <span className="outline-level">H{h.level}</span>{' '}
                <bdi className="outline-text" {...text}>{h.text || 'Untitled heading'}</bdi>
                {h.skipped && (
                  <>
                    {' '}
                    <span className="outline-skip">Skipped level</span>
                  </>
                )}
              </button>
            </li>
          ))}
        </ol>
      )}
    </section>
  );
}

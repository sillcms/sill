import { keepPreviousData, useInfiniteQuery, useQueries, useQuery } from '@tanstack/react-query';
import { ArrowDown, ArrowUp, X } from 'lucide-react';
import { useEffect, useRef, useState } from 'react';
import { sessionQuery } from '../api';
import { can } from '../capabilities';
import { type ContentField, contentModelQuery, contentType } from '../content-model';
import { entryPagesQuery, linkedEntryQuery } from '../entries';
import { linkedTitle } from '../entry-field-text';
import { isRefused } from '../refused';
import { STAGES } from '../entry-list';
import { IconButton } from '../ui/Button';
import { Combobox } from '../ui/Combobox';
import { isList } from './custom-fields';

// Matches asked of the server at a time.
const CHOICES = 25;

// The entries a reference field links to, in their stored order, over a search
// for more of its type. A field that takes one entry holds one row, and a new
// choice replaces it. A link to a deleted entry stays until it is removed.
export function ReferenceField({
  field,
  id,
  ids,
  onChange,
  disabled,
}: {
  field: ContentField;
  // The id of the element that takes focus when the field is refused.
  id: string;
  ids: string[];
  onChange: (ids: string[]) => void;
  disabled: boolean;
}) {
  const many = isList(field);
  const { data: session } = useQuery(sessionQuery);
  const mayRead = can(session, 'entries:read');
  const locked = disabled || !mayRead;
  const { data: model } = useQuery(contentModelQuery);
  const target = contentType(model, field.target_type);
  const singular = target?.singular ?? 'entry';
  const plural = target?.plural ?? 'entries';
  const box = useRef<HTMLDivElement>(null);
  const [said, setSaid] = useState('');
  const [typed, setTyped] = useState('');
  const [q, setQ] = useState('');
  const term = typed.trim();
  useEffect(() => {
    const timer = setTimeout(() => setQ(term), 200);
    return () => clearTimeout(timer);
  }, [term]);

  const choices = useInfiniteQuery({
    ...entryPagesQuery({ perPage: CHOICES, type: field.target_type, q: q || undefined, inTrash: false }),
    enabled: !locked,
    placeholderData: keepPreviousData,
  });
  // A query that fails or is switched off keeps what it read before, which this
  // person may no longer see.
  const found = !mayRead || isRefused(choices.error) ? [] : (choices.data?.pages.flatMap((page) => page.data) ?? []);
  const waiting = choices.isPending || choices.isPlaceholderData || q !== term;
  // Matches of an earlier search are only good for the title of an entry just picked.
  const offered = waiting ? [] : found;
  const linked = useQueries({
    queries: ids.map((one) => ({ ...linkedEntryQuery(one), enabled: mayRead, placeholderData: () => found.find((entry) => entry.id === one) })),
  });
  const rows = ids.map((one, i) => {
    const { data, error } = linked[i] ?? {};
    const hidden = !mayRead || isRefused(error);
    const entry = hidden ? undefined : data;
    const missing = entry === null;
    const title = entry ? linkedTitle(entry) : hidden ? "Entry you can't open" : missing ? 'Missing' : error ? 'Could not load this entry' : 'Loading…';
    return { id: one, entry, title, missing };
  });

  const pick = (next: string[]) => {
    const added = next.filter((one) => !ids.includes(one));
    // The search reports only what it offers, so a link outside it stays.
    const kept = ids.filter((one) => next.includes(one) || !offered.some((entry) => entry.id === one));
    onChange(many || added.length === 0 ? [...kept, ...added] : added.slice(-1));
  };
  const move = (from: number, to: number) => {
    const row = rows[from];
    if (!row || to < 0 || to >= ids.length) return;
    const next = ids.filter((one) => one !== row.id);
    next.splice(to, 0, row.id);
    onChange(next);
    setSaid(`${row.title}, ${to + 1} of ${ids.length}`);
  };
  const remove = (one: string, title: string) => {
    onChange(ids.filter((other) => other !== one));
    setSaid(`${title} removed`);
    box.current?.querySelector('input')?.focus();
  };

  return (
    <div id={id} ref={box} className="ed-cf-stack">
      {rows.length > 0 && (
        <ol className="ed-ref-list" aria-label={`${field.label}, chosen`}>
          {rows.map(({ id: one, entry, title, missing }, i) => (
            <li key={one} className="ed-ref" data-missing={missing || undefined}>
              <span className="ed-ref-about">
                <span className="ed-ref-title" dir="auto" lang={entry?.lang}>
                  {title}
                </span>
                {entry?.status && (
                  <span className="ed-ref-facts">
                    <span className={`ui-stage ui-stage-${STAGES[entry.status].tone}`}>{STAGES[entry.status].label}</span>
                    <span className="ed-muted">{entry.lang?.toUpperCase()}</span>
                  </span>
                )}
              </span>
              {!locked && (
                <span className="ed-ref-acts">
                  {many && ids.length > 1 && (
                    <>
                      <IconButton label={`Move ${title} up`} aria-disabled={i === 0} onClick={() => move(i, i - 1)}>
                        <ArrowUp size={14} aria-hidden />
                      </IconButton>
                      <IconButton label={`Move ${title} down`} aria-disabled={i === ids.length - 1} onClick={() => move(i, i + 1)}>
                        <ArrowDown size={14} aria-hidden />
                      </IconButton>
                    </>
                  )}
                  <IconButton label={`Remove ${title}`} onClick={() => remove(one, title)}>
                    <X size={14} aria-hidden />
                  </IconButton>
                </span>
              )}
            </li>
          ))}
        </ol>
      )}
      {locked ? (
        rows.length === 0 && <span className="ed-cf-box ed-muted">None</span>
      ) : (
        <>
          {rows.some((row) => row.missing) && (
            <p className="ui-help">Something linked here was deleted. Remove the missing link so your changes can be saved.</p>
          )}
          <Combobox
            label={field.label}
            hideLabel
            hideChips
            items={offered.map((entry) => ({
              value: entry.id,
              label: linkedTitle(entry),
              meta: `${STAGES[entry.status].label} · ${entry.lang.toUpperCase()}`,
            }))}
            value={ids}
            onValueChange={pick}
            onSearch={setTyped}
            closeOnPick={!many}
            placeholder={many || rows.length === 0 ? `Search ${plural}` : `Choose another ${singular}`}
            emptyText={
              waiting ? 'Searching…' : choices.isError ? `Could not load ${plural}.` : term ? 'No matches.' : `No ${plural} yet.`
            }
            more={
              waiting || !choices.hasNextPage
                ? undefined
                : {
                    label: choices.isFetchingNextPage ? 'Loading…' : choices.isFetchNextPageError ? 'Could not load more. Try again' : 'Load more',
                    meta: `${choices.data?.pages.at(-1)?.remaining ?? 0} left`,
                    onPick: () => {
                      if (!choices.isFetchingNextPage) void choices.fetchNextPage();
                    },
                  }
            }
          />
          <p className="visually-hidden" role="status">
            {said}
          </p>
        </>
      )}
    </div>
  );
}

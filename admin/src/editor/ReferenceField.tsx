import { keepPreviousData, useInfiniteQuery, useQueries, useQuery } from '@tanstack/react-query';
import { ArrowDown, ArrowUp, X } from 'lucide-react';
import { useEffect, useRef, useState } from 'react';
import { ApiError } from '../api';
import { type ContentField, contentModelQuery, contentType } from '../content-model';
import { type Entry, entryPagesQuery, entryQuery } from '../entries';
import { STAGES } from '../entry-list';
import { IconButton } from '../ui/Button';
import { Combobox } from '../ui/Combobox';
import { isList } from './custom-fields';

// Matches asked of the server at a time.
const CHOICES = 25;

const titleOf = (entry: Entry) => entry.title || 'Untitled';

// No entry has this id: it was deleted, or the text stored here is not an id at all.
const isGone = (error: unknown) => error instanceof ApiError && (error.status === 404 || error.status === 400);

const isRefused = (error: unknown) => error instanceof ApiError && error.status === 403;

function unread(error: unknown): string {
  if (isGone(error)) return 'Missing';
  return isRefused(error) ? "Entry you can't open" : 'Could not load this entry';
}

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
    enabled: !disabled,
    placeholderData: keepPreviousData,
  });
  // An entry created between two pages moves another one onto both.
  const found = [...new Map(choices.data?.pages.flatMap((page) => page.data).map((entry) => [entry.id, entry])).values()];
  const waiting = choices.isPending || choices.isPlaceholderData || q !== term;
  // Matches of an earlier search are only good for the title of an entry just picked.
  const offered = waiting ? [] : found;
  const linked = useQueries({
    queries: ids.map((one) => ({ ...entryQuery(one), placeholderData: () => found.find((entry) => entry.id === one) })),
  });
  const rows = ids.map((one, i) => {
    const { data, error } = linked[i] ?? {};
    const missing = isGone(error);
    // A query that fails keeps the entry it read before, which this person may no longer open.
    const entry = missing || isRefused(error) ? undefined : data;
    return { id: one, entry, title: entry ? titleOf(entry) : error ? unread(error) : 'Loading…', missing };
  });

  // A match that is gone since the first page moves the later ones up, past the
  // place where the next page starts. The total tells, and then all are read again.
  const loadMore = async () => {
    const { data, refetch } = await choices.fetchNextPage();
    if (new Set(data?.pages.map((page) => page.total)).size > 1) await refetch();
  };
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
                {entry && (
                  <span className="ed-ref-facts">
                    <span className={`ui-stage ui-stage-${STAGES[entry.status].tone}`}>{STAGES[entry.status].label}</span>
                    <span className="ed-muted">{entry.lang.toUpperCase()}</span>
                  </span>
                )}
              </span>
              {!disabled && (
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
      {disabled ? (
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
              label: titleOf(entry),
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
                    meta: `${(choices.data?.pages.at(-1)?.total ?? 0) - offered.length} left`,
                    onPick: () => {
                      if (!choices.isFetchingNextPage) void loadMore();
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

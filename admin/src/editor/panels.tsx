import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Link, useMatch, useNavigate } from '@tanstack/react-router';
import { useState } from 'react';
import { useFormContext } from 'react-hook-form';
import { ApiError } from '../api';
import {
  createEntry,
  type Entry,
  entryKeys,
  type EntryStatus,
  restoreRevision,
  revisionQuery,
  revisionsQuery,
  setStatus,
  settingsQuery,
  translationsQuery,
} from '../entries';
import { languageList, languagesQuery } from '../languages';
import type { PTObject } from '../pt/convert';
import { bodyLines, diffLines } from '../pt/diff';
import { entryTranslationsQuery, STATUS_LABELS } from '../translations';
import type { EntryFormValues } from './form';

const errorText = (err: unknown) => (err instanceof ApiError ? err.message : err ? 'Could not reach the server.' : '');

// The site has no time zone setting yet, so schedules use the browser's.
const timeZone = Intl.DateTimeFormat().resolvedOptions().timeZone;

// A datetime-local value ("2026-12-08T09:30") for a moment, in local time.
function localInput(date: Date): string {
  const pad = (n: number) => String(n).padStart(2, '0');
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())}T${pad(date.getHours())}:${pad(date.getMinutes())}`;
}

export function PublishingPanel({ entry, onWritten }: { entry: Entry; onWritten: (entry: Entry) => void }) {
  const [status, setStatusValue] = useState<EntryStatus>(entry.status);
  const [when, setWhen] = useState(entry.publish_at ? localInput(new Date(entry.publish_at)) : '');
  const [problem, setProblem] = useState('');
  const change = useMutation({
    mutationFn: () => setStatus(entry.id, status, status === 'scheduled' ? new Date(when).toISOString() : undefined),
    meta: { errorToast: false },
    onSuccess: (saved) => {
      setProblem('');
      onWritten(saved);
    },
  });

  return (
    <section className="panel" aria-labelledby="publishing-title">
      <h2 id="publishing-title">Publishing</h2>
      <p>
        Now: <strong>{entry.status}</strong>
        {entry.status === 'scheduled' && entry.publish_at && <> for {new Date(entry.publish_at).toLocaleString()}</>}
      </p>
      <form
        onSubmit={(e) => {
          e.preventDefault();
          if (status === 'scheduled' && (!when || new Date(when).getTime() <= Date.now())) {
            setProblem('Pick a time in the future.');
            return;
          }
          change.mutate();
        }}
        noValidate
      >
        <label htmlFor="status">Status</label>
        <select id="status" value={status} onChange={(e) => setStatusValue(e.target.value as EntryStatus)}>
          <option value="draft">Draft</option>
          <option value="published">Published</option>
          <option value="scheduled">Scheduled</option>
          <option value="private">Private</option>
          <option value="trash">Trash</option>
        </select>
        {status === 'scheduled' && (
          <>
            <label htmlFor="publish-at">Publish at</label>
            <input
              id="publish-at"
              type="datetime-local"
              value={when}
              min={localInput(new Date())}
              onChange={(e) => setWhen(e.target.value)}
              aria-describedby="publish-at-zone"
            />
            <p id="publish-at-zone" className="hint">
              Time zone: {timeZone} (this browser; the site has no time zone setting yet).
            </p>
          </>
        )}
        <p role="alert" className="form-error">
          {problem || errorText(change.error)}
        </p>
        <button type="submit" disabled={change.isPending}>
          {change.isPending ? 'Applying…' : 'Apply status'}
        </button>
      </form>
    </section>
  );
}

const SEO_LIMITS = { title: 60, description: 160 } as const;

export function SeoPanel({ entry, defaultTitle }: { entry: Entry; defaultTitle: string }) {
  const {
    register,
    watch,
    formState: { errors },
  } = useFormContext<EntryFormValues>();
  const settings = useQuery(settingsQuery);
  const tagline = settings.data?.languages[entry.lang]?.tagline ?? '';
  const title = watch('seo.title');
  const description = watch('seo.description');
  const counter = (value: string, limit: number, id: string) => (
    <span id={id} className={value.length > limit ? 'counter over' : 'counter'}>
      {value.length} / {limit}
    </span>
  );
  const urlField = (name: 'canonical' | 'og_image', label: string, help: string) => (
    <>
      <label htmlFor={`seo-${name}`}>{label}</label>
      <input
        id={`seo-${name}`}
        {...register(`seo.${name}`)}
        aria-invalid={errors.seo?.[name] ? true : undefined}
        aria-describedby={`seo-${name}-help${errors.seo?.[name] ? ` seo-${name}-error` : ''}`}
      />
      <p id={`seo-${name}-help`} className="hint">
        {help}
      </p>
      {errors.seo?.[name] && (
        <p id={`seo-${name}-error`} className="form-error">
          {errors.seo[name].message}
        </p>
      )}
    </>
  );

  return (
    <section className="panel" aria-labelledby="seo-title">
      <h2 id="seo-title">SEO</h2>
      <label htmlFor="seo-title-input">Title</label>
      <input id="seo-title-input" placeholder={defaultTitle} {...register('seo.title')} aria-describedby="seo-title-count" />
      {counter(title || '', SEO_LIMITS.title, 'seo-title-count')}
      <label htmlFor="seo-description">Description</label>
      <textarea
        id="seo-description"
        rows={3}
        placeholder={tagline}
        {...register('seo.description')}
        aria-describedby="seo-description-count"
      />
      {counter(description || '', SEO_LIMITS.description, 'seo-description-count')}
      {urlField('canonical', 'Canonical URL', 'Empty uses the page address.')}
      <label htmlFor="seo-robots">Robots</label>
      <input id="seo-robots" placeholder="index, follow" {...register('seo.robots')} />
      {urlField('og_image', 'Social image', 'A site path or an absolute http(s) address.')}
      <p className="hint">Empty fields use the site defaults shown as placeholders.</p>
    </section>
  );
}

export function LanguagePanel({ entry }: { entry: Entry }) {
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const group = useQuery(translationsQuery(entry.translation_group));
  const siteLanguages = useQuery(languagesQuery);
  const members = group.data ?? [];
  const languages = languageList(siteLanguages.data, members.map((m) => m.lang).concat(entry.lang));
  const missing = languages.filter((l) => !members.some((m) => m.lang === l) && l !== entry.lang).sort();
  const statuses = useQuery(entryTranslationsQuery(entry.id));
  const sourceLang = statuses.data?.[0]?.lang;
  const isTranslation = sourceLang !== undefined && sourceLang !== entry.lang;

  const translate = useMutation({
    mutationFn: (lang: string) =>
      createEntry({
        type: entry.type,
        lang,
        slug: entry.slug,
        title: entry.title,
        body: entry.body,
        seo: entry.seo,
        translation_group: entry.translation_group,
      }),
    onSuccess: (created) => {
      void queryClient.invalidateQueries({ queryKey: entryKeys.group(entry.translation_group) });
      void queryClient.invalidateQueries({ queryKey: entryKeys.lists() });
      void navigate({ to: '/entries/$id', params: { id: created.id } });
    },
  });

  return (
    <section className="panel" aria-labelledby="language-title">
      <h2 id="language-title">Language</h2>
      <p>
        This entry: <strong>{entry.lang}</strong>
      </p>
      {isTranslation && <TranslationStatusField entry={entry} />}
      <h3>Translations</h3>
      {group.isPending ? (
        <p>Loading…</p>
      ) : (
        <ul>
          {members
            .filter((m) => m.id !== entry.id)
            .map((m) => (
              <li key={m.id}>
                <Link to="/entries/$id" params={{ id: m.id }}>
                  {m.lang}: {m.title}
                </Link>{' '}
                <span className="hint">({m.status})</span>
              </li>
            ))}
          {members.filter((m) => m.id !== entry.id).length === 0 && <li>None yet.</li>}
        </ul>
      )}
      {missing.length > 0 && (
        <>
          <h3>Translate</h3>
          <p className="hint">Starts a draft copy in the other language, linked to this one.</p>
          {missing.map((lang) => (
            <button key={lang} type="button" disabled={translate.isPending} onClick={() => translate.mutate(lang)}>
              Create {lang} translation
            </button>
          ))}
        </>
      )}
    </section>
  );
}

export function RevisionsPanel({
  entry,
  current,
  dirty,
  onRestored,
}: {
  entry: Entry;
  current: { title: string; body: PTObject[] };
  dirty: boolean;
  onRestored: (entry: Entry) => void;
}) {
  const list = useQuery(revisionsQuery(entry.id));
  const [selected, setSelected] = useState<string | null>(null);
  const revision = useQuery({ ...revisionQuery(entry.id, selected ?? ''), enabled: selected !== null });
  const restore = useMutation({
    mutationFn: (rev: string) => restoreRevision(entry.id, rev),
    onSuccess: (saved) => {
      setSelected(null);
      onRestored(saved);
    },
  });

  const diff =
    revision.data && selected
      ? diffLines(
          [`Title: ${revision.data.title}`, ...bodyLines((revision.data.body ?? []) as PTObject[])],
          [`Title: ${current.title}`, ...bodyLines(current.body)],
        )
      : [];

  return (
    <section className="panel" aria-labelledby="revisions-title">
      <h2 id="revisions-title">Revisions</h2>
      {list.isPending ? (
        <p>Loading…</p>
      ) : list.isError ? (
        <p role="alert">Could not load revisions.</p>
      ) : list.data.length === 0 ? (
        <p>No revisions yet. Saving with Ctrl+S (⌘S) makes one.</p>
      ) : (
        <ol className="timeline">
          {list.data.map((r) => (
            <li key={r.id}>
              <button
                type="button"
                className="link-button"
                aria-pressed={selected === r.id}
                onClick={() => setSelected(selected === r.id ? null : r.id)}
              >
                {new Date(r.created_at).toLocaleString()}
              </button>{' '}
              <span className="hint">
                {r.status} · {r.title}
              </span>
            </li>
          ))}
        </ol>
      )}
      {selected && (
        <div className="revision-diff">
          <h3>Changes since this revision</h3>
          {revision.isPending ? (
            <p>Loading…</p>
          ) : revision.isError ? (
            <p role="alert">Could not load the revision.</p>
          ) : (
            <>
              <ul className="diff" aria-label="Differences, removed lines first">
                {diff.map((line, i) => (
                  <li key={i} className={`diff-${line.op}`}>
                    <span className="visually-hidden">{line.op === 'add' ? 'Added: ' : line.op === 'del' ? 'Removed: ' : ''}</span>
                    <span aria-hidden="true">{line.op === 'add' ? '+ ' : line.op === 'del' ? '− ' : '  '}</span>
                    {line.text || ' '}
                  </li>
                ))}
              </ul>
              <button
                type="button"
                disabled={restore.isPending}
                onClick={() => {
                  if (dirty && !window.confirm('Restoring replaces your unsaved changes. Restore anyway?')) return;
                  restore.mutate(selected);
                }}
              >
                Restore this revision
              </button>
            </>
          )}
        </div>
      )}
    </section>
  );
}

function TranslationStatusField({ entry }: { entry: Entry }) {
  const { register } = useFormContext<EntryFormValues>();
  const current = entry.translation_status ?? 'in_progress';
  const sideBySide = useMatch({ from: '/_app/translations/$id', shouldThrow: false });
  return (
    <>
      <label htmlFor="translation-status">Translation status</label>
      <select id="translation-status" {...register('translation_status')} aria-describedby="translation-status-help">
        <option value="">{STATUS_LABELS[current]} (unchanged)</option>
        <option value="in_progress">{STATUS_LABELS.in_progress}</option>
        <option value="needs_review">{STATUS_LABELS.needs_review}</option>
        <option value="done">{STATUS_LABELS.done}</option>
      </select>
      <p id="translation-status-help" className="hint">
        {entry.source_changed
          ? 'The source changed since this translation was marked done. Pick Done again once it is up to date.'
          : 'Saved with the entry.'}
      </p>
      {!sideBySide && (
        <p>
          <Link to="/translations/$id" params={{ id: entry.id }}>
            Edit side by side with the source
          </Link>
        </p>
      )}
    </>
  );
}

import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Image as ImageIcon } from 'lucide-react';
import { Link, useMatch, useNavigate } from '@tanstack/react-router';
import { useState } from 'react';
import { useController, useFormContext } from 'react-hook-form';
import { sessionQuery } from '../api';
import { can } from '../capabilities';
import {
  type Entry,
  entryKeys,
  restoreRevision,
  revisionQuery,
  revisionsQuery,
  translationsQuery,
} from '../entries';
import { formatDateTime } from '../format';
import { languageList, languagesQuery } from '../languages';
import { settingsQuery } from '../settings';
import { invalidateEntryWrites, siteQuery } from '../nav';
import type { PTObject } from '../pt/convert';
import { bodyLines, diffLines } from '../pt/diff';
import { createTranslation, entryTranslationsQuery, STATUS_LABELS } from '../translations';
import { Button } from '../ui/Button';
import { Switch } from '../ui/Choice';
import { Select } from '../ui/Select';
import type { EntryFormValues } from './form';
import { MediaPicker } from './MediaPicker';
import { hiddenFromSearch, searchPath, seoCount, withNoindex } from './view';


const SEO_LIMITS = { title: 60, description: 160 } as const;

// The SEO tab: search title and description with counters, the search result
// they make, the share image and a switch for noindex. Canonical and a typed
// share image address sit under "More search settings".
export function SeoPanel({ entry, defaultTitle }: { entry: Entry; defaultTitle: string }) {
  const {
    register,
    watch,
    setValue,
    formState: { errors },
  } = useFormContext<EntryFormValues>();
  const session = useQuery(sessionQuery);
  const settings = useQuery({
    ...settingsQuery,
    enabled: session.data ? can(session.data.role, 'settings:manage') : false,
  });
  const site = useQuery(siteQuery);
  const [picking, setPicking] = useState(false);
  const tagline = settings.data?.languages[entry.lang]?.tagline ?? '';
  const [title, description, robots, ogImage, slug] = watch(['seo.title', 'seo.description', 'seo.robots', 'seo.og_image', 'slug']);
  const titleCount = seoCount(title.length, SEO_LIMITS.title, 'title');
  const descriptionCount = seoCount(description.length, SEO_LIMITS.description, 'description');
  const urlField = (name: 'canonical' | 'og_image', label: string, help: string) => (
    <div className="ui-field">
      <label className="ui-label" htmlFor={`seo-${name}`}>
        {label}
      </label>
      <input
        id={`seo-${name}`}
        className="ui-inp"
        {...register(`seo.${name}`)}
        aria-invalid={errors.seo?.[name] ? true : undefined}
        aria-describedby={`seo-${name}-help${errors.seo?.[name] ? ` seo-${name}-error` : ''}`}
      />
      <span id={`seo-${name}-help`} className="ui-help">
        {help}
      </span>
      {errors.seo?.[name] && (
        <span id={`seo-${name}-error`} className="ed-error">
          {errors.seo[name].message}
        </span>
      )}
    </div>
  );

  return (
    <div className="ed-tab">
      <div className="ui-field">
        <label className="ui-label" htmlFor="seo-title-input">
          Search title
        </label>
        <input
          id="seo-title-input"
          className="ui-inp"
          placeholder={defaultTitle}
          {...register('seo.title')}
          aria-describedby="seo-title-count"
        />
        <span id="seo-title-count" className="ui-help ed-count" data-tone={titleCount.tone}>
          {titleCount.text}
        </span>
      </div>
      <div className="ui-field">
        <label className="ui-label" htmlFor="seo-description">
          Description
        </label>
        <textarea
          id="seo-description"
          className="ui-inp ed-ta"
          rows={3}
          placeholder={tagline}
          {...register('seo.description')}
          aria-describedby="seo-description-count"
        />
        <span id="seo-description-count" className="ui-help ed-count" data-tone={descriptionCount.tone}>
          {descriptionCount.text}
        </span>
      </div>
      <div className="ed-col">
        <div className="ui-label" id="search-preview-label">
          Search preview
        </div>
        <div className="ed-serp" aria-labelledby="search-preview-label" role="group">
          <span className="ed-serp-path">{searchPath(site.data?.site_url, slug)}</span>
          <span className="ed-serp-title">{title || defaultTitle || 'Untitled'}</span>
          <span className="ed-serp-desc">{description || tagline}</span>
        </div>
      </div>
      <div className="ed-col ed-col-tight">
        <div className="ui-label">Share image</div>
        {ogImage ? (
          <div className="ed-share">
            <img src={ogImage} alt="" />
            <div className="ed-row">
              <Button size="sm" onClick={() => setPicking(true)}>
                Change
              </Button>
              <Button size="sm" variant="ghost" onClick={() => setValue('seo.og_image', '', { shouldDirty: true })}>
                Remove
              </Button>
            </div>
          </div>
        ) : (
          <button type="button" className="ed-drop" onClick={() => setPicking(true)}>
            <ImageIcon size={16} aria-hidden />
            Choose from media
          </button>
        )}
      </div>
      <Switch
        checked={hiddenFromSearch(robots)}
        onCheckedChange={(hide) => setValue('seo.robots', withNoindex(robots, hide), { shouldDirty: true })}
      >
        Hide from search engines
      </Switch>
      <details className="ed-more">
        <summary>More search settings</summary>
        <div className="ed-tab-inner">
          {urlField('canonical', 'Canonical URL', 'Empty uses the page address.')}
          {urlField('og_image', 'Share image address', 'A site path or an absolute http(s) address.')}
          <div className="ui-field">
            <label className="ui-label" htmlFor="seo-robots">
              Robots
            </label>
            <input id="seo-robots" className="ui-inp" placeholder="index, follow" {...register('seo.robots')} />
          </div>
        </div>
      </details>
      <MediaPicker open={picking} onOpenChange={setPicking} title="Share image" onPick={(m) => setValue('seo.og_image', m.url, { shouldDirty: true })} />
    </div>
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
    mutationFn: (lang: string) => createTranslation(entry, lang),
    onSuccess: (created) => {
      void queryClient.invalidateQueries({ queryKey: entryKeys.group(entry.translation_group) });
      invalidateEntryWrites(queryClient);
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
  const queryClient = useQueryClient();
  const list = useQuery(revisionsQuery(entry.id));
  const [selected, setSelected] = useState<string | null>(null);
  const revision = useQuery({ ...revisionQuery(entry.id, selected ?? ''), enabled: selected !== null });
  const restore = useMutation({
    mutationFn: (rev: string) => restoreRevision(entry.id, rev),
    onSuccess: (saved) => {
      setSelected(null);
      void queryClient.invalidateQueries({ queryKey: entryKeys.lists() });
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
        <ol className="timeline ed-revs">
          {list.data.map((r) => (
            <li key={r.id}>
              <button
                type="button"
                className="ed-rev"
                aria-pressed={selected === r.id}
                onClick={() => setSelected(selected === r.id ? null : r.id)}
              >
                <span className="ed-rev-t">{formatDateTime(r.created_at)}</span>
                <span className="ed-rev-s">
                  {r.status} · {r.title}
                </span>
              </button>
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
  const { field } = useController<EntryFormValues, 'translation_status'>({ name: 'translation_status' });
  const current = entry.translation_status ?? 'in_progress';
  const sideBySide = useMatch({ from: '/_app/translations/$id', shouldThrow: false });
  return (
    <>
      <Select
        label="Translation status"
        value={field.value}
        onValueChange={field.onChange}
        options={[
          { value: '', label: `${STATUS_LABELS[current]} (unchanged)` },
          { value: 'in_progress', label: STATUS_LABELS.in_progress },
          { value: 'needs_review', label: STATUS_LABELS.needs_review },
          { value: 'done', label: STATUS_LABELS.done },
        ]}
        description={
          entry.source_changed
            ? 'The source changed since this translation was marked done. Pick Done again once it is up to date.'
            : 'Saved with the entry.'
        }
      />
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

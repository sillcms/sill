import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { CircleCheck, Image as ImageIcon, TriangleAlert } from 'lucide-react';
import { Link, useMatch, useNavigate } from '@tanstack/react-router';
import { useMemo, useRef, useState } from 'react';
import { useController, useFormContext } from 'react-hook-form';
import { policySwitches } from '../ai-crawlers';
import { sessionQuery, whileOwnedBy } from '../api';
import { can } from '../capabilities';
import { contentModelQuery, contentType } from '../content-model';
import {
  type Entry,
  entryKeys,
  restoreRevision,
  revisionQuery,
  revisionsQuery,
} from '../entries';
import { formatDateTime } from '../format';
import { pageOwner } from '../session-expiry';
import { settingsQuery } from '../settings';
import { invalidateEntryWrites, siteQuery } from '../nav';
import type { PTObject } from '../pt/convert';
import { bodyLines, diffLines } from '../pt/diff';
import { createTranslation, entryTranslationsQuery, STATUS_LABELS, translationKeys } from '../translations';
import { Button } from '../ui/Button';
import { Switch } from '../ui/Choice';
import { Select } from '../ui/Select';
import { Dialog } from '../ui/Overlay';
import { SearchPreview } from '../search-preview';
import type { AIChoice, EntryFormValues } from './form';
import { useEntryText } from './entry-text';
import { MediaPicker } from './MediaPicker';
import { charCount, countMissingAlt, currentCover, typeIsNoindex, SEO_LIMITS, type SeoField, seoProblems, seoSummary } from './seo-checks';
import { followSiteLabel, hiddenFromSearch, searchPath, seoCount, withNoindex } from './view';

// The SEO tab: search title and description with counters, the search result
// they make, the share image, a switch for noindex and the page's AI usage.
// Canonical and a typed
// share image address sit under "More search settings".
function aiChoice(value: string): AIChoice {
  return value === 'allow' || value === 'block' ? value : 'follow';
}

export function SeoPanel({
  entry,
  readOnly,
  defaultTitle,
  pickedCover,
}: {
  entry: Entry;
  readOnly: boolean;
  defaultTitle: string;
  // The cover picked since the entry loaded, with the alt text of its media item.
  pickedCover?: { id: string; alt: string } | null;
}) {
  const {
    register,
    watch,
    setValue,
    formState: { errors },
  } = useFormContext<EntryFormValues>();
  const session = useQuery(sessionQuery);
  const settings = useQuery({
    ...settingsQuery,
    enabled: session.data ? can(session.data, 'settings:manage') : false,
  });
  const site = useQuery(siteQuery);
  const { data: model } = useQuery(contentModelQuery);
  const noun = contentType(model, entry.type)?.singular ?? 'entry';
  const [picking, setPicking] = useState(false);
  const text = useEntryText();
  const tagline = settings.data?.languages[entry.lang]?.tagline ?? '';
  const [title, description, robots, ogImage, slug, excerpt, body, coverId, aiUsage] = watch([
    'seo.title',
    'seo.description',
    'seo.robots',
    'seo.og_image',
    'slug',
    'excerpt',
    'body',
    'cover_media_id',
    'seo.ai_usage',
  ]);
  const tab = useRef<HTMLDivElement>(null);
  const cover = currentCover(coverId, pickedCover, entry.cover);
  const bodyMissingAlt = useMemo(() => countMissingAlt(body), [body]);
  const problems = seoProblems({
    seoTitle: title,
    description,
    excerpt,
    ogImage,
    robots,
    bodyMissingAlt,
    hasCover: coverId !== null,
    cover,
    siteShareImage: settings.data ? Boolean(settings.data.default_share_image_id) : undefined,
    typeNoindex: settings.data ? typeIsNoindex(settings.data.seo_templates, entry.type) : undefined,
  });
  const focusField = (field: SeoField) => {
    const el = tab.current?.querySelector<HTMLElement>(field === 'seo-hide' ? '[role="switch"]' : `#${field}`);
    el?.focus();
  };
  const titleCount = seoCount(charCount(title), SEO_LIMITS.title, 'title');
  const descriptionCount = seoCount(charCount(description), SEO_LIMITS.description, 'description');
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
    <div className="ed-tab" ref={tab}>
      <section className="ed-seo-checks" data-tone={problems.length ? 'warn' : 'ok'} aria-labelledby="seo-checks-title">
        <h2 id="seo-checks-title" className="ed-seo-checks-title">
          {problems.length ? <TriangleAlert size={16} aria-hidden /> : <CircleCheck size={16} aria-hidden />}
          {seoSummary(problems.length)}
        </h2>
        {problems.length > 0 && (
          <ul className="ed-seo-checks-list" role="list">
            {problems.map((p) => {
              const field = p.field;
              const text = (
                <>
                  <span className="ed-seo-check-msg">{p.message}</span>
                  <span className="ed-seo-check-hint">{p.hint}</span>
                </>
              );
              return (
                <li key={p.id}>
                  {field ? (
                    <button type="button" className="ed-seo-check" onClick={() => focusField(field)}>
                      {text}
                    </button>
                  ) : (
                    <div className="ed-seo-check">{text}</div>
                  )}
                </li>
              );
            })}
          </ul>
        )}
      </section>
      <div className="ui-field">
        <label className="ui-label" htmlFor="seo-title-input">
          Search title
        </label>
        <input
          id="seo-title-input"
          {...text}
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
          {...text}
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
        <SearchPreview
          labelledBy="search-preview-label"
          path={searchPath(site.data?.site_url, slug)}
          title={title || defaultTitle || 'Untitled'}
          description={description || tagline}
        />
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
          <button type="button" id="seo-share-image" className="ed-drop" onClick={() => setPicking(true)}>
            <ImageIcon size={16} aria-hidden />
            Choose from media
          </button>
        )}
      </div>
      {/* Not a form control, so the fieldset around the tab does not reach it. */}
      <Switch
        disabled={readOnly}
        checked={hiddenFromSearch(robots)}
        onCheckedChange={(hide) => setValue('seo.robots', withNoindex(robots, hide), { shouldDirty: true })}
      >
        Hide from search engines
      </Switch>
      <fieldset className="ed-ai-usage" aria-describedby="seo-ai-usage-help">
        <legend className="ui-label">AI usage for this {noun}</legend>
        <span id="seo-ai-usage-help" className="ui-help">Sets this {noun} and its Markdown copy only. Settings → Agents sets the rest of the site.</span>
        {policySwitches.map(({ key: use, label }) => (
          <Select
            key={use}
            label={label}
            value={aiUsage[use]}
            onValueChange={(next) => setValue(`seo.ai_usage.${use}`, aiChoice(next), { shouldDirty: true })}
            options={[
              { value: 'follow', label: followSiteLabel(use, settings.data) },
              { value: 'allow', label: 'Allow' },
              { value: 'block', label: "Don't allow" },
            ]}
          />
        ))}
      </fieldset>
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

export function LanguagePanel({ entry, readOnly, onBeforeTranslate, onMarkUpToDate, markingUpToDate }: {
  entry: Entry;
  readOnly: boolean;
  onBeforeTranslate: () => Promise<unknown>;
  onMarkUpToDate: () => void;
  markingUpToDate: boolean;
}) {
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const group = useQuery(entryTranslationsQuery(entry.id));
  const { data: session } = useQuery(sessionQuery);
  const members = (group.data ?? []).filter((member) => member.entry_exists && member.entry_id !== entry.id);
  const missing = (group.data ?? []).filter((member) => !member.entry_exists);
  const source = group.data?.[0];
  const isTranslation = source !== undefined && source.lang !== entry.lang;

  const translate = useMutation({
    mutationFn: async (lang: string) => {
      const owner = pageOwner.get();
      await onBeforeTranslate().finally(() => whileOwnedBy(owner));
      return createTranslation(queryClient, entry.id, lang);
    },
    onSuccess: (created) => {
      void queryClient.invalidateQueries({ queryKey: entryKeys.group(entry.translation_group) });
      void queryClient.invalidateQueries({ queryKey: translationKeys.all });
      invalidateEntryWrites(queryClient);
      void navigate({ to: '/entries/$id', params: { id: created.id } });
    },
  });

  return (
    <section className="panel" aria-labelledby="language-title">
      <h2 id="language-title">Language</h2>
      <p>This entry: <strong>{entry.lang.toUpperCase()}</strong></p>
      {isTranslation && (
        <fieldset className="ed-lock" disabled={readOnly}>
          <TranslationStatusField entry={entry} />
        </fieldset>
      )}
      {isTranslation && source.entry_id && entry.source_changed && !readOnly && <Button
        busy={markingUpToDate || translate.isPending} onClick={onMarkUpToDate}>
        {markingUpToDate ? 'Updating…' : 'Mark as up to date'}
      </Button>}
      <h3>Translations</h3>
      {group.isPending ? <p>Loading…</p> : group.isError ? (
        <div role="alert"><p>Could not load translations.</p><Button size="sm" onClick={() => void group.refetch()}>Try again</Button></div>
      ) : (
        <ul>
          {members.map((member) => (
            <li key={member.lang}>
              {member.entry_id ? <Link to="/entries/$id" params={{ id: member.entry_id }}>
                {member.name || member.lang.toUpperCase()}: <bdi>{member.title}</bdi>
              </Link> : <span>{member.name || member.lang.toUpperCase()}: Restricted</span>}
              {' '}<span className="hint">({member.source_changed ? 'Source changed' : member.lang === source?.lang ? 'Source' : STATUS_LABELS[member.translation_status ?? 'not_started']})</span>
            </li>
          ))}
          {members.length === 0 && <li>None yet.</li>}
        </ul>
      )}
      {missing.length > 0 && can(session, 'entries:create') && <>
        <h3>Translate</h3>
        <p className="hint">Starts a draft copy of your saved content in the other language, linked to this entry.</p>
        {missing.map((member) => (
          <Button key={member.lang} busy={translate.isPending || markingUpToDate} onClick={() => translate.mutate(member.lang)}>
            Create {member.name || member.lang.toUpperCase()} translation
          </Button>
        ))}
      </>}
      {translate.isError && <p role="alert">Could not create the translation. Check the language and slug, then try again.</p>}
    </section>
  );
}

type RevisionSnapshot = {
  title: string;
  slug?: string;
  body?: unknown;
  excerpt?: string;
  fields?: Record<string, unknown>;
};

const sameJSON = (a: unknown, b: unknown) => JSON.stringify(a) === JSON.stringify(b);

function revisionChanges(before: RevisionSnapshot, after: RevisionSnapshot): string[] {
  const changed: string[] = [];
  if (before.title !== after.title) changed.push('title');
  if (before.body !== undefined && after.body !== undefined && !sameJSON(before.body, after.body)) changed.push('body');
  if (before.excerpt !== undefined && after.excerpt !== undefined && before.excerpt !== after.excerpt) changed.push('excerpt');
  if (before.slug !== undefined && after.slug !== undefined && before.slug !== after.slug) changed.push('address');
  if (before.fields !== undefined && after.fields !== undefined && !sameJSON(before.fields, after.fields)) changed.push('fields');
  return changed;
}

function revisionChangeText(before: RevisionSnapshot, after: RevisionSnapshot): string {
  const changed = revisionChanges(before, after);
  if (changed.length === 0) return '';
  const phrase = changed.reduce((text, part, index) => {
    if (index === 0) return part;
    return index === changed.length - 1 ? `${text} and ${part}` : `${text}, ${part}`;
  }, '');
  return `${phrase.charAt(0).toUpperCase()}${phrase.slice(1)} changed`;
}

export function RevisionsPanel({
  entry,
  readOnly,
  current,
  dirty,
  onRestored,
}: {
  entry: Entry;
  readOnly: boolean;
  current: { title: string; body: PTObject[]; slug?: string; excerpt?: string; fields?: Record<string, unknown> };
  dirty: boolean;
  onRestored: (entry: Entry) => void;
}) {
  const queryClient = useQueryClient();
  const list = useQuery(revisionsQuery(entry.id));
  const [selected, setSelected] = useState<string | null>(null);
  const [restoring, setRestoring] = useState<string | null>(null);
  const revision = useQuery({ ...revisionQuery(entry.id, selected ?? ''), enabled: selected !== null });
  const restore = useMutation({
    mutationFn: (rev: string) => restoreRevision(entry.id, rev),
    onSuccess: (saved) => {
      setRestoring(null);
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
          {list.data.map((r, index) => {
            const newer = index === 0 ? current : list.data[index - 1];
            const change = newer ? revisionChangeText(r, newer) : '';
            return (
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
                  {change && <span className="ed-rev-s">{change}</span>}
                </button>
              </li>
            );
          })}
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
              {!readOnly && (
                <Button
                  busy={restore.isPending}
                  onClick={() => {
                    if (dirty) setRestoring(selected);
                    else restore.mutate(selected);
                  }}
                >
                  Restore this revision
                </Button>
              )}
            </>
          )}
        </div>
      )}
      <Dialog
        open={restoring !== null}
        onOpenChange={(open) => { if (!open && !restore.isPending) setRestoring(null); }}
        size="sm"
        role="alertdialog"
        title="Replace unsaved changes?"
        description="Restoring this revision will replace your unsaved edits. Keep editing to return without changing your work."
        footer={
          <>
            <Button onClick={() => setRestoring(null)} busy={restore.isPending}>Keep editing</Button>
            <Button variant="primary" onClick={() => { if (restoring) restore.mutate(restoring); }} busy={restore.isPending}>
              {restore.isPending ? 'Restoring…' : 'Restore revision'}
            </Button>
          </>
        }
      />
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
            ? 'The source changed. Review its changes before marking this translation as up to date.'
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

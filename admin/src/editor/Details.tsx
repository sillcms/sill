import { useIsMutating, useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Pressable } from '../ui/Button';
import { AlignLeft, Calendar, ChevronDown, Folder, Image as ImageIcon, Link2, MessageSquare, Plus, SlidersHorizontal, Tag, User, X } from 'lucide-react';
import { Fragment, useState } from 'react';
import { useFormContext } from 'react-hook-form';
import { type ContentField, contentModelQuery, contentType } from '../content-model';
import type { Entry } from '../entries';
import { siteQuery } from '../nav';
import { ReferencedBy } from '../entry-references';
import { ApiError } from '../api';
import {
  type EntryTermsChange,
  entryTermsKey,
  entryTermsQuery,
  entryTermsWrite,
  entryTermsWriteKey,
  entryTermsWritten,
  everyTermQuery,
  newTermInput,
  taxonomies,
  type Taxonomy,
  type Term,
  pickerOptions,
  termKeys,
} from '../terms';
import { Avatar } from '../ui/Avatar';
import { Chip } from '../ui/Badge';
import { Popover } from '../ui/Overlay';
import { Switch } from '../ui/Choice';
import { publicCommentsQuery } from '../settings';
import { LoadError } from '../ui/Page';
import { EntryCustomFields } from './CustomFields';
import { useEntryText } from './entry-text';
import type { EntryFormValues } from './form';
import { MediaPicker } from './MediaPicker';
import { fileName, publishDateText } from './view';

// The address the type's URL pattern gives the saved slug, with the language
// prefix. The whole origin is shown because the slug alone is not what a
// visitor types or copies.
function publicAddress(
  site: { site_url: string; languages: readonly { code: string; url_prefix: string; is_default: boolean; home?: { type: string; slug: string } }[] } | undefined,
  type: ReturnType<typeof contentType>,
  entryType: string,
  lang: string,
  slug: string,
): string {
  if (!site?.site_url || !type?.url_pattern || !slug) return '';
  const language = site.languages.find((l) => l.code === lang);
  const prefix = language && !language.is_default ? `${language.url_prefix.replace(/^\/+|\/+$/g, '')}/` : '';
  const chosenHome = language?.home?.type === entryType && language.home.slug === slug;
  const path = chosenHome || (entryType === 'page' && slug === 'home') ? `/${prefix}` : `/${prefix}${type.url_pattern.replace(/^\/+/, '').replaceAll('{slug}', slug)}/`;
  return `${site.site_url.replace(/\/+$/, '')}${path}`;
}

// The details under the title: slug, excerpt, publish date, author, the terms of each
// taxonomy that covers the entry's type, and cover. On a phone they fold into
// one row that opens them.
export function Details({
  entry,
  readOnly,
  slugHelp,
  onSlugEdit,
  onSchedule,
  canPickTags,
  onCoverPick,
  customFields = [],
}: {
  entry: Entry;
  readOnly: boolean;
  slugHelp: string;
  onSlugEdit: () => void;
  onSchedule: (() => void) | undefined;
  canPickTags: boolean;
  onCoverPick?: (cover: { id: string; alt: string } | null) => void;
  customFields?: readonly ContentField[];
}) {
  const {
    register,
    setValue,
    watch,
    formState: { errors },
  } = useFormContext<EntryFormValues>();
  // The type's own fields are what its entries are about, so a phone starts with them showing.
  const [open, setOpen] = useState(customFields.length > 0);
  const [picking, setPicking] = useState(false);
  const coverId = watch('cover_media_id');
  const text = useEntryText();
  const commentsClosed = watch('comments_closed');
  // The picked image shows at once; the id goes out with the next save.
  const [cover, setCover] = useState<{ url: string; name: string } | null>(
    entry.cover ? { url: entry.cover.url, name: fileName(entry.cover.url) } : null,
  );
  const shownCover = coverId ? cover : null;
  const { data: model } = useQuery(contentModelQuery);
  const site = useQuery(siteQuery);
  const publicComments = useQuery(publicCommentsQuery);
  const takesComments = Boolean(publicComments.data?.enabled && publicComments.data.types.includes(entry.type));
  const slug = watch('slug');
  const publicSlug = entry.status === 'published' ? entry.live?.slug ?? entry.slug : slug;
  const address = publicAddress(site.data, contentType(model, entry.type), entry.type, entry.lang, publicSlug);

  return (
    <div className="ed-details" data-open={open || undefined}>
      <button type="button" className="ed-details-toggle" aria-expanded={open} aria-controls={`entry-details${customFields.length > 0 ? ' entry-custom-fields' : ''} entry-references`} onClick={() => setOpen(!open)}>
        <span className="ed-row">
          <SlidersHorizontal size={16} aria-hidden />
          Details: slug, excerpt, date, author, terms
        </span>
        <ChevronDown size={16} aria-hidden className="ed-chev" />
      </button>
      <fieldset className="ed-lock" disabled={readOnly}>
        <dl className="ed-fgrid" id="entry-details">
          <dt>
            <Link2 size={16} aria-hidden />
            <label htmlFor="slug">Slug</label>
          </dt>
          <dd className="ed-dd-input" data-invalid={errors.slug ? '' : undefined}>
            <input
              id="slug"
              className="ed-slug"
              dir="ltr"
              spellCheck={false}
              {...register('slug', { onChange: onSlugEdit })}
              aria-invalid={errors.slug ? true : undefined}
              aria-describedby={`slug-help${errors.slug ? ' slug-error' : ''}`}
            />
            <span id="slug-help" className="visually-hidden">
              {slugHelp}
            </span>
            {address && entry.status === 'published' ? (
              <a className="ui-help ed-address" href={address} target="_blank" rel="noreferrer">
                {address}
              </a>
            ) : address ? (
              <span className="ui-help ed-address">{address}</span>
            ) : null}
          </dd>

          <dt>
            <AlignLeft size={16} aria-hidden />
            <label htmlFor="excerpt">Excerpt</label>
          </dt>
          <dd className="ed-dd-input" data-invalid={errors.excerpt ? '' : undefined}>
            <textarea
              id="excerpt"
              className="ed-excerpt"
              {...text}
              rows={1}
              placeholder="A short summary for lists, feeds and previews"
              {...register('excerpt')}
              aria-invalid={errors.excerpt ? true : undefined}
              aria-describedby={errors.excerpt ? 'excerpt-error' : undefined}
            />
          </dd>

          <dt>
            <Calendar size={16} aria-hidden />
            Publish date
          </dt>
          <dd>
            {onSchedule ? (
              <button type="button" className="ed-dd-button" onClick={onSchedule} aria-label={`${publishDateText(entry)}, change schedule`}>
                <span className={entry.publish_at || entry.published_at ? undefined : 'ed-muted'}>{publishDateText(entry)}</span>
              </button>
            ) : (
              <span className={entry.publish_at || entry.published_at ? undefined : 'ed-muted'}>{publishDateText(entry)}</span>
            )}
          </dd>

          <dt>
            <User size={16} aria-hidden />
            Author
          </dt>
          <dd>
            {entry.author ? (
              <>
                <Avatar name={entry.author.name} {...(entry.author.avatar_url && { src: entry.author.avatar_url })} />
                <span>{entry.author.name}</span>
              </>
            ) : (
              <span className="ed-muted">No author</span>
            )}
          </dd>

          {taxonomies(model, entry.type).map((t) => (
            <Fragment key={t.key}>
              <dt>
                {t.nested ? <Folder size={16} aria-hidden /> : <Tag size={16} aria-hidden />}
                {t.label}
              </dt>
              <dd>
                <Terms entry={entry} taxonomy={t} canPick={canPickTags} />
              </dd>
            </Fragment>
          ))}

          {takesComments && (
            <>
              <dt>
                <MessageSquare size={16} aria-hidden />
                Comments
              </dt>
              <dd>
                <Switch checked={commentsClosed} onCheckedChange={(checked) => setValue('comments_closed', checked, { shouldDirty: true })}>
                  Close comments
                </Switch>
              </dd>
            </>
          )}

          <dt>
            <ImageIcon size={16} aria-hidden />
            Cover image
          </dt>
          <dd>
            {shownCover ? (
              <span className="ed-row ed-grow">
                <img className="ed-cover-thumb" src={shownCover.url} alt="" />
                <button type="button" className="ed-dd-button ed-grow" onClick={() => setPicking(true)} aria-label={`Cover: ${shownCover.name}, change`}>
                  {shownCover.name}
                </button>
                <button
                  type="button"
                  className="ed-x"
                  aria-label="Remove cover image"
                  onClick={() => setValue('cover_media_id', null, { shouldDirty: true })}
                >
                  <X size={14} aria-hidden />
                </button>
              </span>
            ) : (
              <button type="button" className="ed-dd-button ed-muted" onClick={() => setPicking(true)}>
                Choose from media
              </button>
            )}
          </dd>
        </dl>
        <EntryCustomFields entry={entry} fields={customFields} readOnly={readOnly} onReveal={() => setOpen(true)} />
      </fieldset>
      <ReferencedBy entry={entry} id="entry-references" />
      {errors.slug && (
        <p id="slug-error" className="ed-error" role="alert">
          Slug: {errors.slug.message}
        </p>
      )}
      {errors.excerpt && (
        <p id="excerpt-error" className="ed-error" role="alert">
          {errors.excerpt.message}
        </p>
      )}
      <MediaPicker
        open={picking}
        onOpenChange={setPicking}
        title="Cover image"
        onPick={(m) => {
          setCover({ url: m.url, name: m.filename });
          onCoverPick?.({ id: m.id, alt: m.alt });
          setValue('cover_media_id', m.id, { shouldDirty: true });
        }}
      />
    </div>
  );
}

// "a topic", "an area".
function withArticle(noun: string): string {
  return `${/^[aeiou]/i.test(noun) ? 'an' : 'a'} ${noun}`;
}

// The entry's terms of one taxonomy. They save on their own: the entry's terms
// are a separate resource, and every save goes through entryTermsWrite, which
// runs one write at a time and keeps the other taxonomies' terms. Adding and
// creating need terms:manage; removing does not.
function Terms({ entry, taxonomy, canPick }: { entry: Entry; taxonomy: Taxonomy; canPick: boolean }) {
  const queryClient = useQueryClient();
  const terms = useQuery(entryTermsQuery(entry.id));
  const write = useMutation({
    ...entryTermsWrite(entry.id),
    onSuccess: (next: Term[]) => entryTermsWritten(queryClient, entry.id, next),
    // Terms that changed in another tab twice over: show them as they are now
    // beside the error.
    onError: (error) =>
      error instanceof ApiError && error.status === 409
        ? queryClient.invalidateQueries({ queryKey: entryTermsKey(entry.id), exact: true })
        : undefined,
    // A created term may exist even when adding it to the entry failed.
    onSettled: (_data, _error, change) =>
      'create' in change ? queryClient.invalidateQueries({ queryKey: termKeys.lists() }) : undefined,
  });
  // Busy while any picker's write runs, so none starts from a stale set.
  const busy = useIsMutating({ mutationKey: entryTermsWriteKey(entry.id) }) > 0;

  if (terms.isPending) return <span className="ed-muted">Loading…</span>;
  if (terms.isError) return <span className="ed-muted">Could not load {taxonomy.plural}.</span>;
  const mine = terms.data.filter((t) => t.taxonomy === taxonomy.key);
  const ids = mine.map((t) => t.id);

  // Each write clears the last one's error, so an old failure does not stay up.
  function run(change: EntryTermsChange) {
    write.reset();
    write.mutate(change);
  }

  return (
    <>
      {mine.map((t) => (
        <Chip
          key={t.id}
          {...(!busy && {
            onRemove: () => run({ remove: t.id }),
          })}
        >
          {t.name}
        </Chip>
      ))}
      {!canPick && mine.length === 0 && <span className="ed-muted">No {taxonomy.plural}</span>}
      {canPick && (
        <TermPicker
          taxonomy={taxonomy}
          lang={entry.lang}
          has={ids}
          disabled={busy}
          onPick={(termId) => run({ add: termId })}
          onCreate={(name) => run({ create: newTermInput(taxonomy.key, entry.lang, name) })}
        />
      )}
      {write.error && (
        <span className="ed-error" role="alert">
          {taxonomy.label} not saved
          {write.error instanceof ApiError && write.error.message ? `: ${write.error.message}` : '.'}
        </span>
      )}
    </>
  );
}

// The add button and its popover: find a term of the entry's language, or
// create one from the typed name when no term has it.
function TermPicker({
  taxonomy,
  lang,
  has,
  disabled,
  onPick,
  onCreate,
}: {
  taxonomy: Taxonomy;
  lang: string;
  has: readonly string[];
  disabled: boolean;
  onPick: (termId: string) => void;
  onCreate: (name: string) => void;
}) {
  const noun = withArticle(taxonomy.singular);
  const all = useQuery(everyTermQuery(taxonomy.key, lang));
  const [open, setOpen] = useState(false);
  const [q, setQ] = useState('');
  const { options, create } = pickerOptions(all.data, taxonomy.nested, has, q);

  function choose(run: () => void) {
    setOpen(false);
    setQ('');
    run();
  }

  return (
    <Popover
      label={`Add ${noun}`}
      open={open}
      onOpenChange={(next) => {
        if (next && disabled) return;
        setOpen(next);
        if (!next) setQ('');
      }}
      trigger={
        <Pressable type="button" className="ed-add" aria-label={`Add ${noun}`} busy={disabled}>
          <Plus size={14} aria-hidden />
          {has.length === 0 && `Add ${taxonomy.singular}`}
        </Pressable>
      }
    >
      <div className="ed-tag-pop">
        <input
          className="ui-inp"
          aria-label={`Find or create ${noun}`}
          placeholder={`Find or create ${noun}`}
          value={q}
          onChange={(e) => setQ(e.target.value)}
        />
        {all.isPending && <p className="ed-muted">Loading…</p>}
        {all.isError && <LoadError what={taxonomy.plural} onRetry={() => void all.refetch()} />}
        {all.isSuccess && options.length === 0 && create === undefined && (
          <p className="ed-muted">{all.data.length === 0 ? `No ${taxonomy.plural} yet. Type a name to create one.` : 'No matches.'}</p>
        )}
        <ul>
          {options.map(({ term, depth }) => (
            <li key={term.id}>
              <button
                type="button"
                className="ui-mi"
                {...(depth > 0 && { style: { paddingInlineStart: `${8 + depth * 14}px` } })}
                onClick={() => choose(() => onPick(term.id))}
              >
                {term.name}
              </button>
            </li>
          ))}
          {create !== undefined && (
            <li>
              <button type="button" className="ui-mi ed-create" onClick={() => choose(() => onCreate(create))}>
                <Plus size={14} aria-hidden />
                Create “{create}”
              </button>
            </li>
          )}
        </ul>
      </div>
    </Popover>
  );
}

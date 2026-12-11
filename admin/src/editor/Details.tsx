import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Calendar, ChevronDown, Folder, Image as ImageIcon, Link2, Plus, SlidersHorizontal, Tag, User, X } from 'lucide-react';
import { useState } from 'react';
import { useFormContext } from 'react-hook-form';
import type { Entry } from '../entries';
import { ApiError } from '../api';
import {
  addEntryTerm,
  createEntryTerm,
  entryTermsKey,
  entryTermsQuery,
  everyTermQuery,
  newTermInput,
  setEntryTerms,
  type Taxonomy,
  type Term,
  pickerOptions,
  termKeys,
  withTaxonomy,
} from '../terms';
import { Avatar } from '../ui/Avatar';
import { Chip } from '../ui/Badge';
import { Popover } from '../ui/Overlay';
import type { EntryFormValues } from './form';
import { MediaPicker } from './MediaPicker';
import { fileName, publishDateText } from './view';

// The details under the title: slug, publish date, author, categories, tags and
// cover. On a phone they fold into one row that opens them.
export function Details({
  entry,
  slugHelp,
  onSlugEdit,
  onSchedule,
  canPickTags,
}: {
  entry: Entry;
  slugHelp: string;
  onSlugEdit: () => void;
  onSchedule: (() => void) | undefined;
  canPickTags: boolean;
}) {
  const {
    register,
    setValue,
    watch,
    formState: { errors },
  } = useFormContext<EntryFormValues>();
  const [open, setOpen] = useState(false);
  const [picking, setPicking] = useState(false);
  const coverId = watch('cover_media_id');
  // The picked image shows at once; the id goes out with the next save.
  const [cover, setCover] = useState<{ url: string; name: string } | null>(
    entry.cover ? { url: entry.cover.url, name: fileName(entry.cover.url) } : null,
  );
  const shownCover = coverId ? cover : null;

  return (
    <div className="ed-details" data-open={open || undefined}>
      <button type="button" className="ed-details-toggle" aria-expanded={open} aria-controls="entry-details" onClick={() => setOpen(!open)}>
        <span className="ed-row">
          <SlidersHorizontal size={16} aria-hidden />
          Details: slug, date, author, terms
        </span>
        <ChevronDown size={16} aria-hidden className="ed-chev" />
      </button>
      <dl className="ed-fgrid" id="entry-details">
        <dt>
          <Link2 size={16} aria-hidden />
          <label htmlFor="slug">Slug</label>
        </dt>
        <dd className="ed-dd-input" data-invalid={errors.slug ? '' : undefined}>
          <input
            id="slug"
            className="ed-slug"
            spellCheck={false}
            {...register('slug', { onChange: onSlugEdit })}
            aria-invalid={errors.slug ? true : undefined}
            aria-describedby={`slug-help${errors.slug ? ' slug-error' : ''}`}
          />
          <span id="slug-help" className="visually-hidden">
            {slugHelp}
          </span>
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

        <dt>
          <Folder size={16} aria-hidden />
          Categories
        </dt>
        <dd>
          <Terms entry={entry} taxonomy="category" canPick={canPickTags} />
        </dd>

        <dt>
          <Tag size={16} aria-hidden />
          Tags
        </dt>
        <dd>
          <Terms entry={entry} taxonomy="tag" canPick={canPickTags} />
        </dd>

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
      {errors.slug && (
        <p id="slug-error" className="ed-error" role="alert">
          Slug: {errors.slug.message}
        </p>
      )}
      <MediaPicker
        open={picking}
        onOpenChange={setPicking}
        title="Cover image"
        onPick={(m) => {
          setCover({ url: m.url, name: m.filename });
          setValue('cover_media_id', m.id, { shouldDirty: true });
        }}
      />
    </div>
  );
}

const NOUNS: Record<Taxonomy, { one: string; many: string; Many: string }> = {
  category: { one: 'category', many: 'categories', Many: 'Categories' },
  tag: { one: 'tag', many: 'tags', Many: 'Tags' },
};

// The entry's categories or tags. They save on their own: the entry's terms
// are a separate resource, and every save sends the other taxonomy back
// unchanged. Adding and creating need terms:manage; removing does not.
function Terms({ entry, taxonomy, canPick }: { entry: Entry; taxonomy: Taxonomy; canPick: boolean }) {
  const queryClient = useQueryClient();
  const noun = NOUNS[taxonomy];
  const terms = useQuery(entryTermsQuery(entry.id));
  const saved = (next: Term[]) => queryClient.setQueryData(entryTermsKey(entry.id), next);
  const remove = useMutation({
    mutationFn: (ids: string[]) => setEntryTerms(entry.id, withTaxonomy(terms.data ?? [], taxonomy, ids)),
    onSuccess: saved,
  });
  const add = useMutation({ mutationFn: (termId: string) => addEntryTerm(entry.id, termId), onSuccess: saved });
  const create = useMutation({
    mutationFn: (name: string) => createEntryTerm(entry.id, newTermInput(taxonomy, entry.lang, name)),
    onSuccess: saved,
    // The term may exist even when adding it to the entry failed.
    onSettled: () => queryClient.invalidateQueries({ queryKey: termKeys.lists() }),
  });
  const busy = remove.isPending || add.isPending || create.isPending;
  const failed = remove.error ?? add.error ?? create.error;

  if (terms.isPending) return <span className="ed-muted">Loading…</span>;
  if (terms.isError) return <span className="ed-muted">Could not load {noun.many}.</span>;
  const mine = terms.data.filter((t) => t.taxonomy === taxonomy);
  const ids = mine.map((t) => t.id);

  // Each write clears the last one's error, so an old failure does not stay up.
  function clearErrors() {
    remove.reset();
    add.reset();
    create.reset();
  }

  return (
    <>
      {mine.map((t) => (
        <Chip
          key={t.id}
          {...(!busy && {
            onRemove: () => {
              clearErrors();
              remove.mutate(ids.filter((id) => id !== t.id));
            },
          })}
        >
          {t.name}
        </Chip>
      ))}
      {!canPick && mine.length === 0 && <span className="ed-muted">No {noun.many}</span>}
      {canPick && (
        <TermPicker
          taxonomy={taxonomy}
          lang={entry.lang}
          has={ids}
          disabled={busy}
          onPick={(termId) => {
            clearErrors();
            add.mutate(termId);
          }}
          onCreate={(name) => {
            clearErrors();
            create.mutate(name);
          }}
        />
      )}
      {failed && (
        <span className="ed-error" role="alert">
          {noun.Many} not saved
          {failed instanceof ApiError && failed.message ? `: ${failed.message}` : '.'}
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
  const noun = NOUNS[taxonomy];
  const all = useQuery(everyTermQuery(taxonomy, lang));
  const [open, setOpen] = useState(false);
  const [q, setQ] = useState('');
  const every = all.data ?? [];
  const { options, create } = pickerOptions(every, taxonomy, has, q);
  const offerCreate = !all.isPending && create !== undefined;

  function choose(run: () => void) {
    setOpen(false);
    setQ('');
    run();
  }

  return (
    <Popover
      label={`Add a ${noun.one}`}
      open={open}
      onOpenChange={(next) => {
        setOpen(next);
        if (!next) setQ('');
      }}
      trigger={
        <button type="button" className="ed-add" aria-label={`Add a ${noun.one}`} disabled={disabled}>
          <Plus size={14} aria-hidden />
          {has.length === 0 && `Add ${noun.one}`}
        </button>
      }
    >
      <div className="ed-tag-pop">
        <input
          className="ui-inp"
          aria-label={`Find or create a ${noun.one}`}
          placeholder={`Find or create a ${noun.one}`}
          value={q}
          onChange={(e) => setQ(e.target.value)}
        />
        {all.isPending && <p className="ed-muted">Loading…</p>}
        {!all.isPending && options.length === 0 && !offerCreate && (
          <p className="ed-muted">{every.length === 0 ? `No ${noun.many} yet. Type a name to create one.` : 'No matches.'}</p>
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
          {offerCreate && (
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

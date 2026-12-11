import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Calendar, ChevronDown, Image as ImageIcon, Link2, Plus, SlidersHorizontal, Tag, User, X } from 'lucide-react';
import { useState } from 'react';
import { useFormContext } from 'react-hook-form';
import type { Entry } from '../entries';
import { entryTermsKey, entryTermsQuery, everyTermQuery, setEntryTerms, withTags } from '../terms';
import { Avatar } from '../ui/Avatar';
import { Chip } from '../ui/Badge';
import { Popover } from '../ui/Overlay';
import type { EntryFormValues } from './form';
import { MediaPicker } from './MediaPicker';
import { fileName, publishDateText } from './view';

// The details under the title: slug, publish date, author, tags and cover. On a
// phone they fold into one row that opens them.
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
          Details: slug, date, author, tags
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
          <Tag size={16} aria-hidden />
          Tags
        </dt>
        <dd>
          <Tags entry={entry} canPick={canPickTags} />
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

// Tags save on their own: the entry's terms are a separate resource.
function Tags({ entry, canPick }: { entry: Entry; canPick: boolean }) {
  const queryClient = useQueryClient();
  const terms = useQuery(entryTermsQuery(entry.id));
  const all = useQuery({ ...everyTermQuery('tag', entry.lang), enabled: canPick });
  const [open, setOpen] = useState(false);
  const [q, setQ] = useState('');
  const save = useMutation({
    mutationFn: (tagIds: string[]) => setEntryTerms(entry.id, withTags(terms.data ?? [], tagIds)),
    onSuccess: (saved) => queryClient.setQueryData(entryTermsKey(entry.id), saved),
  });

  if (terms.isPending) return <span className="ed-muted">Loading…</span>;
  if (terms.isError) return <span className="ed-muted">Could not load tags.</span>;
  const tags = terms.data.filter((t) => t.taxonomy === 'tag');
  const ids = tags.map((t) => t.id);
  const needle = q.trim().toLowerCase();
  const options = (all.data ?? []).filter((t) => !ids.includes(t.id) && t.name.toLowerCase().includes(needle)).slice(0, 8);

  return (
    <>
      {tags.map((t) => (
        <Chip key={t.id} {...(!save.isPending && { onRemove: () => save.mutate(ids.filter((id) => id !== t.id)) })}>
          {t.name}
        </Chip>
      ))}
      {!canPick && tags.length === 0 && <span className="ed-muted">No tags</span>}
      {canPick && (
        <Popover
          label="Add a tag"
          open={open}
          onOpenChange={(next) => {
            setOpen(next);
            if (!next) setQ('');
          }}
          trigger={
            <button type="button" className="ed-add" aria-label="Add a tag" disabled={save.isPending}>
              <Plus size={14} aria-hidden />
              {tags.length === 0 && 'Add tag'}
            </button>
          }
        >
          <div className="ed-tag-pop">
            <input className="ui-inp" aria-label="Find a tag" placeholder="Find a tag" value={q} onChange={(e) => setQ(e.target.value)} />
            {all.isPending ? (
              <p className="ed-muted">Loading…</p>
            ) : options.length === 0 ? (
              <p className="ed-muted">{(all.data ?? []).length === 0 ? 'No tags yet. Add them under Categories and tags.' : 'No matches.'}</p>
            ) : (
              <ul>
                {options.map((t) => (
                  <li key={t.id}>
                    <button
                      type="button"
                      className="ui-mi"
                      onClick={() => {
                        save.mutate([...ids, t.id]);
                        setOpen(false);
                        setQ('');
                      }}
                    >
                      {t.name}
                    </button>
                  </li>
                ))}
              </ul>
            )}
          </div>
        </Popover>
      )}
      {save.isError && <span className="ed-error">Tags not saved.</span>}
    </>
  );
}

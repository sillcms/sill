import { zodResolver } from '@hookform/resolvers/zod';
import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { useNavigate } from '@tanstack/react-router';
import { ChevronDown, ExternalLink, X } from 'lucide-react';
import { useEffect, useMemo, useState } from 'react';
import { useForm } from 'react-hook-form';
import { ApiError, errorText, type Profile } from './api';
import { can } from './capabilities';
import { contentModelQuery, contentType } from './content-model';
import { canPickTags, canSetAuthor, entryStage } from './editor/view';
import { type Entry, entryKeys, entryQuery } from './entries';
import { saveEntry, StaleVersionError, typistOf } from './entry-save';
import { applyServerErrors } from './form-errors';
import { shellKeys, siteQuery } from './nav';
import { byteLength, canQuickEdit, quickEditInput, QuickEditSchema, type QuickEditValues, quickEditValues } from './quick-edit';
import { invalidatePublishState } from './publish-state-query';
import { ENTRY_WRITE_TOAST, showToast } from './toast';
import { changeEntryTerms, createTerm, entryTermsKey, entryTermsQuery, everyTermQuery, newTermInput, type Term, termKeys, withChanges } from './terms';
import { translationKeys } from './translations';
import { authorPeopleQuery, type Person } from './users';
import { Avatar } from './ui/Avatar';
import { Button, IconButton, Pressable } from './ui/Button';
import { Combobox } from './ui/Combobox';
import { Field, FormAlert, Input, Textarea } from './ui/Field';
import { Dialog, DialogClose, Popover } from './ui/Overlay';
import { entryText } from './editor/entry-text';

// The entry and its tags are two writes, and the second can fail on its own.
class TagsNotSavedError extends Error {
  readonly version: number | undefined;

  constructor(version: number | undefined, cause: unknown) {
    super(`The entry was saved, but its tags were not. ${errorText(cause)}`);
    this.version = version;
  }
}

export function QuickEditDrawer({
  entry,
  open,
  profile,
  onOpenChange,
}: {
  entry: Entry;
  open: boolean;
  profile: Profile | undefined;
  onOpenChange: (open: boolean) => void;
}) {
  const navigate = useNavigate();
  const detail = useQuery({ ...entryQuery(entry.id), enabled: open });
  const terms = useQuery({ ...entryTermsQuery(entry.id), enabled: open });
  const [dirty, setDirty] = useState(false);
  const [saving, setSaving] = useState(false);
  const [confirmClose, setConfirmClose] = useState(false);
  const [openEditorNext, setOpenEditorNext] = useState(false);

  function requestClose() {
    if (saving) return;
    if (dirty) setConfirmClose(true);
    else onOpenChange(false);
  }

  function requestEditor() {
    if (dirty) {
      setOpenEditorNext(true);
      setConfirmClose(true);
    } else {
      void navigate({ to: '/entries/$id', params: { id: entry.id } });
    }
  }

  return (
    <>
      <Dialog
        open={open}
        onOpenChange={(next) => {
          if (!next) requestClose();
        }}
        placement="end"
        title="Quick edit"
        description={<bdi>{entry.title || 'Untitled'}</bdi>}
        actions={
          <>
            <Button size="sm" type="button" onClick={requestEditor} busy={saving} disabled={detail.isPending}>
              <ExternalLink size={14} aria-hidden />
              Open editor
            </Button>
            <DialogClose>
              <IconButton label="Close quick edit" busy={saving}>
                <X size={16} aria-hidden />
              </IconButton>
            </DialogClose>
          </>
        }
        footer={
          <>
            <span className="qe-note">Nothing goes live from here.</span>
            <Button type="button" onClick={requestClose} busy={saving} disabled={detail.isPending}>
              Cancel
            </Button>
            <Button variant="primary" type="submit" form="quick-edit" busy={saving} disabled={!detail.data || !canQuickEdit(entry, profile)}>
              {saving ? 'Saving…' : 'Save to draft'}
            </Button>
          </>
        }
      >
        {detail.isPending ? (
          <div className="qe-skel" aria-label="Loading entry">
            <span className="el-bone el-bone-title" />
            <span className="el-bone" />
            <span className="el-bone" />
          </div>
        ) : detail.isError ? (
          <div className="el-state" role="alert">
            <p>{errorText(detail.error)}</p>
            <Button size="sm" onClick={() => void detail.refetch()}>Try again</Button>
          </div>
        ) : open ? (
          <QuickEditForm
            entry={detail.data}
            profile={profile}
            terms={terms.data}
            termsPending={terms.isPending}
            termsError={terms.isError ? errorText(terms.error) : undefined}
            onRetryTerms={() => void terms.refetch()}
            onDirty={setDirty}
            onBusy={setSaving}
            onSaved={() => {
              setDirty(false);
              onOpenChange(false);
            }}
          />
        ) : null}
      </Dialog>
      <Dialog
        open={confirmClose}
        onOpenChange={setConfirmClose}
        size="sm"
        role="alertdialog"
        title="Discard quick edit changes?"
        description="Your changes have not been saved."
        footer={
          <>
            <Button onClick={() => { setConfirmClose(false); setOpenEditorNext(false); }}>Keep editing</Button>
            <Button
              variant="danger"
              onClick={() => {
                setConfirmClose(false);
                setDirty(false);
                onOpenChange(false);
                if (openEditorNext) void navigate({ to: '/entries/$id', params: { id: entry.id } });
                setOpenEditorNext(false);
              }}
            >
              Discard changes
            </Button>
          </>
        }
      />
    </>
  );
}

function QuickEditForm({
  entry,
  profile,
  terms,
  termsPending,
  termsError,
  onRetryTerms,
  onDirty,
  onBusy,
  onSaved,
}: {
  entry: Entry;
  profile: Profile | undefined;
  terms: Term[] | undefined;
  termsPending: boolean;
  termsError: string | undefined;
  onRetryTerms: () => void;
  onDirty: (dirty: boolean) => void;
  onBusy: (busy: boolean) => void;
  onSaved: () => void;
}) {
  const queryClient = useQueryClient();
  const { register, handleSubmit, setError, setValue, watch, formState: { errors, isDirty } } = useForm<QuickEditValues>({
    resolver: zodResolver(QuickEditSchema),
    defaultValues: quickEditValues(entry),
  });
  const canReassign = profile ? can(profile, 'entries:edit_any') : false;
  const canTag = profile ? canPickTags(profile) : false;
  const site = useQuery(siteQuery);
  const text = entryText(entry.lang, site.data);
  const model = useQuery(contentModelQuery);
  const allTags = useQuery({ ...everyTermQuery('tag', entry.lang), enabled: canTag });
  const loadedTagIds = useMemo(
    () => (terms ?? entry.tags ?? []).filter((t) => t.taxonomy === 'tag').map((t) => t.id),
    [entry.tags, terms],
  );
  // The tags switched on (true) or off (false) here. Only these are saved, so a
  // tag someone else adds meanwhile stays.
  const [tagChanges, setTagChanges] = useState<ReadonlyMap<string, boolean>>(new Map());
  // Tags whose save got no answer: the loaded tags may be behind the stored
  // ones, so setting one back to its loaded state still has to be saved.
  const [unansweredTags, setUnansweredTags] = useState<ReadonlySet<string>>(new Set());
  const chosenTagIds = withChanges(loadedTagIds, tagChanges);
  function chooseTags(ids: readonly string[]) {
    const next = new Map(tagChanges);
    for (const id of new Set([...chosenTagIds, ...ids])) {
      const on = ids.includes(id);
      if (on === chosenTagIds.includes(id)) continue;
      if (on === loadedTagIds.includes(id) && !unansweredTags.has(id)) next.delete(id);
      else next.set(id, on);
    }
    setTagChanges(next);
  }
  const [createdTags, setCreatedTags] = useState<Pick<Term, 'id' | 'taxonomy' | 'name'>[]>([]);
  // The detail query refetches after a failed save while these inputs keep
  // their text, so saves send the version the form opened with: a stale form
  // keeps answering 409 instead of overwriting the newer entry. Only this
  // form's own save moves it.
  const [baseVersion, setBaseVersion] = useState<number | undefined>(entry.version);
  const [typist] = useState(() => profile && typistOf(profile));

  const save = useMutation({
    mutationFn: async (values: QuickEditValues) => {
      const saved = await saveEntry(entry.id, quickEditInput(entry, values), { version: baseVersion, autosave: false, typist });
      if (tagChanges.size > 0) {
        try {
          await changeEntryTerms(entry.id, tagChanges, undefined, typist, () =>
            setUnansweredTags((ids) => new Set([...ids, ...tagChanges.keys()])),
          );
        } catch (err) {
          throw new TagsNotSavedError(saved.version, err);
        }
      }
      return saved;
    },
    onSuccess: (saved) => {
      queryClient.setQueryData(entryKeys.detail(saved.id), saved);
      void queryClient.invalidateQueries({ queryKey: entryKeys.lists() });
      void queryClient.invalidateQueries({ queryKey: entryTermsKey(saved.id) });
      void queryClient.invalidateQueries({ queryKey: shellKeys.countsAll() });
      void queryClient.invalidateQueries({ queryKey: translationKeys.all });
      invalidatePublishState(queryClient);
      showToast(saved.has_draft ? 'Saved to the working draft. The change is not live yet.' : 'Entry saved.', undefined, { id: ENTRY_WRITE_TOAST });
      onSaved();
    },
    meta: { errorToast: false },
    onError: (err) => {
      if (err instanceof TagsNotSavedError) {
        setBaseVersion(err.version);
        setError('root.server', { message: err.message });
      } else if (err instanceof StaleVersionError) {
        setError('root.server', { message: `${err.message} Reload the entry and try again.` });
      } else if (err instanceof ApiError) {
        applyServerErrors(err, setError, ['title', 'slug', 'excerpt', 'author_id']);
      } else {
        setError('root.server', { message: errorText(err) });
      }
      void queryClient.invalidateQueries({ queryKey: entryKeys.detail(entry.id) });
      void queryClient.invalidateQueries({ queryKey: entryKeys.lists() });
    },
  });
  useEffect(() => {
    onDirty(isDirty || tagChanges.size > 0);
  }, [isDirty, onDirty, tagChanges]);
  useEffect(() => {
    onBusy(save.isPending);
  }, [onBusy, save.isPending]);

  const createTag = useMutation({
    mutationFn: (name: string) => createTerm(newTermInput('tag', entry.lang, name)),
    onSuccess: (term) => {
      setCreatedTags((all) => [...all, term]);
      setTagChanges((changes) => new Map(changes).set(term.id, true));
      void queryClient.invalidateQueries({ queryKey: termKeys.lists() });
    },
    meta: { errorToast: false },
    onError: (err) => showToast(`Could not create the tag: ${errorText(err)}`),
  });

  const stage = entryStage(entry.status);
  const titleValue = watch('title');
  const slugValue = watch('slug');
  const excerptValue = watch('excerpt');
  const pattern = contentType(model.data, entry.type)?.url_pattern ?? '/{slug}';
  const addressPrefix = pattern.replace('{slug}', '');
  const siteUrl = (site.data?.site_url ?? '').replace(/\/$/, '');
  const address = `${siteUrl}${addressPrefix}${slugValue}`;

  return (
    <form id="quick-edit" className="qe-form" noValidate onSubmit={handleSubmit((values) => save.mutate(values))}>
      <FormAlert errors={errors} />
      <div className="qe-stage">
        <span className="ui-label">Stage</span>
        <span className={`ui-stage ui-stage-${stage.tone}`}>{stage.label}</span>
      </div>
      {entry.status === 'published' && (
        <p className="ui-help">Title, slug and excerpt are saved to the working draft. Author and tag changes can take effect immediately.</p>
      )}
      <Field label="Title" error={errors.title?.message} count={{ length: byteLength(titleValue ?? ''), max: 500, unit: 'bytes' }}>
        <Input {...text} maxLength={500} {...register('title')} />
      </Field>
      <Field label="Address" {...(pattern && { description: address })} error={errors.slug?.message}>
        <div className="qe-address">
          <span>{addressPrefix}</span>
          <Input className="ui-mono" dir="ltr" maxLength={200} {...register('slug')} />
        </div>
      </Field>
      <Field label="Excerpt" description="Shown in lists, feeds and previews." error={errors.excerpt?.message} count={{ length: excerptValue?.length ?? 0, max: 1000 }}>
        <Textarea {...text} rows={4} maxLength={1000} {...register('excerpt')} />
      </Field>
      <section className="qe-terms" aria-busy={termsPending}>
        <TagPicker
          canPick={canTag}
          pending={termsPending || (canTag && allTags.isPending)}
          items={[...(allTags.data ?? terms ?? entry.tags ?? []), ...createdTags]}
          value={chosenTagIds}
          disabled={save.isPending}
          onChange={chooseTags}
          onCreate={(name) => createTag.mutate(name)}
        />
        {(termsError || allTags.isError) && (
          <p className="ui-error" role="alert">
            {termsError ?? errorText(allTags.error)}{' '}
            <Button size="sm" onClick={() => { onRetryTerms(); if (allTags.isError) void allTags.refetch(); }}>Try again</Button>
          </p>
        )}
      </section>
      <input type="hidden" {...register('author_id')} />
      <AuthorField
        entry={entry}
        editable={canReassign}
        mayPick={(person) => profile !== undefined && canSetAuthor(entry, person, profile)}
        value={watch('author_id')}
        disabled={save.isPending}
        error={errors.author_id?.message}
        onPick={(person) => setValue('author_id', person.id, { shouldDirty: true })}
      />
    </form>
  );
}

function AuthorField({
  entry,
  editable,
  mayPick,
  value,
  disabled,
  error,
  onPick,
}: {
  entry: Entry;
  editable: boolean;
  mayPick: (person: Person) => boolean;
  value: string | undefined;
  disabled: boolean;
  error: string | undefined;
  onPick: (person: Person) => void;
}) {
  const [open, setOpen] = useState(false);
  const [q, setQ] = useState('');
  // Kept because closing the picker clears the search, and the unfiltered
  // list may not include the person found by it.
  const [picked, setPicked] = useState<Person>();
  const people = useQuery({ ...authorPeopleQuery(q.trim()), enabled: editable && open, placeholderData: keepPreviousData });
  const current = entry.author;
  const selected =
    value === current?.id || !value ? current : picked?.id === value ? picked : people.data?.find((p) => p.id === value);
  const chosen = selected ? { id: selected.id, name: selected.name, avatar_url: 'avatar_url' in selected ? selected.avatar_url : undefined } : undefined;

  if (!editable) {
    return (
      <Field label="Author" description="Only someone who can edit every entry can change this.">
        <Input readOnly value={chosen?.name ?? 'No author'} />
      </Field>
    );
  }

  const options = (people.data ?? []).filter(mayPick);
  const rows = chosen && !options.some((p) => p.id === chosen.id) ? [{ id: chosen.id, name: chosen.name }, ...options] : options;
  return (
    <Field label="Author" description="A different author takes effect immediately." error={error}>
      <Popover
        label="Choose an author"
        open={open}
        onOpenChange={(next) => {
          if (next && disabled) return;
          setOpen(next);
          if (!next) setQ('');
        }}
        trigger={
          <Pressable type="button" className="ui-inp ui-selb qe-author" busy={disabled} data-disabled={disabled || undefined}>
            <span className="el-person">
              {chosen && <Avatar name={chosen.name} {...(chosen.avatar_url && { src: chosen.avatar_url })} />}
              {chosen?.name ?? 'No author'}
            </span>
            <ChevronDown size={14} className="ui-icon" aria-hidden />
          </Pressable>
        }
      >
        <div className="el-tag-pop">
          <input className="ui-inp" aria-label="Find a person" placeholder="Find a person" value={q} onChange={(e) => setQ(e.target.value)} />
          {people.isPending ? (
            <p>Loading…</p>
          ) : people.isError ? (
            <p>Could not load people.</p>
          ) : rows.length === 0 ? (
            <p>No matches.</p>
          ) : (
            <ul>
              {rows.map((person) => (
                <li key={person.id}>
                  <button
                    type="button"
                    className="ui-mi"
                    onClick={() => {
                      setPicked(person);
                      onPick(person);
                      setOpen(false);
                      setQ('');
                    }}
                  >
                    <span className="el-person">
                      <Avatar name={person.name} />
                      {person.name}
                    </span>
                  </button>
                </li>
              ))}
            </ul>
          )}
        </div>
      </Popover>
    </Field>
  );
}

function TagPicker({
  canPick,
  pending,
  items,
  value,
  disabled,
  onChange,
  onCreate,
}: {
  canPick: boolean;
  pending: boolean;
  items: readonly Pick<Term, 'id' | 'taxonomy' | 'name'>[];
  value: string[];
  disabled: boolean;
  onChange: (ids: string[]) => void;
  onCreate: (name: string) => void;
}) {
  const seen = new Set<string>();
  const options = items
    .filter((t) => t.taxonomy === 'tag')
    .filter((t) => (seen.has(t.id) ? false : (seen.add(t.id), true)))
    .map((t) => ({ value: t.id, label: t.name }));
  return (
    <div aria-busy={pending}>
      <Combobox
        label="Tags"
        items={options}
        value={value}
        onValueChange={disabled ? () => undefined : onChange}
        {...(canPick && { onCreate, createNoun: 'tag' })}
        placeholder={canPick ? 'Find or create a tag' : 'No tags'}
        emptyText={pending ? 'Loading…' : 'No matches.'}
      />
      {!canPick && <p className="ui-help">You can remove tags here. Ask an editor or administrator to add tags.</p>}
    </div>
  );
}

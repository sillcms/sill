import { zodResolver } from '@hookform/resolvers/zod';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Link } from '@tanstack/react-router';
import { Copy, Crosshair, Download, FileText, RefreshCw, Trash2, X } from 'lucide-react';
import { type KeyboardEvent, type PointerEvent, useRef, useState } from 'react';
import { Controller, useForm } from 'react-hook-form';
import { z } from 'zod';
import { errorText, sessionQuery } from './api';
import { can } from './capabilities';
import { applyServerErrors } from './form-errors';
import { formatShortDate } from './format';
import {
  deleteMedia,
  type FocalPoint,
  type MediaDetail,
  type MediaText,
  type MediaUsage,
  type MediaUse,
  mediaDetailQuery,
  mediaKeys,
  mediaTextQuery,
  mediaUsageQuery,
  previewURL,
  replaceMediaFile,
  saveMediaText,
  setFocalPoint,
} from './media';
import {
  deleteWarning,
  dimensions,
  focalFromKey,
  focalFromPointer,
  focalOf,
  focalText,
  formatBytes,
  isCentre,
  isImage,
  slotLabel,
  typeLabel,
  knownUsage,
  settingsUses,
  themeUses,
  usageSummary,
} from './media-library';
import { showToast } from './toast';
import { Button, IconButton } from './ui/Button';
import { Field, FormAlert, Textarea } from './ui/Field';
import { Dialog, DialogClose } from './ui/Overlay';

// The limits of PUT /media/{id}/translations/{lang} in api/openapi/admin.json.
const TextForm = z.object({
  alt: z.string().max(1000, 'Alt text can be at most 1000 characters.'),
  caption: z.string().max(2000, 'A caption can be at most 2000 characters.'),
  focal: z.object({ x: z.number().min(0).max(1), y: z.number().min(0).max(1) }),
});
type TextForm = z.infer<typeof TextForm>;

// Entry statuses on the kit's stage pills, as on the entry list: scheduled
// takes the review colour, private the idea colour, trash none.
const statusStage: Record<MediaUse['status'], string> = {
  draft: 'ui-stage ui-stage-draft',
  scheduled: 'ui-stage ui-stage-review',
  published: 'ui-stage ui-stage-published',
  private: 'ui-stage ui-stage-idea',
  trash: 'ui-stage',
};
const statusWord: Record<MediaUse['status'], string> = {
  draft: 'Draft',
  scheduled: 'Scheduled',
  published: 'Published',
  private: 'Private',
  trash: 'Trash',
};

export function MediaDetails({ id, lang, onClose }: { id: string; lang: string; onClose: () => void }) {
  const detail = useQuery(mediaDetailQuery(id));
  const text = useQuery(mediaTextQuery(id, lang));
  const usage = useQuery(mediaUsageQuery(id));
  const { data: me } = useQuery(sessionQuery);
  const item = detail.data;

  return (
    <aside className="ml-panel" aria-label="File details">
      <div className="ml-panel-h">
        <h2 className="ml-panel-title" title={item?.filename}>
          {item?.filename ?? 'File details'}
        </h2>
        <IconButton label="Close details" onClick={onClose}>
          <X size={16} className="ui-icon" aria-hidden />
        </IconButton>
      </div>
      {detail.isPending || text.isPending ? (
        <div className="ml-panel-b" aria-busy="true">
          <div className="ml-preview ml-skel" />
        </div>
      ) : detail.error || text.error || !item || !text.data ? (
        <div className="ml-panel-b" role="alert">
          <p>Couldn't load this file.</p>
          <Button
            onClick={() => {
              void detail.refetch();
              void text.refetch();
            }}
          >
            Try again
          </Button>
        </div>
      ) : (
        <DetailsBody key={`${item.id}-${lang}`} item={item} text={text.data} lang={lang} mayChange={can(me, 'media:manage_any') || (me !== undefined && item.uploaded_by === me.id)} usage={knownUsage(usage)} usageFailed={usage.isError && !usage.isFetching} onDeleted={onClose} />
      )}
    </aside>
  );
}

function DetailsBody({
  item,
  text,
  lang,
  mayChange,
  usage,
  usageFailed,
  onDeleted,
}: {
  item: MediaDetail;
  text: MediaText;
  lang: string;
  // Everyone who uploads sees every file, and changes their own unless they manage them all.
  mayChange: boolean;
  usage: MediaUsage | undefined;
  usageFailed: boolean;
  onDeleted: () => void;
}) {
  const queryClient = useQueryClient();
  const image = isImage(item);
  const {
    control,
    register,
    handleSubmit,
    reset,
    resetField,
    setError,
    watch,
    formState: { errors, isDirty, dirtyFields },
  } = useForm<TextForm>({
    resolver: zodResolver(TextForm),
    defaultValues: { alt: text.alt, caption: text.caption, focal: focalOf(item) },
  });
  const alt = watch('alt');
  const caption = watch('caption');

  const save = useMutation({
    meta: { errorToast: false },
    mutationFn: async (values: TextForm) => {
      if (dirtyFields.alt || dirtyFields.caption) {
        await saveMediaText(item.id, lang, { alt: values.alt.trim(), caption: values.caption.trim() });
      }
      if (dirtyFields.focal) {
        const saved = await setFocalPoint(item.id, isCentre(values.focal) ? null : values.focal);
        queryClient.setQueryData(mediaKeys.detail(item.id), { ...item, ...saved });
      }
      return values;
    },
    onSuccess: (values) => {
      reset({ ...values, alt: values.alt.trim(), caption: values.caption.trim() });
      void queryClient.invalidateQueries({ queryKey: mediaKeys.text(item.id, lang) });
      void queryClient.invalidateQueries({ queryKey: mediaKeys.lists() });
      showToast('Saved');
    },
    onError: (err) => applyServerErrors(err, setError, ['alt', 'caption']),
  });

  const fileInput = useRef<HTMLInputElement>(null);
  const replace = useMutation({
    meta: { errorToast: false },
    mutationFn: (file: File) => replaceMediaFile(item.id, file),
    onSuccess: (saved) => {
      queryClient.setQueryData(mediaKeys.detail(item.id), { ...item, ...saved });
      // The replace clears the focal point; unsaved text edits stay.
      resetField('focal', { defaultValue: focalOf(saved) });
      void queryClient.invalidateQueries({ queryKey: mediaKeys.lists() });
    },
  });

  return (
    <form className="ml-panel-b" onSubmit={handleSubmit((values) => save.mutate(values))}>
      {image ? (
        <Controller
          control={control}
          name="focal"
          render={({ field }) =>
            mayChange ? (
              <FocalPicker src={previewURL(item)} value={field.value} onChange={field.onChange} />
            ) : (
              <div className="ml-preview">
                <img src={previewURL(item)} alt="" />
              </div>
            )
          }
        />
      ) : (
        <div className="ml-preview ml-preview-doc">
          <FileText size={24} className="ui-icon" aria-hidden />
          {typeLabel(item)}
        </div>
      )}

      {/* Above the fields: below them the sticky Save bar would cover it (#326). */}
      <FormAlert errors={errors} />
      {image && (
        <Field
          label={`Alt text · ${lang.toUpperCase()}`}
          description="Say what the picture shows for people who can't see it. Leave out “image of”."
          error={errors.alt?.message}
          count={{ length: alt.length, max: 1000 }}
        >
          {text.alt_fallback && text.alt !== '' && (
            <span className="ml-fallback">Showing the default language's text until you save this one.</span>
          )}
          <Textarea rows={3} readOnly={!mayChange} {...register('alt')} />
        </Field>
      )}
      <Field label={`Caption · ${lang.toUpperCase()}`} error={errors.caption?.message} count={{ length: caption.length, max: 2000 }}>
        <Textarea rows={2} readOnly={!mayChange} {...register('caption')} />
      </Field>
      {mayChange ? (
        <div className="ml-save">
          <Button type="submit" size="sm" variant="primary" busy={save.isPending} disabled={!isDirty}>
            {save.isPending ? 'Saving…' : 'Save'}
          </Button>
          {isDirty && (
            <Button size="sm" variant="ghost" onClick={() => reset()}>
              Cancel
            </Button>
          )}
        </div>
      ) : (
        <p className="ui-help">You can use this file, but only change files you uploaded.</p>
      )}

      <dl className="ml-facts">
        <dt>Type</dt>
        <dd>{typeLabel(item)}</dd>
        <dt>Size</dt>
        <dd className="ui-num">{formatBytes(item.size)}</dd>
        {dimensions(item) && (
          <>
            <dt>Dimensions</dt>
            <dd className="ui-num">{dimensions(item)}</dd>
          </>
        )}
        <dt>Uploaded</dt>
        <dd>
          {formatShortDate(item.created_at)}
          {item.uploaded_by_name ? ` by ${item.uploaded_by_name}` : ''}
        </dd>
      </dl>

      <Usage usage={usage} failed={usageFailed} />

      <div className="ml-actions">
        <Button size="sm" onClick={() => copyAddress(item.url)}>
          <Copy size={14} className="ui-icon" aria-hidden />
          Copy address
        </Button>
        <a className="ui-btn ui-btn-sm" href={item.url} download={item.filename}>
          <Download size={14} className="ui-icon" aria-hidden />
          Download
        </a>
        {mayChange && (
          <>
            <Button size="sm" busy={replace.isPending} onClick={() => fileInput.current?.click()}>
              <RefreshCw size={14} className="ui-icon" aria-hidden />
              {replace.isPending ? 'Replacing…' : 'Replace file'}
            </Button>
            <input
              ref={fileInput}
              type="file"
              accept={item.mime}
              className="ui-sr"
              tabIndex={-1}
              aria-hidden="true"
              onChange={(e) => {
                const file = e.currentTarget.files?.[0];
                e.currentTarget.value = '';
                if (file) replace.mutate(file);
              }}
            />
            <DeleteFile item={item} usage={usage} onDeleted={onDeleted} />
          </>
        )}
      </div>
      {replace.isError && (
        <p role="alert" className="pg-alert">
          {errorText(replace.error)}
        </p>
      )}
      {replace.isSuccess && (
        <p role="status" className="ml-fallback">
          Pages show the new file once their caches refresh.
        </p>
      )}
    </form>
  );
}

function copyAddress(url: string) {
  const address = new URL(url, window.location.origin).href;
  navigator.clipboard.writeText(address).then(
    () => showToast('Address copied'),
    () => showToast("Couldn't copy the address"),
  );
}

// Click or drag on the image to place the point; arrow keys move it.
function FocalPicker({ src, value, onChange }: { src: string; value: FocalPoint; onChange: (point: FocalPoint) => void }) {
  const box = useRef<HTMLDivElement>(null);
  const [dragging, setDragging] = useState(false);
  const place = (e: PointerEvent<HTMLDivElement>) => {
    const rect = e.currentTarget.getBoundingClientRect();
    onChange(focalFromPointer(rect, e.clientX, e.clientY));
  };
  const position = `${Math.round(value.x * 100)}% ${Math.round(value.y * 100)}%`;
  return (
    <div className="ml-focal">
      <div className="ml-preview">
        <div
          ref={box}
          className="ml-focal-box"
          role="slider"
          tabIndex={0}
          aria-label="Focal point"
          aria-valuetext={focalText(value)}
          aria-valuenow={Math.round(value.x * 100)}
          aria-valuemin={0}
          aria-valuemax={100}
          onPointerDown={(e) => {
            e.currentTarget.setPointerCapture(e.pointerId);
            setDragging(true);
            place(e);
          }}
          onPointerMove={(e) => dragging && place(e)}
          onPointerUp={() => setDragging(false)}
          onPointerCancel={() => setDragging(false)}
          onKeyDown={(e: KeyboardEvent<HTMLDivElement>) => {
            const next = focalFromKey(value, e.key, e.shiftKey);
            if (!next) return;
            e.preventDefault();
            onChange(next);
          }}
        >
          <img src={src} alt="" draggable={false} />
          <span className="ml-focal-dot" style={{ left: `${value.x * 100}%`, top: `${value.y * 100}%` }} aria-hidden />
        </div>
      </div>
      <div className="ml-focal-row">
        <span className="ml-focal-help">
          <Crosshair size={14} className="ui-icon" aria-hidden />
          Click the part of the picture that must stay in view when a theme crops it.
        </span>
        {!isCentre(value) && (
          <Button size="sm" variant="ghost" onClick={() => onChange({ x: 0.5, y: 0.5 })}>
            Centre
          </Button>
        )}
      </div>
      <div className="ml-crops" aria-label="How crops look">
        <figure>
          <img src={src} alt="" style={{ objectPosition: position }} className="ml-crop-wide" />
          <figcaption>Wide</figcaption>
        </figure>
        <figure>
          <img src={src} alt="" style={{ objectPosition: position }} className="ml-crop-square" />
          <figcaption>Square</figcaption>
        </figure>
        <figure>
          <img src={src} alt="" style={{ objectPosition: position }} className="ml-crop-tall" />
          <figcaption>Tall</figcaption>
        </figure>
      </div>
    </div>
  );
}

function Usage({ usage, failed }: { usage: MediaUsage | undefined; failed: boolean }) {
  if (!usage) return <p className="ml-usage-h">{failed ? "Couldn't check where this file is used." : 'Checking where this file is used…'}</p>;
  const uses = usage.data;
  return (
    <section className="ml-usage" aria-label="Where this file is used">
      <h3 className="ml-usage-h">{usageSummary(uses.length + usage.hidden + usage.themes.length + usage.settings.length)}</h3>
      {uses.length > 0 && (
        <ul>
          {uses.map((u) => (
            <li key={`${u.entry_id}-${u.slot}`}>
              <Link to="/entries/$id" params={{ id: u.entry_id }} className="ml-use-title">
                {u.title || 'Untitled'}
              </Link>
              <span className="ml-use-slot">{slotLabel(u.slot)}</span>
              <span className={statusStage[u.status]}>{statusWord[u.status]}</span>
            </li>
          ))}
        </ul>
      )}
      {usage.hidden > 0 && <p className="ml-use-slot">{usage.hidden === 1 ? '1 entry' : `${usage.hidden} entries`} you can't open also use it.</p>}
      {usage.themes.length > 0 && <p className="ml-use-slot">{themeUses(usage)}</p>}
      {usage.settings.length > 0 && <p className="ml-use-slot">{settingsUses(usage)}</p>}
    </section>
  );
}

function DeleteFile({ item, usage, onDeleted }: { item: MediaDetail; usage: MediaUsage | undefined; onDeleted: () => void }) {
  const queryClient = useQueryClient();
  const [open, setOpen] = useState(false);
  const remove = useMutation({
    mutationFn: () => deleteMedia(item.id),
    onSuccess: () => {
      setOpen(false);
      queryClient.removeQueries({ queryKey: mediaKeys.detail(item.id) });
      void queryClient.invalidateQueries({ queryKey: mediaKeys.lists() });
      showToast(`Deleted ${item.filename}`);
      onDeleted();
    },
  });
  return (
    <Dialog
      open={open}
      onOpenChange={setOpen}
      size="sm"
      trigger={
        <Button size="sm" variant="ghost" className="ml-delete">
          <Trash2 size={14} className="ui-icon" aria-hidden />
          Delete
        </Button>
      }
      title={`Delete ${item.filename}?`}
      description={deleteWarning(usage)}
      footer={
        <>
          <DialogClose>
            <Button size="sm">Cancel</Button>
          </DialogClose>
          <Button size="sm" variant="danger" busy={remove.isPending} onClick={() => remove.mutate()}>
            Delete file
          </Button>
        </>
      }
    />
  );
}

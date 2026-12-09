import { keepPreviousData, noop, useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { createFileRoute, Link } from '@tanstack/react-router';
import { type DragEvent, useRef, useState } from 'react';
import { z } from 'zod';
import { ApiError } from '../../api';
import { runLimited } from '../../bulk';
import { Dialog } from '../../editor/Dialog';
import { type Media, MEDIA_ACCEPT, MEDIA_PAGE_SIZE, mediaKeys, mediaListQuery, updateAlt, uploadMedia } from '../../media';
import { showToast } from '../../toast';

const MediaSearch = z.object({
  page: z.number().int().positive().default(1).catch(1),
  q: z.string().min(1).optional().catch(undefined),
});

export const Route = createFileRoute('/_app/media')({
  validateSearch: MediaSearch,
  loaderDeps: ({ search }) => search,
  loader: ({ context, deps }) => {
    void context.queryClient.query(mediaListQuery(deps)).catch(noop);
  },
  component: MediaPage,
});

const UPLOAD_LIMIT = 3;
const ALT_MAX = 1000;

function hasFiles(e: DragEvent) {
  return e.dataTransfer.types.includes('Files');
}

function MediaPage() {
  const search = Route.useSearch();
  const navigate = Route.useNavigate();
  const queryClient = useQueryClient();
  const { data, isPending, error, isPlaceholderData } = useQuery({ ...mediaListQuery(search), placeholderData: keepPreviousData });
  const [dragging, setDragging] = useState(false);
  const [uploading, setUploading] = useState(0);
  const [editing, setEditing] = useState<Media | null>(null);
  const fileInput = useRef<HTMLInputElement>(null);

  async function upload(files: File[]) {
    if (files.length === 0) return;
    setUploading((n) => n + files.length);
    const failed = await runLimited(files, UPLOAD_LIMIT, async (file) => {
      try {
        await uploadMedia(file);
      } catch (err) {
        showToast(`Could not upload ${file.name}: ${err instanceof Error ? err.message : 'unknown error'}`);
        throw err;
      } finally {
        setUploading((n) => n - 1);
      }
    });
    if (failed.length < files.length) {
      showToast(`Uploaded ${files.length - failed.length} of ${files.length} files.`);
      void queryClient.invalidateQueries({ queryKey: mediaKeys.lists() });
    }
  }

  const items = data ?? [];

  return (
    <section
      className="media-library"
      data-dragging={dragging}
      onDragOver={(e) => {
        if (!hasFiles(e)) return;
        e.preventDefault();
        setDragging(true);
      }}
      onDragLeave={(e) => {
        const next = e.relatedTarget;
        if (!(next instanceof Node && e.currentTarget.contains(next))) setDragging(false);
      }}
      onDrop={(e) => {
        if (!hasFiles(e)) return;
        e.preventDefault();
        setDragging(false);
        void upload([...e.dataTransfer.files]);
      }}
    >
      <h1>Media</h1>
      <div className="media-toolbar">
        <form className="filters" role="search" aria-label="Search media" onSubmit={(e) => e.preventDefault()}>
          <label>
            Search
            <input
              type="search"
              placeholder="File name, alt text or caption"
              defaultValue={search.q ?? ''}
              key={search.q ?? ''}
              onKeyDown={(e) => {
                if (e.key === 'Enter') void navigate({ search: { page: 1, q: e.currentTarget.value.trim() || undefined } });
              }}
              onBlur={(e) => {
                const q = e.currentTarget.value.trim() || undefined;
                if (q !== search.q) void navigate({ search: { page: 1, q } });
              }}
            />
          </label>
        </form>
        <button type="button" onClick={() => fileInput.current?.click()}>
          Upload files
        </button>
        <input
          ref={fileInput}
          type="file"
          multiple
          accept={MEDIA_ACCEPT}
          className="visually-hidden"
          tabIndex={-1}
          aria-hidden="true"
          onChange={(e) => {
            void upload([...(e.currentTarget.files ?? [])]);
            e.currentTarget.value = '';
          }}
        />
        {uploading > 0 && <span aria-live="polite">Uploading {uploading}…</span>}
      </div>
      <p className="hint">Drop images or PDFs anywhere on this page to upload them.</p>

      {isPending ? (
        <p>Loading…</p>
      ) : error ? (
        <p role="alert">
          {error instanceof ApiError && error.status === 403 ? 'Your role cannot manage media.' : 'Could not load media.'}
        </p>
      ) : items.length === 0 ? (
        <p>{search.q ? 'No media match.' : 'No media yet. Drop files here to upload them.'}</p>
      ) : (
        <ul className="media-grid" aria-busy={isPlaceholderData}>
          {items.map((m) => (
            <li key={m.id}>
              <button type="button" className="media-tile" onClick={() => setEditing(m)} aria-label={`Edit alt text for ${m.filename}`}>
                {m.mime.startsWith('image/') ? (
                  <img src={m.url} alt="" loading="lazy" width={m.width ?? undefined} height={m.height ?? undefined} />
                ) : (
                  <span className="media-file">{m.mime === 'application/pdf' ? 'PDF' : m.mime}</span>
                )}
              </button>
              <div className="media-name" title={m.filename}>
                {m.filename}
              </div>
              {m.alt ? <div className="hint media-alt">{m.alt}</div> : <div className="media-missing">No alt text</div>}
            </li>
          ))}
        </ul>
      )}

      <nav className="pager" aria-label="Pages">
        <Link from={Route.fullPath} to="." search={(prev) => ({ ...prev, page: prev.page - 1 })} disabled={search.page === 1}>
          Previous
        </Link>
        <span>Page {search.page}</span>
        <Link
          from={Route.fullPath}
          to="."
          search={(prev) => ({ ...prev, page: prev.page + 1 })}
          disabled={isPlaceholderData || !data || data.length < MEDIA_PAGE_SIZE}
        >
          Next
        </Link>
      </nav>

      <Dialog open={editing !== null} title="Alt text" onClose={() => setEditing(null)}>
        {editing && <AltForm key={editing.id} item={editing} onDone={() => setEditing(null)} />}
      </Dialog>
    </section>
  );
}

function AltForm({ item, onDone }: { item: Media; onDone: () => void }) {
  const queryClient = useQueryClient();
  const [alt, setAlt] = useState(item.alt);
  const save = useMutation({
    mutationFn: () => updateAlt(item.id, alt.trim()),
    meta: { errorToast: false },
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: mediaKeys.lists() });
      onDone();
    },
  });
  return (
    <form
      onSubmit={(e) => {
        e.preventDefault();
        save.mutate();
      }}
    >
      {item.mime.startsWith('image/') && <img className="media-preview" src={item.url} alt="" />}
      <p className="hint">{item.filename}</p>
      <label className="label" htmlFor="media-alt">
        Describe the image for people who cannot see it
      </label>
      <textarea
        id="media-alt"
        rows={3}
        maxLength={ALT_MAX}
        value={alt}
        aria-invalid={save.isError}
        aria-describedby="media-alt-error"
        onChange={(e) => setAlt(e.target.value)}
      />
      <span className="counter">
        {alt.length}/{ALT_MAX}
      </span>
      <p id="media-alt-error" className="form-error" role="alert">
        {save.error?.message ?? ''}
      </p>
      <div className="dialog-actions">
        <button type="submit" disabled={save.isPending}>
          Save
        </button>
        <button type="button" className="secondary" onClick={onDone}>
          Cancel
        </button>
      </div>
    </form>
  );
}

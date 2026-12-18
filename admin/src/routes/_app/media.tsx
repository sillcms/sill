import { keepPreviousData, useQuery, useQueryClient } from '@tanstack/react-query';
import { createFileRoute } from '@tanstack/react-router';
import { Check, FileText, ImageOff, LayoutGrid, List, Plus, Search, TriangleAlert, Upload, UploadCloud } from 'lucide-react';
import { type DragEvent, useRef, useState } from 'react';
import { z } from 'zod';
import { ApiError } from '../../api';
import { runLimited } from '../../bulk';
import {
  MEDIA_ACCEPT,
  MEDIA_PAGE_SIZE,
  type MediaFilters,
  type MediaListItem,
  mediaKeys,
  mediaListQuery,
  previewURL,
  uploadMedia,
} from '../../media';
import { MediaDetails } from '../../media-details';
import {
  isImage,
  libraryTotals,
  objectPosition,
  tileMeta,
  type UploadState,
  typeLabel,
  uploadProgress,
  usedInLabel,
} from '../../media-library';
import '../../media-library.css';
import { PageAction, useContentLanguage } from '../../shell/Shell';
import { FilterPill } from '../../ui/Badge';
import { Button } from '../../ui/Button';
import { cx } from '../../ui/cx';
import { Menu, MenuRadioGroup, MenuRadioItem } from '../../ui/Menu';
import { Pagination, Table } from '../../ui/Table';

const MediaSearch = z.object({
  page: z.number().int().positive().default(1).catch(1),
  q: z.string().min(1).optional().catch(undefined),
  type: z.enum(['image', 'document']).optional().catch(undefined),
  alt: z.literal('missing').optional().catch(undefined),
  used: z.literal('no').optional().catch(undefined),
  sort: z.enum(['oldest', 'name', 'size']).optional().catch(undefined),
  view: z.literal('list').optional().catch(undefined),
  file: z.string().uuid().optional().catch(undefined),
});
type Search = z.infer<typeof MediaSearch>;

export const Route = createFileRoute('/_app/media')({
  validateSearch: MediaSearch,
  component: MediaPage,
});

const UPLOAD_LIMIT = 3;
const TYPE_WORDS = { image: 'Images', document: 'Documents' } as const;
const SORT_WORDS = { newest: 'Newest first', oldest: 'Oldest first', name: 'File name', size: 'Largest first' } as const;

function hasFiles(e: DragEvent) {
  return e.dataTransfer.types.includes('Files');
}

function listFilters(search: Search, lang: string | undefined): MediaFilters {
  return {
    page: search.page,
    q: search.q,
    type: search.type,
    missingAlt: search.alt === 'missing',
    unused: search.used === 'no',
    sort: search.sort,
    lang,
  };
}

function MediaPage() {
  const search = Route.useSearch();
  const navigate = Route.useNavigate();
  const queryClient = useQueryClient();
  const lang = useContentLanguage();
  const filters = listFilters(search, lang);
  const list = useQuery({ ...mediaListQuery(filters), placeholderData: keepPreviousData, enabled: lang !== undefined });
  const [dragging, setDragging] = useState(false);
  const [uploads, setUploads] = useState<UploadState[]>([]);
  const fileInput = useRef<HTMLInputElement>(null);
  const filtered = Boolean(search.q || search.type || search.alt || search.used);

  const setSearch = (next: Partial<Search>) =>
    void navigate({ search: (prev) => ({ ...prev, page: 1, ...next }), replace: next.file !== undefined });

  async function upload(files: File[]) {
    if (files.length === 0) return;
    const start = uploads.filter((u) => u.status === 'uploading' || u.status === 'waiting').length ? uploads : [];
    const offset = start.length;
    setUploads([...start, ...files.map((f) => ({ name: f.name, status: 'waiting' as const }))]);
    const mark = (i: number, state: Partial<UploadState>) =>
      setUploads((all) => all.map((u, j) => (j === offset + i ? { ...u, ...state } : u)));
    const failed = await runLimited(
      files.map((file, i) => ({ file, i })),
      UPLOAD_LIMIT,
      async ({ file, i }) => {
        mark(i, { status: 'uploading' });
        try {
          await uploadMedia(file);
          mark(i, { status: 'done' });
        } catch (err) {
          mark(i, { status: 'failed', error: err instanceof Error ? err.message : 'Could not upload' });
          throw err;
        }
      },
    );
    if (failed.length < files.length) void queryClient.invalidateQueries({ queryKey: mediaKeys.lists() });
  }

  const pickFiles = () => fileInput.current?.click();
  const page = list.data;
  const items = page?.data ?? [];

  return (
    <section
      className={cx('ml', search.file && 'ml-open')}
      data-dragging={dragging || undefined}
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
      <PageAction>
        <Button variant="primary" className="ml-upload" onClick={pickFiles}>
          <Upload size={16} className="ui-icon" aria-hidden />
          <span className="ml-upload-word">Upload</span>
        </Button>
      </PageAction>
      <input
        ref={fileInput}
        type="file"
        multiple
        accept={MEDIA_ACCEPT}
        className="ui-sr"
        tabIndex={-1}
        aria-hidden="true"
        onChange={(e) => {
          void upload([...(e.currentTarget.files ?? [])]);
          e.currentTarget.value = '';
        }}
      />

      <div className="ml-main">
        <header className="ml-ph">
          <h1>Media</h1>
          <p>
            {page ? `${libraryTotals(page.total, page.total_bytes)} · ` : ''}
            Drag files anywhere on this page to upload them.
          </p>
        </header>

        <div className="ml-bar">
          <form className="ml-search" role="search" aria-label="Search media" onSubmit={(e) => e.preventDefault()}>
            <Search size={16} className="ui-icon" aria-hidden />
            <input
              type="search"
              aria-label="Search media"
              placeholder="Search by file name or alt text"
              defaultValue={search.q ?? ''}
              key={search.q ?? ''}
              onKeyDown={(e) => {
                if (e.key === 'Enter') setSearch({ q: e.currentTarget.value.trim() || undefined });
              }}
              onBlur={(e) => {
                const q = e.currentTarget.value.trim() || undefined;
                if (q !== search.q) setSearch({ q });
              }}
            />
          </form>
          <div className="ml-pills">
            <Menu label="Type" trigger={<FilterPill label="Type" {...(search.type && { value: TYPE_WORDS[search.type] })} />}>
              <MenuRadioGroup
                label="Type"
                value={search.type ?? 'all'}
                onValueChange={(v) => setSearch({ type: v === 'image' || v === 'document' ? v : undefined })}
              >
                <MenuRadioItem value="all">All files</MenuRadioItem>
                <MenuRadioItem value="image">Images</MenuRadioItem>
                <MenuRadioItem value="document">Documents</MenuRadioItem>
              </MenuRadioGroup>
            </Menu>
            <button
              type="button"
              className={cx('ui-fpill', search.alt === 'missing' && 'ui-fpill-on')}
              aria-pressed={search.alt === 'missing'}
              onClick={() => setSearch({ alt: search.alt === 'missing' ? undefined : 'missing' })}
            >
              {search.alt === 'missing' ? (
                <Check size={13} className="ui-icon" aria-hidden />
              ) : (
                <Plus size={13} className="ui-icon" aria-hidden />
              )}
              Missing alt text
            </button>
            <button
              type="button"
              className={cx('ui-fpill', search.used === 'no' && 'ui-fpill-on')}
              aria-pressed={search.used === 'no'}
              onClick={() => setSearch({ used: search.used === 'no' ? undefined : 'no' })}
            >
              {search.used === 'no' ? (
                <Check size={13} className="ui-icon" aria-hidden />
              ) : (
                <Plus size={13} className="ui-icon" aria-hidden />
              )}
              Unused
            </button>
            <Menu
              label="Sort"
              trigger={<FilterPill label="Sort" {...(search.sort && { value: SORT_WORDS[search.sort] })} />}
            >
              <MenuRadioGroup
                label="Sort by"
                value={search.sort ?? 'newest'}
                onValueChange={(v) => setSearch({ sort: v === 'oldest' || v === 'name' || v === 'size' ? v : undefined })}
              >
                {Object.entries(SORT_WORDS).map(([value, words]) => (
                  <MenuRadioItem key={value} value={value}>
                    {words}
                  </MenuRadioItem>
                ))}
              </MenuRadioGroup>
            </Menu>
          </div>
          <div className="ml-views" role="group" aria-label="View">
            <button
              type="button"
              className={cx('ui-fpill', !search.view && 'ui-fpill-on')}
              aria-pressed={!search.view}
              aria-label="Grid"
              onClick={() => void navigate({ search: (prev) => ({ ...prev, view: undefined }), replace: true })}
            >
              <LayoutGrid size={14} className="ui-icon" aria-hidden />
            </button>
            <button
              type="button"
              className={cx('ui-fpill', search.view === 'list' && 'ui-fpill-on')}
              aria-pressed={search.view === 'list'}
              aria-label="List"
              onClick={() => void navigate({ search: (prev) => ({ ...prev, view: 'list' }), replace: true })}
            >
              <List size={14} className="ui-icon" aria-hidden />
            </button>
          </div>
        </div>
        <p className="ui-sr" role="status">
          {page ? `Sorted by ${SORT_WORDS[search.sort ?? 'newest'].toLowerCase()}, ${page.total} ${page.total === 1 ? 'file' : 'files'}` : ''}
        </p>

        {uploads.length > 0 && <UploadPanel uploads={uploads} onClose={() => setUploads([])} />}

        {list.isPending ? (
          <ul className="ml-grid" aria-label="Loading media" aria-busy="true">
            {Array.from({ length: 12 }, (_, i) => (
              <li key={i} className="ml-tile ml-skel">
                <span className="ml-thumb" />
                <span className="ml-skel-line" />
                <span className="ml-skel-line ml-skel-short" />
              </li>
            ))}
          </ul>
        ) : list.error ? (
          <div className="ml-state" role="alert">
            <ImageOff size={20} className="ui-icon" aria-hidden />
            <h2>{list.error instanceof ApiError && list.error.status === 403 ? 'Your role cannot manage media' : "Couldn't load media"}</h2>
            <Button onClick={() => void list.refetch()}>Try again</Button>
          </div>
        ) : items.length === 0 ? (
          filtered ? (
            <div className="ml-state">
              <Search size={20} className="ui-icon" aria-hidden />
              <h2>No files match</h2>
              <p>Search looks at file names, and at alt text and captions in the content language.</p>
              <Button onClick={() => setSearch({ q: undefined, type: undefined, alt: undefined, used: undefined })}>Clear filters</Button>
            </div>
          ) : (
            <button type="button" className="ml-drop" onClick={pickFiles}>
              <UploadCloud size={20} className="ui-icon" aria-hidden />
              <strong>No files yet</strong>
              <span>Drop images or PDFs here, or choose files to upload.</span>
            </button>
          )
        ) : search.view === 'list' ? (
          <FileList items={items} busy={list.isPlaceholderData} selected={search.file} onOpen={(id) => setSearch({ file: id, page: search.page })} />
        ) : (
          <ul className="ml-grid" aria-label="Files" aria-busy={list.isPlaceholderData}>
            {items.map((m) => (
              <Tile key={m.id} item={m} selected={m.id === search.file} onOpen={() => setSearch({ file: m.id, page: search.page })} />
            ))}
          </ul>
        )}

        {page && page.total > MEDIA_PAGE_SIZE && (
          <Pagination
            page={search.page}
            perPage={MEDIA_PAGE_SIZE}
            total={page.total}
            onPageChange={(p) => void navigate({ search: (prev) => ({ ...prev, page: p }) })}
          />
        )}
      </div>

      {search.file && lang && (
        <MediaDetails
          key={search.file}
          id={search.file}
          lang={lang}
          onClose={() => void navigate({ search: (prev) => ({ ...prev, file: undefined }), replace: true })}
        />
      )}

      {dragging && (
        <div className="ml-dropping" aria-hidden>
          <UploadCloud size={24} className="ui-icon" />
          Drop to upload
        </div>
      )}
    </section>
  );
}

function FileList({
  items,
  busy,
  selected,
  onOpen,
}: {
  items: MediaListItem[];
  busy: boolean;
  selected: string | undefined;
  onOpen: (id: string) => void;
}) {
  return (
    <div className="ml-list" aria-busy={busy}>
      <Table label="Files">
        <thead>
          <tr>
            <th scope="col">File</th>
            <th scope="col">Used in</th>
          </tr>
        </thead>
        <tbody>
          {items.map((m) => (
            <tr key={m.id} {...(m.id === selected && { 'aria-selected': true })}>
              <th scope="row">
                <button type="button" className="ml-list-file" onClick={() => onOpen(m.id)} aria-label={`${m.filename}, show details`}>
                  <span className="ml-list-thumb">
                    {isImage(m) ? (
                      <img src={previewURL(m)} alt="" loading="lazy" style={{ objectPosition: objectPosition(m) }} />
                    ) : (
                      <FileText size={16} className="ui-icon" aria-hidden />
                    )}
                  </span>
                  <span className="ml-list-text">
                    <span className="ml-name" title={m.filename}>
                      {m.filename}
                    </span>
                    <span className="ml-meta ui-num">{tileMeta(m)}</span>
                  </span>
                </button>
              </th>
              <td className={cx('ml-list-use', m.use_count === 0 && 'ml-list-unused')}>{usedInLabel(m.use_count)}</td>
            </tr>
          ))}
        </tbody>
      </Table>
    </div>
  );
}

function Tile({ item, selected, onOpen }: { item: MediaListItem; selected: boolean; onOpen: () => void }) {
  return (
    <li className={cx('ml-tile', selected && 'ml-tile-on')}>
      <button type="button" className="ml-thumb" onClick={onOpen} aria-label={`${item.filename}, show details`} aria-pressed={selected}>
        {isImage(item) ? (
          <img src={previewURL(item)} alt="" loading="lazy" style={{ objectPosition: objectPosition(item) }} />
        ) : (
          <span className="ml-doc">
            <FileText size={20} className="ui-icon" aria-hidden />
            {typeLabel(item)}
          </span>
        )}
        {isImage(item) && !item.alt && (
          <span className="ui-badge ui-badge-warn ml-noalt">
            <TriangleAlert size={12} className="ui-icon" aria-hidden />
            No alt text
          </span>
        )}
      </button>
      <span className="ml-name" title={item.filename}>
        {item.filename}
      </span>
      <span className="ml-meta ui-num">{tileMeta(item)}</span>
    </li>
  );
}

function UploadPanel({ uploads, onClose }: { uploads: UploadState[]; onClose: () => void }) {
  const progress = uploadProgress(uploads);
  const finished = progress.done + progress.failed === progress.total;
  return (
    <section className="ml-uploads" aria-label="Uploads">
      <div className="ml-uploads-h">
        <strong aria-live="polite">
          {finished
            ? `Uploaded ${progress.done} of ${progress.total} ${progress.total === 1 ? 'file' : 'files'}`
            : `Uploading ${progress.done + progress.failed + 1} of ${progress.total}`}
        </strong>
        {finished && (
          <Button size="sm" variant="ghost" onClick={onClose}>
            Done
          </Button>
        )}
      </div>
      <div
        className="ml-bar-track"
        role="progressbar"
        aria-label="Upload progress"
        aria-valuemin={0}
        aria-valuemax={100}
        aria-valuenow={progress.percent}
      >
        <span className="ml-bar-fill" style={{ inlineSize: `${progress.percent}%` }} />
      </div>
      <ul className="ml-uploads-list">
        {uploads.map((u, i) => (
          <li key={`${u.name}-${i}`} data-status={u.status}>
            <span className="ml-name">{u.name}</span>
            <span className="ml-up-status">
              {u.status === 'failed' ? u.error : u.status === 'done' ? 'Uploaded' : u.status === 'uploading' ? 'Uploading…' : 'Waiting'}
            </span>
          </li>
        ))}
      </ul>
    </section>
  );
}

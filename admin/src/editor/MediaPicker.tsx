import { useInfiniteQuery, useQuery } from '@tanstack/react-query';
import { FileText } from 'lucide-react';
import { useEffect, useRef, useState } from 'react';
import { isRefused } from '../refused';
import { type Media, type MediaFolder, type MediaFolderPage, mediaFoldersQuery, mediaPagesQuery } from '../media';
import { isImage, typeLabel } from '../media-library';
import { Button } from '../ui/Button';
import { Dialog, DialogClose } from '../ui/Overlay';
import { focusCurrentCrumb } from './picker-focus';

type Crumb = Pick<MediaFolder, 'id' | 'name'>;

const IMAGES = ['image/*'];

// Picks one uploaded file, an image unless `accept` names other types.
// Uploading stays on the Media screen.
export function MediaPicker({
  open,
  onOpenChange,
  title,
  accept = IMAGES,
  onPick,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  title: string;
  // Full types or families, as in a media field's allowed_mime_types; empty takes any file.
  accept?: readonly string[] | undefined;
  onPick: (media: Media) => void;
}) {
  const [q, setQ] = useState('');
  // The open folder is the last crumb; an empty path is "All files", which
  // lists images from every folder.
  const [path, setPath] = useState<Crumb[]>([]);
  const current = path.at(-1);
  const list = useInfiniteQuery({
    ...mediaPagesQuery({ q: q.trim() || undefined, folderId: current?.id, mime: accept }),
    enabled: open,
  });
  const folders = useQuery({ ...mediaFoldersQuery(current?.id ?? null), enabled: open });
  const files = list.data?.pages.flatMap((page) => page.data) ?? [];
  // Load more goes away with the last page, so focus moves on to the first
  // file it added, unless the focus left the button or the picker closed first.
  const grid = useRef<HTMLUListElement>(null);
  const addedFrom = useRef(0);
  useEffect(() => {
    if (!open) addedFrom.current = 0;
    if (addedFrom.current === 0 || files.length <= addedFrom.current) return;
    grid.current?.children[addedFrom.current]?.querySelector('button')?.focus();
    addedFrom.current = 0;
  }, [open, files.length]);
  const noun = accept.length > 0 && accept.every((mime) => mime.startsWith('image/')) ? 'images' : 'files';

  return (
    <Dialog
      open={open}
      onOpenChange={onOpenChange}
      size="lg"
      title={title}
      description={`${noun === 'images' ? 'Images' : 'Files'} uploaded on the Media screen.`}
      footer={
        <DialogClose>
          <Button>Cancel</Button>
        </DialogClose>
      }
    >
      <FolderNav
        path={path}
        folders={folders}
        onOpen={(next) => {
          addedFrom.current = 0;
          setPath(next);
        }}
      />
      {/* Not the kit's Input: inside a form row that one takes the row's label and error. */}
      <input
        className="ui-inp"
        aria-label={current ? `Search ${current.name}` : 'Search media'}
        placeholder="Search file name"
        value={q}
        onChange={(e) => {
          addedFrom.current = 0;
          setQ(e.target.value);
        }}
      />
      {list.isPending ? (
        <p className="ed-muted">Loading…</p>
      ) : list.isError && (!list.isFetchNextPageError || isRefused(list.error)) ? (
        <p role="alert" className="ed-muted">
          Could not load media.
        </p>
      ) : files.length === 0 ? (
        <p className="ed-muted">
          {q ? `No ${noun} match.` : current ? `No ${noun} in this folder.` : `No ${noun} yet. Upload them on the Media screen.`}
        </p>
      ) : (
        <>
          <ul ref={grid} className="ed-media-grid">
            {files.map((m) => (
              <li key={m.id}>
                <button
                  type="button"
                  className="ed-media-item"
                  onClick={() => {
                    onPick(m);
                    onOpenChange(false);
                  }}
                >
                  {isImage(m) ? (
                    <img src={m.url} alt="" loading="lazy" />
                  ) : (
                    <span className="ed-media-file">
                      <FileText size={24} aria-hidden />
                      {typeLabel(m)}
                    </span>
                  )}
                  <span>{m.filename}</span>
                </button>
              </li>
            ))}
          </ul>
          {list.hasNextPage && (
            <Button
              aria-disabled={list.isFetchingNextPage}
              onFocus={() => {
                if (list.isFetchingNextPage) addedFrom.current = files.length;
              }}
              onBlur={(e) => {
                // Leaving the window blurs the button too, but it stays the active element.
                if (document.activeElement !== e.currentTarget) addedFrom.current = 0;
              }}
              onClick={(e) => {
                if (list.isFetchingNextPage) return;
                // Safari leaves a clicked button without focus.
                e.currentTarget.focus();
                addedFrom.current = files.length;
                void list.fetchNextPage();
              }}
            >
              {list.isFetchingNextPage ? 'Loading…' : list.isFetchNextPageError ? 'Could not load more. Try again' : 'Load more'} (
              {list.data?.pages.at(-1)?.remaining ?? 0} left)
            </Button>
          )}
        </>
      )}
    </Dialog>
  );
}

type FolderState = { isPending: boolean; isError: boolean; data?: MediaFolderPage | undefined };

// FolderNav shows the path to the open folder and the folders inside it.
export function FolderNav({
  path,
  folders,
  onOpen,
}: {
  path: Crumb[];
  folders: FolderState;
  onOpen: (path: Crumb[]) => void;
}) {
  const current = path.at(-1);
  const nav = useRef<HTMLElement>(null);
  const navigated = useRef(false);
  // The status region must be painted empty before its text arrives, or screen
  // readers skip the announcement on the picker's first open. An effect alone
  // runs before the first paint after a click, so the text waits a moment.
  const [mounted, setMounted] = useState(false);
  useEffect(() => {
    const t = setTimeout(() => setMounted(true), 100);
    return () => clearTimeout(t);
  }, []);
  useEffect(() => {
    if (navigated.current) focusCurrentCrumb(nav.current);
    navigated.current = false;
  }, [path]);
  const open = (next: Crumb[]) => {
    navigated.current = true;
    onOpen(next);
  };
  const subfolders = folders.data?.data ?? [];
  return (
    <>
      <nav ref={nav} aria-label="Folder path" className="ed-picker-crumbs">
        <ol>
          <li>
            <button type="button" aria-current={path.length === 0 ? 'location' : undefined} onClick={() => open([])}>
              All files
            </button>
          </li>
          {path.map((crumb, i) => (
            <li key={crumb.id}>
              <button
                type="button"
                aria-current={i === path.length - 1 ? 'location' : undefined}
                onClick={() => open(path.slice(0, i + 1))}
              >
                {crumb.name}
              </button>
            </li>
          ))}
        </ol>
      </nav>
      <p role="status" className="visually-hidden">
        {mounted && folders.isPending ? 'Loading folders…' : ''}
      </p>
      {folders.isPending ? (
        <p className="ed-muted" aria-hidden="true">
          Loading folders…
        </p>
      ) : folders.isError ? (
        <p role="alert" className="ed-muted">
          Could not load folders.
        </p>
      ) : (
        subfolders.length > 0 && (
          <ul className="ed-picker-folders" aria-label={current ? `Folders in ${current.name}` : 'Folders'}>
            {subfolders.map((f) => (
              <li key={f.id}>
                <button type="button" onClick={() => open([...path, { id: f.id, name: f.name }])}>
                  {f.name}
                </button>
              </li>
            ))}
          </ul>
        )
      )}
    </>
  );
}

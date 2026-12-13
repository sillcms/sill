import { useQuery } from '@tanstack/react-query';
import { useEffect, useRef, useState } from 'react';
import { type Media, type MediaFolder, type MediaFolderPage, mediaFoldersQuery, mediaListQuery } from '../media';
import { Button } from '../ui/Button';
import { Input } from '../ui/Field';
import { Dialog, DialogClose } from '../ui/Overlay';
import { focusCurrentCrumb } from './picker-focus';

type Crumb = Pick<MediaFolder, 'id' | 'name'>;

// Picks one uploaded image. Uploading stays on the Media screen.
export function MediaPicker({
  open,
  onOpenChange,
  title,
  onPick,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  title: string;
  onPick: (media: Media) => void;
}) {
  const [q, setQ] = useState('');
  // The open folder is the last crumb; an empty path is "All files", which
  // lists images from every folder.
  const [path, setPath] = useState<Crumb[]>([]);
  const current = path.at(-1);
  const list = useQuery({
    ...mediaListQuery({ page: 1, q: q.trim() || undefined, folderId: current?.id }),
    enabled: open,
  });
  const folders = useQuery({ ...mediaFoldersQuery(current?.id ?? null), enabled: open });
  const images = (list.data?.data ?? []).filter((m) => m.mime.startsWith('image/'));

  return (
    <Dialog
      open={open}
      onOpenChange={onOpenChange}
      size="lg"
      title={title}
      description="Images uploaded on the Media screen."
      footer={
        <DialogClose>
          <Button>Cancel</Button>
        </DialogClose>
      }
    >
      <FolderNav path={path} folders={folders} onOpen={setPath} />
      <Input
        aria-label={current ? `Search ${current.name}` : 'Search media'}
        placeholder="Search file name"
        value={q}
        onChange={(e) => setQ(e.target.value)}
      />
      {list.isPending ? (
        <p className="ed-muted">Loading…</p>
      ) : list.isError ? (
        <p role="alert" className="ed-muted">
          Could not load media.
        </p>
      ) : images.length === 0 ? (
        <p className="ed-muted">
          {q ? 'No images match.' : current ? 'No images in this folder.' : 'No images yet. Upload them on the Media screen.'}
        </p>
      ) : (
        <ul className="ed-media-grid">
          {images.map((m) => (
            <li key={m.id}>
              <button
                type="button"
                className="ed-media-item"
                onClick={() => {
                  onPick(m);
                  onOpenChange(false);
                }}
              >
                <img src={m.url} alt="" loading="lazy" />
                <span>{m.filename}</span>
              </button>
            </li>
          ))}
        </ul>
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

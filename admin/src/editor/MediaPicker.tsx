import { useQuery } from '@tanstack/react-query';
import { useState } from 'react';
import { type Media, mediaListQuery } from '../media';
import { Button } from '../ui/Button';
import { Input } from '../ui/Field';
import { Dialog, DialogClose } from '../ui/Overlay';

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
  const list = useQuery({ ...mediaListQuery({ page: 1, q: q.trim() || undefined }), enabled: open });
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
      <Input aria-label="Search media" placeholder="Search file name" value={q} onChange={(e) => setQ(e.target.value)} />
      {list.isPending ? (
        <p className="ed-muted">Loading…</p>
      ) : list.isError ? (
        <p role="alert" className="ed-muted">
          Could not load media.
        </p>
      ) : images.length === 0 ? (
        <p className="ed-muted">{q ? 'No images match.' : 'No images yet. Upload them on the Media screen.'}</p>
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

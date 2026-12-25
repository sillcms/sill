import { useMutation, useQueryClient } from '@tanstack/react-query';
import { useNavigate } from '@tanstack/react-router';
import { Upload } from 'lucide-react';
import { useRef } from 'react';
import { ApiError, type ApiFile, errorText } from './api';
import { useCreatedEntry } from './editor/created-entry';
import { importMarkdown } from './entries';
import { invalidateEntryWrites } from './nav';
import { showToast } from './toast';
import { Button } from './ui/Button';

export function saveFile({ file, name }: Pick<ApiFile, 'file' | 'name'>) {
  const url = URL.createObjectURL(file);
  const link = document.createElement('a');
  link.href = url;
  link.download = name;
  link.click();
  URL.revokeObjectURL(url);
}

export function exportErrorText(err: unknown): string {
  if (err instanceof ApiError && err.status === 409) return 'Another export of yours is still running. Try again when it has finished.';
  return err instanceof ApiError && err.status === 429 ? 'You exported a lot in a short time. Wait a minute and try again.' : errorText(err);
}

// Creates a draft from a Markdown file and opens it. `editing` is true while
// quick edit is open over the list, with text in it.
export function ImportMarkdown({ editing }: { editing: boolean }) {
  const input = useRef<HTMLInputElement>(null);
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const { here, sameUser, stillAt, offer } = useCreatedEntry();
  const load = useMutation({
    mutationFn: importMarkdown,
    meta: {
      errorMessage: (err) =>
        err instanceof ApiError && err.status === 413 ? 'This file is too large to import: it may be at most 1 MB.' : errorText(err),
    },
    onMutate: here,
    onSuccess: ({ data: entry, notes }, _file, from) => {
      if (!sameUser(from)) return;
      if (notes.length > 0) showToast([`Imported “${entry.title}” with changes:`, ...notes].join('\n'));
      if (stillAt(from) && !editing) void navigate({ to: '/entries/$id', params: { id: entry.id } });
      else offer(entry);
      invalidateEntryWrites(queryClient);
    },
  });
  return (
    <>
      <Button size="sm" disabled={load.isPending} onClick={() => input.current?.click()}>
        <Upload size={14} className="ui-icon" aria-hidden />
        {load.isPending ? 'Importing…' : 'Import Markdown'}
      </Button>
      <input
        ref={input}
        type="file"
        accept=".md,.markdown,text/markdown"
        className="ui-sr"
        tabIndex={-1}
        aria-hidden="true"
        onChange={(e) => {
          const file = e.currentTarget.files?.[0];
          if (file) load.mutate(file);
          // Choosing the same file again is a change too.
          e.currentTarget.value = '';
        }}
      />
    </>
  );
}

import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { type FormEvent, useState } from 'react';
import {
  createEntryView,
  deleteEntryView,
  type EntryView,
  entryViewKeys,
  entryViewsQuery,
  setDefaultEntryView,
  updateEntryView,
  type ViewConfig,
} from './entry-views';
import { showToast } from './toast';
import { Button } from './ui/Button';
import { Checkbox } from './ui/Choice';
import { Field, Input } from './ui/Field';
import { Menu, MenuGroup, MenuItem, MenuSeparator } from './ui/Menu';
import { Dialog, DialogClose } from './ui/Overlay';

type Dialogs = 'save' | 'rename' | 'delete' | undefined;

// Picks, saves and manages the named views of the entries list. `current` is
// what the list shows now, so Save view and Overwrite store exactly that.
export function EntryViewsMenu({
  activeId,
  modified,
  current,
  onOpen,
}: {
  activeId: string | undefined;
  // The filters were changed after the view opened.
  modified: boolean;
  current: ViewConfig;
  // undefined opens the list with no view: every entry, nothing filtered.
  onOpen: (view: EntryView | undefined) => void;
}) {
  const queryClient = useQueryClient();
  const views = useQuery(entryViewsQuery);
  const [dialog, setDialog] = useState<Dialogs>();
  const all = views.data?.views ?? [];
  const canSave = views.data?.canSave ?? false;
  const canShare = views.data?.canShare ?? false;
  const mine = all.filter((v) => !v.shared);
  const shared = all.filter((v) => v.shared);
  const active = all.find((v) => v.id === activeId);
  const defaultId = views.data?.defaultId ?? null;
  const changed = () => queryClient.invalidateQueries({ queryKey: entryViewKeys.all });

  const save = useMutation({
    mutationFn: async ({ name, shared: share }: { name: string; shared: boolean }) => {
      if (dialog === 'rename' && active) {
        await updateEntryView(active.id, { name, config: active.config });
        return undefined;
      }
      return createEntryView({ name, shared: share, config: current });
    },
    onSuccess: async (created, { name }) => {
      setDialog(undefined);
      await changed();
      if (created) onOpen(created);
      showToast(dialog === 'rename' ? `Renamed the view to “${name}”.` : `Saved the view “${name}”.`);
    },
  });
  const overwrite = useMutation({
    mutationFn: (view: EntryView) => updateEntryView(view.id, { name: view.name, config: current }),
    onSuccess: async (_, view) => {
      await changed();
      // Reopen it so the address carries the view alone, not the edits.
      onOpen(view);
      showToast(`Updated “${view.name}” with the current filters and columns.`);
    },
  });
  const makeDefault = useMutation({
    mutationFn: setDefaultEntryView,
    onSuccess: async (_, id) => {
      await changed();
      showToast(id ? 'This view now opens first.' : 'Entries now open with no view.');
    },
  });
  const remove = useMutation({
    mutationFn: deleteEntryView,
    onSuccess: async () => {
      setDialog(undefined);
      onOpen(undefined);
      await changed();
      showToast('Deleted the view.');
    },
  });

  function row(v: EntryView) {
    return (
      <MenuItem key={v.id} onClick={() => onOpen(v)} meta={v.id === defaultId ? 'Default' : undefined}>
        {v.name}
      </MenuItem>
    );
  }

  return (
    <>
      <Menu
        label="Views"
        trigger={
          <Button size="sm" className="el-views-btn">
            {active ? (modified ? `${active.name} (edited)` : active.name) : 'All entries'}
          </Button>
        }
      >
        <MenuItem onClick={() => onOpen(undefined)}>All entries</MenuItem>
        {mine.length > 0 && <MenuGroup label="My views">{mine.map(row)}</MenuGroup>}
        {shared.length > 0 && <MenuGroup label="Shared views">{shared.map(row)}</MenuGroup>}
        {(canSave || active?.can_edit) && <MenuSeparator />}
        {canSave && <MenuItem onClick={() => setDialog('save')}>Save view…</MenuItem>}
        {active && (
          <>
            {active.can_edit && (
              <MenuItem onClick={() => overwrite.mutate(active)}>Overwrite “{active.name}” with these</MenuItem>
            )}
            {active.can_edit && <MenuItem onClick={() => setDialog('rename')}>Rename…</MenuItem>}
            {canSave && (
              <MenuItem onClick={() => makeDefault.mutate(active.id === defaultId ? null : active.id)}>
                {active.id === defaultId ? 'Stop opening this view first' : 'Open this view first'}
              </MenuItem>
            )}
            {active.can_edit && (
              <MenuItem danger onClick={() => setDialog('delete')}>
                Delete…
              </MenuItem>
            )}
          </>
        )}
      </Menu>
      {(dialog === 'save' || dialog === 'rename') && (
        <NameDialog
          // A fresh form each time the dialog opens.
          key={dialog}
          rename={dialog === 'rename'}
          initial={dialog === 'rename' ? (active?.name ?? '') : ''}
          canShare={canShare}
          busy={save.isPending}
          onSubmit={(name, share) => save.mutate({ name, shared: share })}
          onClose={() => setDialog(undefined)}
        />
      )}
      {dialog === 'delete' && active && (
        <Dialog
          open
          onOpenChange={(open) => !open && setDialog(undefined)}
          size="sm"
          role="alertdialog"
          title={`Delete “${active.name}”?`}
          description={active.shared ? 'Everyone loses this shared view.' : 'The entries stay as they are.'}
          footer={
            <>
              <DialogClose>
                <Button variant="ghost">Cancel</Button>
              </DialogClose>
              <Button variant="danger" disabled={remove.isPending} onClick={() => remove.mutate(active.id)}>
                Delete view
              </Button>
            </>
          }
        />
      )}
    </>
  );
}

function NameDialog({
  rename,
  initial,
  canShare,
  busy,
  onSubmit,
  onClose,
}: {
  rename: boolean;
  initial: string;
  canShare: boolean;
  busy: boolean;
  onSubmit: (name: string, shared: boolean) => void;
  onClose: () => void;
}) {
  const [name, setName] = useState(initial);
  const [share, setShare] = useState(false);
  const trimmed = name.trim();
  function submit(e: FormEvent) {
    e.preventDefault();
    if (trimmed) onSubmit(trimmed, share);
  }
  return (
    <Dialog open onOpenChange={(open) => !open && onClose()} size="sm" title={rename ? 'Rename view' : 'Save view'}>
      <form className="el-views-form" onSubmit={submit}>
        <Field label="Name">
          <Input value={name} maxLength={80} autoFocus onChange={(e) => setName(e.target.value)} />
        </Field>
        {!rename && canShare && (
          <Checkbox checked={share} onCheckedChange={setShare}>
            Share with everyone
          </Checkbox>
        )}
        <div className="el-views-actions">
          <DialogClose>
            <Button variant="ghost">Cancel</Button>
          </DialogClose>
          <Button type="submit" variant="primary" disabled={busy || !trimmed}>
            {rename ? 'Rename' : 'Save view'}
          </Button>
        </div>
      </form>
    </Dialog>
  );
}

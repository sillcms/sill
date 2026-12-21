// The entry editor's Form or Visual view, remembered per user in this browser.
// A server preference would need a migration; the choice is only a layout.

export type EditorView = 'form' | 'visual';

const key = (userId: string) => `sill.editor.view.${userId}`;

export function readView(userId: string | undefined, storage: Pick<Storage, 'getItem'> = localStorage): EditorView {
  return userId && storage.getItem(key(userId)) === 'visual' ? 'visual' : 'form';
}

export function writeView(userId: string | undefined, view: EditorView, storage: Pick<Storage, 'setItem'> = localStorage) {
  if (userId) storage.setItem(key(userId), view);
}

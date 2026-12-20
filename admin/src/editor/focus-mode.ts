export const FOCUS_MODE_EVENT = 'sill:focus-mode';

export function focusModeKey(userID: string) {
  return `sill.editor.focus.${userID}`;
}

export function readFocusMode(userID: string, storage: Pick<Storage, 'getItem'> = localStorage) {
  return storage.getItem(focusModeKey(userID)) === 'on';
}

export function writeFocusMode(userID: string, enabled: boolean, storage: Pick<Storage, 'setItem' | 'removeItem'> = localStorage) {
  if (enabled) storage.setItem(focusModeKey(userID), 'on');
  else storage.removeItem(focusModeKey(userID));
}

export function wordCount(value: unknown): number {
  const text: string[] = [];
  function collect(part: unknown) {
    if (typeof part === 'string') text.push(part);
    else if (Array.isArray(part)) part.forEach(collect);
    else if (part && typeof part === 'object') Object.entries(part).forEach(([key, child]) => {
      if (key === 'text' || key === 'content' || key === 'children') collect(child);
    });
  }
  collect(value);
  return text.join(' ').trim().split(/\s+/u).filter(Boolean).length;
}

import type { UserPreferences } from '../preferences';

export const FOCUS_MODE_EVENT = 'sill:focus-mode';

type EditorKeyActions = {
  focusMode: () => boolean;
  toggleFocusMode: (enabled?: boolean) => void;
  save: () => void;
};

// The shortcut listener stays in the capture phase so Ctrl/Cmd+Shift+F works
// before a control's own binding. Escape's answer waits for a later task: a
// browser can empty the microtask queue between two listeners of one native
// key event, and a menu, dialog, page selection or editor control that owns
// the key must have prevented it before focus mode uses it.
export function installEditorKeys(actions: EditorKeyActions): () => void {
  const escapeTimers = new Set<number>();
  function shortcut(event: KeyboardEvent) {
    if ((event.ctrlKey || event.metaKey) && event.shiftKey && !event.altKey && event.key.toLowerCase() === 'f') {
      event.preventDefault();
      actions.toggleFocusMode();
    }
  }
  function keys(event: KeyboardEvent) {
    if (event.key === 'Escape' && actions.focusMode() && !focusModeEscapeOwned(event)) {
      const timer = window.setTimeout(() => {
        escapeTimers.delete(timer);
        if (event.defaultPrevented) return;
        event.preventDefault();
        actions.toggleFocusMode(false);
      }, 0);
      escapeTimers.add(timer);
      return;
    }
    if ((event.ctrlKey || event.metaKey) && !event.altKey && event.key.toLowerCase() === 's') {
      event.preventDefault();
      actions.save();
    }
  }
  window.addEventListener('keydown', shortcut, true);
  window.addEventListener('keydown', keys);
  return () => {
    for (const timer of escapeTimers) window.clearTimeout(timer);
    escapeTimers.clear();
    window.removeEventListener('keydown', shortcut, true);
    window.removeEventListener('keydown', keys);
  };
}

export function focusModeEscapeOwned(event: KeyboardEvent): boolean {
  if (event.isComposing) return true;
  if (event.target instanceof Element && event.target.closest('[role="dialog"], [role="alertdialog"], [role="menu"], [role="listbox"]') !== null) return true;
  // A handler that used the key prevented it. The body editor keeps
  // ProseMirror from preventing an Escape nothing in it used (escapeUnused).
  return event.defaultPrevented;
}

// ProseMirror prevents every Escape in the editor, used or not. The body
// editor returns this from handleDOMEvents.keydown, so ProseMirror leaves an
// unused Escape alone and focus mode can tell it from one a control handled.
export function escapeUnused(event: KeyboardEvent, controlOpen: boolean): boolean {
  return event.key === 'Escape' && !controlOpen && !event.defaultPrevented;
}

export function moveFocusForFocusMode(
  enabled: boolean,
  title: HTMLElement | null,
  toggle: HTMLElement | null,
  active: Element | null = document.activeElement,
) {
  if (enabled) {
    if (!(active instanceof Element && active.closest('.ed-main'))) title?.focus();
    return;
  }
  toggle?.focus();
}

export function withEditorFocusMode(preferences: UserPreferences, enabled: boolean): UserPreferences {
  return { ...preferences, editor_focus_mode: enabled };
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

// Writes one value at a time and, while a write is in flight, keeps only the
// newest value to send next, so the last call always ends up stored. A saved
// result is passed on only when nothing newer is waiting, so an older response
// never overwrites a newer value.
export function latestValueWriter<T>(
  write: (value: T) => Promise<T>,
  onSaved: (saved: T) => void,
): (value: T) => void {
  let pending: { value: T } | null = null;
  let running = false;
  async function drain() {
    running = true;
    try {
      while (pending !== null) {
        const { value } = pending;
        pending = null;
        try {
          const saved = await write(value);
          if (pending === null) onSaved(saved);
        } catch {
          // The write reports its own failure; a newer value still goes out.
        }
      }
    } finally {
      running = false;
    }
  }
  return (value) => {
    pending = { value };
    if (!running) void drain();
  };
}

import type { UserPreferences } from '../preferences';

export const FOCUS_MODE_EVENT = 'sill:focus-mode';

type EditorKeyActions = {
  focusMode: () => boolean;
  toggleFocusMode: (enabled?: boolean) => void;
  save: () => void;
};

// The shortcut listener stays in the capture phase so Ctrl/Cmd+Shift+F works
// before a control's own binding; Escape waits for the bubble phase so a menu,
// dialog or editor control that owns the key can handle it first.
export function installEditorKeys(actions: EditorKeyActions): () => void {
  function shortcut(event: KeyboardEvent) {
    if ((event.ctrlKey || event.metaKey) && event.shiftKey && !event.altKey && event.key.toLowerCase() === 'f') {
      event.preventDefault();
      actions.toggleFocusMode();
    }
  }
  function keys(event: KeyboardEvent) {
    if (event.key === 'Escape' && actions.focusMode() && !focusModeEscapeOwned(event)) {
      event.preventDefault();
      actions.toggleFocusMode(false);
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
    window.removeEventListener('keydown', shortcut, true);
    window.removeEventListener('keydown', keys);
  };
}

export function focusModeEscapeOwned(event: KeyboardEvent): boolean {
  if (event.isComposing) return true;
  if (event.target instanceof Element && event.target.closest('[role="dialog"], [role="alertdialog"], [role="menu"], [role="listbox"]') !== null) return true;
  if (!event.defaultPrevented) return false;
  // ProseMirror prevents Escape whether or not an editor control used it;
  // editor controls that own the key stop its propagation instead.
  return !(event.target instanceof Element && event.target.closest('.pt-editor'));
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

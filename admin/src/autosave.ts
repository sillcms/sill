import { useEffect, useRef } from 'react';

export const AUTOSAVE_DELAY = 2000;

// Saves `AUTOSAVE_DELAY` after the last change (`changes` counts them), never
// while a save is in flight (two saves race and the second is stale), and once
// more on unmount so the last seconds of typing are not lost. The unmount save
// can come while one is in flight, so `save` must queue behind it (see
// createEntrySaver). `cancel` stops both, for a screen that is about to throw
// its edits away on purpose.
export function useAutosave(enabled: boolean, dirty: boolean, saving: boolean, changes: number, save: () => void) {
  const saveRef = useRef(save);
  const cancelled = useRef(false);
  const latest = useRef({ enabled, dirty });
  useEffect(() => {
    saveRef.current = save;
    latest.current = { enabled, dirty };
  });

  useEffect(() => {
    if (!enabled || !dirty || saving) return;
    const timer = setTimeout(() => {
      if (!cancelled.current) saveRef.current();
    }, AUTOSAVE_DELAY);
    return () => clearTimeout(timer);
  }, [enabled, dirty, saving, changes]);

  useEffect(
    () => () => {
      if (!cancelled.current && latest.current.enabled && latest.current.dirty) saveRef.current();
    },
    [],
  );

  return {
    cancel: () => {
      cancelled.current = true;
    },
  };
}

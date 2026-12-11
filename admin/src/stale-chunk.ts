const KEY = 'cms.chunkReloadAt';
const COOLDOWN_MS = 30_000;

// Chrome, Firefox and Safari word a failed dynamic import differently.
const CHUNK_ERROR =
  /Failed to fetch dynamically imported module|error loading dynamically imported module|Importing a module script failed|Unable to preload CSS/i;

export function isStaleChunkError(error: unknown): boolean {
  return error instanceof Error && CHUNK_ERROR.test(error.message);
}

type ReloadStorage = Pick<Storage, 'getItem' | 'setItem'>;

// reloadForStaleChunk reloads onto the new build at most once per cooldown, so
// a chunk missing for another reason (the server is down) shows the error
// screen instead of reloading forever. The time lives in sessionStorage
// because the reload clears every variable; when storage is blocked there is
// no way to keep the cooldown, so it does not reload at all.
export function reloadForStaleChunk(
  storage: ReloadStorage = sessionStorage,
  reload = () => window.location.reload(),
  now = Date.now(),
): boolean {
  try {
    const last = Number(storage.getItem(KEY));
    if (last && now - last < COOLDOWN_MS) return false;
    storage.setItem(KEY, String(now));
  } catch {
    return false;
  }
  reload();
  return true;
}

// installStaleChunkReload handles vite:preloadError, which Vite fires when a
// tab opened before a deploy asks for a chunk the deploy removed.
export function installStaleChunkReload(
  target: Pick<EventTarget, 'addEventListener'> = window,
  reloadOnce: () => boolean = reloadForStaleChunk,
) {
  target.addEventListener('vite:preloadError', (event) => {
    // Stops Vite rethrowing the error once a reload has started.
    if (reloadOnce()) event.preventDefault();
  });
}

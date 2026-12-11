/// <reference types="bun" />
import { describe, expect, test } from 'bun:test';
import { installStaleChunkReload, isStaleChunkError, reloadForStaleChunk } from './stale-chunk';

function memoryStorage() {
  const items = new Map<string, string>();
  return { getItem: (k: string) => items.get(k) ?? null, setItem: (k: string, v: string) => void items.set(k, v) };
}

describe('reloadForStaleChunk', () => {
  test('reloads once, not again within 30 s, and again after', () => {
    const storage = memoryStorage();
    let reloads = 0;
    const reload = () => reloads++;
    expect(reloadForStaleChunk(storage, reload, 1_000)).toBe(true);
    expect(reloadForStaleChunk(storage, reload, 29_000)).toBe(false);
    expect(reloads).toBe(1);
    expect(reloadForStaleChunk(storage, reload, 31_001)).toBe(true);
    expect(reloads).toBe(2);
  });

  test('does not reload when storage is blocked, since the cooldown cannot be kept', () => {
    const throws = () => {
      throw new Error('SecurityError');
    };
    let reloads = 0;
    for (const blocked of [
      { getItem: throws, setItem: () => {} },
      { getItem: () => null, setItem: throws },
    ]) {
      expect(reloadForStaleChunk(blocked, () => reloads++, 1_000)).toBe(false);
    }
    expect(reloads).toBe(0);
  });
});

describe('installStaleChunkReload', () => {
  test('a vite:preloadError reloads and stops Vite rethrowing; a second within the cooldown does not', () => {
    const target = new EventTarget();
    const storage = memoryStorage();
    let reloads = 0;
    let now = 1_000;
    installStaleChunkReload(target, () => reloadForStaleChunk(storage, () => reloads++, now));

    const first = new Event('vite:preloadError', { cancelable: true });
    target.dispatchEvent(first);
    expect(reloads).toBe(1);
    expect(first.defaultPrevented).toBe(true);

    now = 20_000;
    const second = new Event('vite:preloadError', { cancelable: true });
    target.dispatchEvent(second);
    expect(reloads).toBe(1);
    expect(second.defaultPrevented).toBe(false);
  });
});

describe('isStaleChunkError', () => {
  test('recognises a failed lazy import in each browser', () => {
    expect(isStaleChunkError(new TypeError('Failed to fetch dynamically imported module: /assets/x.js'))).toBe(true);
    expect(isStaleChunkError(new TypeError('error loading dynamically imported module: /assets/x.js'))).toBe(true);
    expect(isStaleChunkError(new TypeError('Importing a module script failed.'))).toBe(true);
  });

  test('leaves other errors to the error screen', () => {
    expect(isStaleChunkError(new Error('Cannot read properties of undefined'))).toBe(false);
    expect(isStaleChunkError(undefined)).toBe(false);
  });
});

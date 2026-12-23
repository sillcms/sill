import type { EntryInput } from '../entries';
import { PROTOCOL, VERSION } from './liveEditProtocol';

// The page refuses a swap key over this length, so a longer one must reload instead.
const MAX_KEY = 100;
const keyOf = (block: object) =>
  '_key' in block && typeof block._key === 'string' && block._key !== '' && block._key.length <= MAX_KEY ? block._key : null;
const hidden = (block: object) =>
  'settings' in block && typeof block.settings === 'object' && block.settings !== null && 'hidden' in block.settings && block.settings.hidden === true;

/**
 * The key of the one section that differs between two drafts, when nothing
 * else does; null when the change reaches past that section and the page must
 * reload: another field, a block added, removed or moved, text outside a
 * section, or a section shown or hidden on the site.
 */
export function swapKey(before: EntryInput, after: EntryInput): string | null {
  const { body: was = [], ...restBefore } = before;
  const { body: now = [], ...restAfter } = after;
  if (JSON.stringify(restBefore) !== JSON.stringify(restAfter) || was.length !== now.length) return null;
  let changed: string | null = null;
  for (const [i, block] of now.entries()) {
    const old = was[i];
    const key = keyOf(block);
    if (!old || key === null || keyOf(old) !== key) return null;
    if (JSON.stringify(old) === JSON.stringify(block)) continue;
    if (changed !== null || !block._type.startsWith('section') || old._type !== block._type || hidden(old) || hidden(block)) return null;
    changed = key;
  }
  return changed;
}

export function swapMessage(key: string) {
  return { sill: PROTOCOL, v: VERSION, type: 'swap', key };
}

import { useSyncExternalStore } from 'react';

// The caller's address while the API refuses it because of the allowed
// networks, and undefined otherwise. Every refused request sets it, whichever
// screen sent it.
let address: string | undefined;
const listeners = new Set<() => void>();

function set(next: string | undefined) {
  if (next === address) return;
  address = next;
  for (const listener of listeners) listener();
}

export const networkBlock = {
  get: () => address,
  set,
  clear: () => set(undefined),
  subscribe(listener: () => void) {
    listeners.add(listener);
    return () => listeners.delete(listener);
  },
};

export const useNetworkBlock = () => useSyncExternalStore(networkBlock.subscribe, networkBlock.get);

export const isNetworkRefusal = (problem: Record<string, unknown>) => problem.code === 'network_not_allowed';

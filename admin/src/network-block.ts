import { useSyncExternalStore } from 'react';

// Why the API refuses this browser before it looks at who is signed in: the
// allowed networks, or the company's sign-in gateway. Every refused request
// sets it, whichever screen sent it.
const CODES = ['network_not_allowed', 'gateway_required', 'gateway_unavailable'] as const;
export type NetworkBlock = { code: (typeof CODES)[number]; address: string };

let block: NetworkBlock | undefined;
const listeners = new Set<() => void>();

function set(next: NetworkBlock | undefined) {
  if (next?.code === block?.code && next?.address === block?.address) return;
  block = next;
  for (const listener of listeners) listener();
}

const codeOf = (problem: Record<string, unknown>) => CODES.find((code) => code === problem.code);

export const networkBlock = {
  get: () => block,
  // Keeps the same object while the refusal stays the same.
  note(problem: Record<string, unknown>) {
    const code = codeOf(problem);
    if (code) set({ code, address: String(problem.address ?? '') });
  },
  clear: () => set(undefined),
  subscribe(listener: () => void) {
    listeners.add(listener);
    return () => listeners.delete(listener);
  },
};

export const useNetworkBlock = () => useSyncExternalStore(networkBlock.subscribe, networkBlock.get);

export const isNetworkRefusal = (problem: Record<string, unknown>) => codeOf(problem) !== undefined;

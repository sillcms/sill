import { useSyncExternalStore } from 'react';

export type ShellCommand = {
  id: string;
  label: string;
  detail: string;
  run: () => void;
};

// A screen owns its command but the shell owns the palette. Registration keeps
// that dependency explicit, and removes the command when the screen unmounts.
const commands = new Map<string, ShellCommand>();
const listeners = new Set<() => void>();
let snapshot: readonly ShellCommand[] = [];

function changed() {
  snapshot = [...commands.values()];
  for (const listener of listeners) listener();
}

export function shellCommands(): readonly ShellCommand[] {
  return snapshot;
}

export function registerShellCommand(command: ShellCommand): () => void {
  commands.set(command.id, command);
  changed();
  return () => {
    if (commands.get(command.id) !== command) return;
    commands.delete(command.id);
    changed();
  };
}

function subscribe(listener: () => void): () => void {
  listeners.add(listener);
  return () => listeners.delete(listener);
}

export function useShellCommands(): readonly ShellCommand[] {
  return useSyncExternalStore(subscribe, shellCommands, shellCommands);
}

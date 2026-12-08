import { useSyncExternalStore } from 'react';

let messages: string[] = [];
const listeners = new Set<() => void>();

function emit(next: string[]) {
  messages = next;
  for (const listener of listeners) listener();
}

// The message is its own id, so ten failed rows of a bulk action show one toast.
export function showToast(message: string) {
  if (!messages.includes(message)) emit([...messages, message]);
}

export function Toasts() {
  const list = useSyncExternalStore(
    (listener) => {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
    () => messages,
  );
  return (
    <div role="status" className="toasts">
      {list.map((message) => (
        <p key={message}>
          {message}
          <button type="button" onClick={() => emit(messages.filter((m) => m !== message))}>
            Dismiss
          </button>
        </p>
      ))}
    </div>
  );
}

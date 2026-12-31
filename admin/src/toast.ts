import { Toast } from '@base-ui/react/toast';
import { passwordReminderId } from './password-reminder';

export type ToastData = { actionHref?: string; actionLabel?: string };

export const toastManager = Toast.createToastManager<ToastData>();

// A quick edit and the editor can be different screens, but their save and
// publish answers are one sequence: the newer one replaces the older.
export const ENTRY_WRITE_TOAST = 'entry-write-result';

// The messages on screen by id, and whether each has an action.
const open = new Map<string, boolean>();

// The message is its own id unless one is given, so ten failed rows of a bulk
// action show one toast. onClose runs however the toast is closed.
export function showToast(
  message: string,
  action?: { label: string; onClick?: () => void; href?: string },
  opts?: { id?: string; onClose?: () => void },
) {
  const id = opts?.id ?? message;
  open.set(id, action !== undefined);
  const actionProps = { children: action?.label, onClick: action?.onClick };
  toastManager.add({
    id,
    description: message,
    timeout: 0,
    actionProps: action && !action.href ? actionProps : undefined,
    data: action?.href ? { actionHref: action.href, actionLabel: action.label } : undefined,
    onClose: () => {
      open.delete(id);
      opts?.onClose?.();
    },
  });
}

export function closeToast(id: string) {
  toastManager.close(id);
}

// Closes every message, since they can name entries and people the next user
// of this tab may not see. The password reminder stays: the shell shows and
// closes it for its own user, and closing it here would count as Later.
export function closeToasts() {
  for (const id of [...open.keys()]) if (id !== passwordReminderId) toastManager.close(id);
}

// Closes the messages that only say what happened, for a dialog that opens: on
// a phone they would cover its buttons. One with an action stays, since closing
// it would take away the Undo or the Open it offers.
export function closePlainToasts() {
  for (const [id, hasAction] of [...open]) if (!hasAction) toastManager.close(id);
}

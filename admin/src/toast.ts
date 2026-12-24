import { Toast } from '@base-ui/react/toast';
import { passwordReminderId } from './password-reminder';

export const toastManager = Toast.createToastManager();

const open = new Set<string>();

// The message is its own id unless one is given, so ten failed rows of a bulk
// action show one toast. onClose runs however the toast is closed.
export function showToast(
  message: string,
  action?: { label: string; onClick: () => void },
  opts?: { id?: string; onClose?: () => void },
) {
  const id = opts?.id ?? message;
  open.add(id);
  toastManager.add({
    id,
    description: message,
    timeout: 0,
    ...(action && { actionProps: { children: action.label, onClick: action.onClick } }),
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
  for (const id of [...open]) if (id !== passwordReminderId) toastManager.close(id);
}

import { Toast } from '@base-ui/react/toast';

export const toastManager = Toast.createToastManager();

// The message is its own id unless one is given, so ten failed rows of a bulk
// action show one toast. onClose runs however the toast is closed.
export function showToast(
  message: string,
  action?: { label: string; onClick: () => void },
  opts?: { id?: string; onClose?: () => void },
) {
  toastManager.add({
    id: opts?.id ?? message,
    description: message,
    timeout: 0,
    ...(action && { actionProps: { children: action.label, onClick: action.onClick } }),
    ...(opts?.onClose && { onClose: opts.onClose }),
  });
}

export function closeToast(id: string) {
  toastManager.close(id);
}

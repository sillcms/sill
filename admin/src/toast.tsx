import { Toast } from '@base-ui/react/toast';
import { X } from 'lucide-react';

const toastManager = Toast.createToastManager();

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

function ToastList() {
  const { toasts } = Toast.useToastManager();
  return toasts.map((toast) => (
    <Toast.Root key={toast.id} toast={toast} className="ui-toast">
      <Toast.Description className="ui-toast-text" />
      <Toast.Action className="ui-toast-act" />
      <Toast.Close className="ui-toast-close" aria-label="Dismiss">
        <X size={16} className="ui-icon" aria-hidden />
      </Toast.Close>
    </Toast.Root>
  ));
}

export function Toasts() {
  return (
    <Toast.Provider toastManager={toastManager} limit={5}>
      <Toast.Portal>
        <Toast.Viewport className="ui-toasts">
          <ToastList />
        </Toast.Viewport>
      </Toast.Portal>
    </Toast.Provider>
  );
}

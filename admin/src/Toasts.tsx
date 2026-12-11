import { Toast } from '@base-ui/react/toast';
import { X } from 'lucide-react';
import { toastManager } from './toast';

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

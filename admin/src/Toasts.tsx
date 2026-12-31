import { Toast } from '@base-ui/react/toast';
import { X } from 'lucide-react';
import { type ToastData, toastManager } from './toast';

function ToastActionLink({ href, label }: { href: string; label: string }) {
  const external = /^https?:\/\//.test(href);
  return (
    <a className="ui-toast-act" href={href} target={external ? '_blank' : undefined} rel={external ? 'noreferrer' : undefined}>
      {label}
    </a>
  );
}

function ToastList() {
  const { toasts } = Toast.useToastManager<ToastData>();
  return toasts.map((toast) => (
    <Toast.Root key={toast.id} toast={toast} className="ui-toast">
      <Toast.Description className="ui-toast-text" />
      {toast.data?.actionHref ? (
        <ToastActionLink href={toast.data.actionHref} label={toast.data.actionLabel ?? 'Open'} />
      ) : (
        <Toast.Action className="ui-toast-act" />
      )}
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

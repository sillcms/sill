import { type ReactNode, useEffect, useId, useRef } from 'react';
import { createPortal } from 'react-dom';

// A modal on the native <dialog>: showModal() traps focus, moves it into the
// dialog and gives it back on close, and Escape closes it. It renders on
// <body> because a dialog's own form inside the entry form is a nested form,
// and the browser then submits the entry form and reloads the page. React
// still bubbles a submit through the portal, so the dialog stops it before it
// reaches the entry form and saves.
export function Dialog({
  open,
  title,
  onClose,
  children,
  role = 'dialog',
}: {
  open: boolean;
  title: string;
  onClose: () => void;
  children: ReactNode;
  role?: 'dialog' | 'alertdialog';
}) {
  const ref = useRef<HTMLDialogElement>(null);
  const titleId = useId();
  useEffect(() => {
    const dialog = ref.current;
    if (!dialog) return;
    if (open && !dialog.open) dialog.showModal();
    if (!open && dialog.open) dialog.close();
  }, [open]);
  return createPortal(
    <dialog
      ref={ref}
      role={role}
      aria-labelledby={titleId}
      className="dialog"
      onSubmit={(e) => e.stopPropagation()}
      onCancel={(e) => {
        e.preventDefault();
        onClose();
      }}
    >
      {open && (
        <>
          <h2 id={titleId}>{title}</h2>
          {children}
        </>
      )}
    </dialog>,
    document.body,
  );
}

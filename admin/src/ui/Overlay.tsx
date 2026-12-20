import { Dialog as BaseDialog } from '@base-ui/react/dialog';
import { Popover as BasePopover } from '@base-ui/react/popover';
import { Tooltip as BaseTooltip } from '@base-ui/react/tooltip';
import type { ReactElement, ReactNode, RefObject } from 'react';
import { cx } from './cx';

export type DialogSize = 'sm' | 'md' | 'lg';

// sm 400 px for confirms, md 520 px for forms, lg 720 px for pickers and compare.
export function Dialog({
  open,
  onOpenChange,
  trigger,
  size = 'md',
  placement = 'center',
  role = 'dialog',
  title,
  description,
  actions,
  footer,
  finalFocus,
  children,
}: {
  open?: boolean;
  onOpenChange?: (open: boolean) => void;
  trigger?: ReactElement;
  // Where focus goes when it closes; false leaves it to the caller.
  finalFocus?: () => boolean;
  size?: DialogSize;
  placement?: 'center' | 'end';
  // alertdialog for a question that needs an answer before the editor goes on.
  role?: 'dialog' | 'alertdialog';
  title: ReactNode;
  description?: ReactNode;
  actions?: ReactNode;
  footer?: ReactNode;
  children?: ReactNode;
}) {
  return (
    <BaseDialog.Root
      {...(open !== undefined && { open })}
      {...(onOpenChange && { onOpenChange: (next: boolean) => onOpenChange(next) })}
    >
      {trigger && <BaseDialog.Trigger render={trigger} />}
      <BaseDialog.Portal>
        <BaseDialog.Backdrop className="ui-scrim" />
        {/* The popup leaves the page's DOM but not its React tree, so without the stop a
            submit in a dialog form would also reach an enclosing form, such as the entry editor's save. */}
        <BaseDialog.Popup
          className={`ui-dlg ui-dlg-${size} ui-dlg-${placement}`}
          role={role}
          onSubmit={(e) => e.stopPropagation()}
          {...(finalFocus && { finalFocus })}
        >
          <div className="ui-dlg-top">
            <div className="ui-dlg-h">
              <BaseDialog.Title className="ui-dlg-title">{title}</BaseDialog.Title>
              {description && <BaseDialog.Description className="ui-dlg-desc">{description}</BaseDialog.Description>}
            </div>
            {actions && <div className="ui-dlg-actions">{actions}</div>}
          </div>
          {children && <div className="ui-dlg-b">{children}</div>}
          {footer && <div className="ui-dlg-f">{footer}</div>}
        </BaseDialog.Popup>
      </BaseDialog.Portal>
    </BaseDialog.Root>
  );
}

// Wraps a footer button so pressing it closes the dialog.
export function DialogClose({ children }: { children: ReactElement }) {
  return <BaseDialog.Close render={children} />;
}

export function Popover({
  trigger,
  label,
  open,
  onOpenChange,
  align = 'start',
  className,
  initialFocus,
  children,
}: {
  trigger: ReactElement;
  label: string;
  open?: boolean;
  onOpenChange?: (open: boolean) => void;
  align?: 'start' | 'end';
  className?: string;
  initialFocus?: RefObject<HTMLElement | null>;
  children: ReactNode;
}) {
  return (
    <BasePopover.Root
      {...(open !== undefined && { open })}
      {...(onOpenChange && { onOpenChange: (next: boolean) => onOpenChange(next) })}
    >
      <BasePopover.Trigger render={trigger} />
      <BasePopover.Portal>
        <BasePopover.Positioner sideOffset={6} align={align}>
          <BasePopover.Popup className={cx('ui-pop', className)} aria-label={label} {...(initialFocus && { initialFocus })}>
            {children}
          </BasePopover.Popup>
        </BasePopover.Positioner>
      </BasePopover.Portal>
    </BasePopover.Root>
  );
}

// Opens 500 ms after hover and at once on keyboard focus. A tooltip names an
// icon-only control or adds a hint; it is never the only place for important text.
export function Tooltip({
  content,
  side = 'top',
  children,
}: {
  content: ReactNode;
  side?: 'top' | 'bottom' | 'left' | 'right';
  children: ReactElement;
}) {
  return (
    <BaseTooltip.Root>
      <BaseTooltip.Trigger delay={500} render={children} />
      <BaseTooltip.Portal>
        <BaseTooltip.Positioner side={side} sideOffset={6}>
          <BaseTooltip.Popup className="ui-tip">{content}</BaseTooltip.Popup>
        </BaseTooltip.Positioner>
      </BaseTooltip.Portal>
    </BaseTooltip.Root>
  );
}

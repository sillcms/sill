import { Dialog as BaseDialog } from '@base-ui/react/dialog';
import { Popover as BasePopover } from '@base-ui/react/popover';
import { PreviewCard as BasePreviewCard } from '@base-ui/react/preview-card';
import { Tooltip as BaseTooltip } from '@base-ui/react/tooltip';
import { type ReactElement, type ReactNode, type RefObject, useEffect } from 'react';
import { closePlainToasts } from '../toast';
import { cx } from './cx';

export type DialogSize = 'sm' | 'md' | 'lg';

// Mounted with the popup, so it runs each time a dialog opens.
function ClosePlainToasts() {
  useEffect(() => closePlainToasts(), []);
  return null;
}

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
  initialFocus,
  finalFocus,
  opaqueBackdrop = false,
  keepMessages = false,
  children,
}: {
  open?: boolean;
  onOpenChange?: (open: boolean) => void;
  trigger?: ReactElement;
  // Where focus starts, when not on the first control. autoFocus would take it before
  // the dialog knows where to give it back.
  initialFocus?: RefObject<HTMLElement | null>;
  // Where focus goes when it closes: true for where it was, or an element. False leaves it to the caller.
  finalFocus?: () => HTMLElement | boolean;
  size?: DialogSize;
  placement?: 'center' | 'end';
  // alertdialog for a question that needs an answer before the editor goes on.
  role?: 'dialog' | 'alertdialog';
  // True when what is under the dialog must not be visible at all.
  opaqueBackdrop?: boolean;
  // For a dialog that opens by itself, when a message may not have been read yet.
  keepMessages?: boolean;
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
        <BaseDialog.Backdrop className={cx('ui-scrim', opaqueBackdrop && 'ui-scrim-opaque')} />
        {/* The popup leaves the page's DOM but not its React tree, so without the stop a
            submit in a dialog form would also reach an enclosing form, such as the entry editor's save. */}
        <BaseDialog.Popup
          className={`ui-dlg ui-dlg-${size} ui-dlg-${placement}`}
          role={role}
          onSubmit={(e) => e.stopPropagation()}
          {...(initialFocus && { initialFocus })}
          {...(finalFocus && { finalFocus })}
        >
          {!keepMessages && <ClosePlainToasts />}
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

// The place an anchored form or card follows, measured anew whenever it is
// positioned. With contextElement that is also when a box around it scrolls.
export type PopoverAnchor = { getBoundingClientRect: () => DOMRect; contextElement?: Element };

// A small form beside a point on the page that no trigger element marks, such
// as a field inside the live preview's frame. It is modal: its backdrop covers
// the frame, which would otherwise swallow the press outside that closes it.
export function AnchoredPopover({
  open,
  onClose,
  title,
  anchor,
  finalFocus,
  className,
  positionerClassName,
  children,
}: {
  open: boolean;
  onClose: () => void;
  title: string;
  anchor: PopoverAnchor;
  finalFocus: () => HTMLElement | null;
  className?: string;
  positionerClassName?: string;
  children: ReactNode;
}) {
  return (
    <BasePopover.Root
      modal
      open={open}
      onOpenChange={(next) => {
        if (!next) onClose();
      }}
    >
      <BasePopover.Portal>
        <BasePopover.Positioner
          className={positionerClassName}
          anchor={anchor}
          positionMethod="fixed"
          sideOffset={6}
          align="start"
          collisionPadding={8}
          // An anchor that fills the window leaves no free side; shifting lays the form over it.
          collisionAvoidance={anchor.getBoundingClientRect().height > window.innerHeight / 2 ? { side: 'shift', align: 'shift' } : { side: 'flip', align: 'shift' }}
        >
          {/* As in Dialog, a submit here must not reach an enclosing form through React's tree. */}
          <BasePopover.Popup className={cx('ui-pop', className)} onSubmit={(e) => e.stopPropagation()} finalFocus={finalFocus}>
            <BasePopover.Title className="ui-label">{title}</BasePopover.Title>
            {children}
          </BasePopover.Popup>
        </BasePopover.Positioner>
      </BasePopover.Portal>
    </BasePopover.Root>
  );
}

// A card beside a piece of text that no trigger component renders, such as a
// link in the body editor. The caller opens and closes it: it takes no focus,
// and neither Escape nor a press outside closes it by itself.
export function AnchoredCard({
  open,
  anchor,
  dir,
  className,
  children,
}: {
  open: boolean;
  anchor: PopoverAnchor;
  // The direction of the text at the anchor: the card starts where the text does.
  dir: 'ltr' | 'rtl';
  className?: string;
  children: ReactNode;
}) {
  return (
    <BasePreviewCard.Root open={open}>
      <BasePreviewCard.Portal>
        <BasePreviewCard.Positioner anchor={anchor} dir={dir} sideOffset={6} align="start" collisionPadding={8}>
          <BasePreviewCard.Popup className={cx('ui-pop', className)} dir="ltr">
            {children}
          </BasePreviewCard.Popup>
        </BasePreviewCard.Positioner>
      </BasePreviewCard.Portal>
    </BasePreviewCard.Root>
  );
}

// Wraps a button so pressing it closes the popover.
export function PopoverClose({ children }: { children: ReactElement }) {
  return <BasePopover.Close render={children} />;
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

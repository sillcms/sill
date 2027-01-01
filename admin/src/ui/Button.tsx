import { useCallback, useLayoutEffect, useRef, type ComponentProps, type MouseEvent, type ReactNode } from 'react';
import { cx } from './cx';

export type ButtonVariant = 'primary' | 'secondary' | 'ghost' | 'danger' | 'success';
export type ButtonSize = 'sm' | 'md' | 'lg';

type PressableProps = ComponentProps<'button'> & {
  // The button's request is running: it keeps the focus and ignores presses.
  busy?: boolean | undefined;
};

// The one <button> behind every kit button. A screen passes `busy` for a running
// request and `disabled` for anything else (nothing to save, no right).
export function Pressable({ busy = false, disabled, onClick, onFocus, onBlur, onKeyDown, ref, ...props }: PressableProps) {
  const own = useRef<HTMLButtonElement | null>(null);
  // Set while this button holds the focus through its own request.
  const holding = useRef(false);
  const setRef = useCallback(
    (node: HTMLButtonElement | null) => {
      own.current = node;
      if (typeof ref === 'function') ref(node);
      else if (ref) ref.current = node;
    },
    [ref],
  );
  // A native `disabled` drops the focus to <body>, so it waits for the request to end.
  const off = !!disabled && !busy;

  const hold = useCallback((el: HTMLButtonElement) => {
    holding.current = true;
    const text = `Busy: ${el.getAttribute('aria-label') ?? el.textContent}`;
    if (busyRegion().textContent !== text) busyRegion().textContent = text;
  }, []);

  useLayoutEffect(() => {
    busyRegion();
  }, []);
  useLayoutEffect(() => {
    if (!busy) return;
    return () => {
      busyRegion().textContent = '';
    };
  }, [busy]);
  useLayoutEffect(() => {
    const el = own.current;
    if (!el) return;
    if (busy) {
      if (document.activeElement === el) hold(el);
      return;
    }
    // Its own press left it nothing to do, as Discard does in a settings card.
    if (!holding.current && off && document.activeElement === el) holding.current = true;
    if (!holding.current) return;
    if (document.activeElement !== el && document.activeElement !== document.body) holding.current = false;
    else if (off) {
      holding.current = false;
      focusFirst(headingsAbove(el));
    }
  });
  // A button that goes away with its result. A dialog returns the focus itself.
  useLayoutEffect(
    () => () => {
      const el = own.current;
      if (!el || !holding.current || el.closest('[role="dialog"], [role="alertdialog"]')) return;
      const headings = headingsAbove(el);
      setTimeout(() => {
        if (document.activeElement === document.body) focusFirst(headings);
      });
    },
    [],
  );

  return (
    <button
      {...props}
      ref={setRef}
      disabled={off}
      {...(busy && { 'aria-disabled': true, 'aria-busy': true, 'data-busy': true })}
      onClick={(event: MouseEvent<HTMLButtonElement>) => {
        // Also stops a submit button from sending its form again.
        if (busy) event.preventDefault();
        else onClick?.(event);
      }}
      // A held key presses once, even on a button that gets the focus while it is down.
      onKeyDown={(event) => {
        if (event.repeat && (event.key === 'Enter' || event.key === ' ')) event.preventDefault();
        else onKeyDown?.(event);
      }}
      // A menu or a dialog hands the focus back while the request is still running.
      onFocus={(event) => {
        if (busy) hold(event.currentTarget);
        onFocus?.(event);
      }}
      onBlur={(event) => {
        // No related target: a click on empty page, or the browser dropping a
        // button that is gone or disabled. Leaving the window keeps it active.
        const el = event.currentTarget;
        const left = el.isConnected && !el.matches(':disabled') && document.activeElement !== el;
        if (event.relatedTarget || left) holding.current = false;
        onBlur?.(event);
      }}
    />
  );
}

// Screen readers rarely read aria-busy on a button, so a live region says it too.
// It must be on the page before its text changes.
function busyRegion(): HTMLElement {
  const found = document.getElementById('ui-busy');
  if (found) return found;
  const region = document.createElement('div');
  region.id = 'ui-busy';
  region.className = 'ui-sr';
  region.setAttribute('aria-live', 'polite');
  document.body.append(region);
  return region;
}

// The headings before `el`, nearest first: its card's, then the page's.
function headingsAbove(el: Element): HTMLElement[] {
  return [...document.querySelectorAll<HTMLElement>('h1, h2, h3')]
    .filter((h) => h.compareDocumentPosition(el) & Node.DOCUMENT_POSITION_FOLLOWING)
    .reverse();
}

function focusFirst(headings: HTMLElement[]) {
  // The top bar's button has no heading before it, so the page's own comes next.
  const main = document.querySelector('main');
  const page = main?.querySelector<HTMLElement>('h1, h2') ?? null;
  for (const target of [...headings, page, main]) {
    if (!target?.isConnected) continue;
    if (!target.hasAttribute('tabindex')) target.setAttribute('tabindex', '-1');
    target.focus();
    if (document.activeElement === target) return;
  }
}

export function Button({
  variant = 'secondary',
  size = 'md',
  className,
  type = 'button',
  ...props
}: PressableProps & { variant?: ButtonVariant; size?: ButtonSize }) {
  return (
    <Pressable
      type={type}
      className={cx(
        'ui-btn',
        variant !== 'secondary' && `ui-btn-${variant}`,
        size !== 'md' && `ui-btn-${size}`,
        className,
      )}
      {...props}
    />
  );
}

// An icon-only button takes its accessible name from `label`.
export function IconButton({
  label,
  bordered = false,
  className,
  children,
  type = 'button',
  ...props
}: Omit<PressableProps, 'aria-label'> & {
  label: string;
  bordered?: boolean;
  children: ReactNode;
}) {
  return (
    <Pressable type={type} aria-label={label} className={cx('ui-ib', bordered && 'ui-ib-bd', className)} {...props}>
      {children}
    </Pressable>
  );
}

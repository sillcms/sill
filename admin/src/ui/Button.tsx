import type { ButtonHTMLAttributes, ReactNode } from 'react';
import { cx } from './cx';

export type ButtonVariant = 'primary' | 'secondary' | 'ghost' | 'danger' | 'success';
export type ButtonSize = 'sm' | 'md' | 'lg';

export function Button({
  variant = 'secondary',
  size = 'md',
  className,
  type = 'button',
  ...props
}: ButtonHTMLAttributes<HTMLButtonElement> & { variant?: ButtonVariant; size?: ButtonSize }) {
  return (
    <button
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
}: Omit<ButtonHTMLAttributes<HTMLButtonElement>, 'aria-label'> & {
  label: string;
  bordered?: boolean;
  children: ReactNode;
}) {
  return (
    <button type={type} aria-label={label} className={cx('ui-ib', bordered && 'ui-ib-bd', className)} {...props}>
      {children}
    </button>
  );
}

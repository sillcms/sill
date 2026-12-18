import { Field as BaseField } from '@base-ui/react/field';
import { CircleAlert } from 'lucide-react';
import type { ComponentProps, ReactNode } from 'react';
import type { FieldErrors } from 'react-hook-form';
import { cx } from './cx';
import { charCount } from './helpers';

// Label, control, then helper text or the error. An error replaces the helper,
// and always carries an icon so it is not told apart by colour alone.
export function Field({
  label,
  description,
  error,
  count,
  disabled,
  className,
  children,
}: {
  label: ReactNode;
  description?: ReactNode;
  error?: string | undefined;
  count?: { length: number; max: number; unit?: string };
  disabled?: boolean;
  className?: string;
  children: ReactNode;
}) {
  return (
    <BaseField.Root
      className={cx('ui-field', className)}
      invalid={Boolean(error)}
      {...(disabled !== undefined && { disabled })}
    >
      <BaseField.Label className="ui-label">{label}</BaseField.Label>
      {children}
      {error ? (
        <BaseField.Error className="ui-error" match>
          <CircleAlert size={14} className="ui-icon" aria-hidden />
          {error}
        </BaseField.Error>
      ) : (
        (description || count) && (
          <div className="ui-help-row">
            {description && <BaseField.Description className="ui-help">{description}</BaseField.Description>}
            {count && (
              <span className="ui-count" {...(count.length > count.max && { 'data-over': '' })}>
                {charCount(count.length, count.max, count.unit)}
              </span>
            )}
          </div>
        )
      )}
    </BaseField.Root>
  );
}

// The form's summary of a server error that belongs to no field, which
// applyServerErrors puts in root.server.
export function FormAlert({ errors }: { errors: Pick<FieldErrors, 'root'> }) {
  const message = errors.root?.server?.message;
  return message ? (
    <p role="alert" className="pg-alert">
      {message}
    </p>
  ) : null;
}

export function Input({
  className,
  ...props
}: Omit<ComponentProps<typeof BaseField.Control>, 'className'> & { className?: string }) {
  return <BaseField.Control className={cx('ui-inp', className)} {...props} />;
}

export function Textarea({ className, rows = 3, ...props }: ComponentProps<'textarea'>) {
  return <BaseField.Control render={<textarea rows={rows} {...props} className={cx('ui-inp', className)} />} />;
}

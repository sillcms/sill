import { CircleAlert, Eye, EyeOff } from 'lucide-react';
import { type ComponentProps, type ReactNode, useState } from 'react';
import { cx } from './ui/cx';

// The centred card shared by sign-in, two-step and password reset.
export function AuthLayout({ children }: { children: ReactNode }) {
  return (
    <main className="auth-page">
      <div className="auth-brand">
        <span className="auth-logo" aria-hidden>
          S
        </span>
        <span className="auth-name">Sill</span>
      </div>
      {children}
      <p className="auth-foot">
        Sill · {window.location.host}
      </p>
    </main>
  );
}

export function AuthError({ id, children }: { id?: string; children: ReactNode }) {
  return (
    <p id={id} className="ui-error">
      <CircleAlert size={14} className="ui-icon" aria-hidden />
      {children}
    </p>
  );
}

// The board's password box: the input and its show/hide button sit inside one
// bordered box, so the box carries the invalid state and the focus ring.
export function PasswordInput({
  invalid,
  className,
  toggleLabel = 'Show password',
  ...props
}: Omit<ComponentProps<'input'>, 'type'> & { invalid: boolean; toggleLabel?: string }) {
  const [shown, setShown] = useState(false);
  return (
    <div className={cx('ui-inp auth-pw', className)} {...(invalid && { 'data-invalid': '' })}>
      <input type={shown ? 'text' : 'password'} aria-invalid={invalid || undefined} {...props} />
      <button
        type="button"
        className="ui-ib auth-eye"
        aria-label={toggleLabel}
        aria-pressed={shown}
        onClick={() => setShown((s) => !s)}
      >
        {shown ? <EyeOff size={15} aria-hidden /> : <Eye size={15} aria-hidden />}
      </button>
    </div>
  );
}

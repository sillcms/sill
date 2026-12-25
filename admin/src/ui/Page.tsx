import { Plus, Search } from 'lucide-react';
import type { ReactNode } from 'react';
import { PageAction } from '../shell/Shell';
import { Button, IconButton } from './Button';
import { cx } from './cx';
import './page.css';

// The frame of a list or settings screen, as on the Main board: a 22 px title
// with a muted line under it, then the screen's toolbar and content 18 px apart.
export function Page({ label, className, children }: { label?: string; className?: string; children: ReactNode }) {
  return (
    <section className={cx('pg', className)} {...(label !== undefined && { 'aria-label': label })}>
      {children}
    </section>
  );
}

export function PageHeader({ title, sub, actions }: { title: ReactNode; sub?: ReactNode; actions?: ReactNode }) {
  return (
    <header className="pg-h">
      <div className="pg-h-text">
        <h1>{title}</h1>
        {sub && <p>{sub}</p>}
      </div>
      {actions && <div className="pg-h-actions">{actions}</div>}
    </header>
  );
}

// The toolbar row under the header: search first, filters, then anything
// pushed to the right with <span className="pg-grow" />.
export function Toolbar({ children }: { children: ReactNode }) {
  return <div className="pg-bar">{children}</div>;
}

// Live search passes onChange; a search that hits the API on Enter or blur
// passes onCommit instead, which gets the trimmed text or undefined.
export function SearchBox({
  label,
  value,
  onChange,
  onCommit,
  placeholder,
  maxLength,
}: {
  label: string;
  value: string | undefined;
  onChange?: (value: string) => void;
  onCommit?: (value: string | undefined) => void;
  placeholder?: string;
  // Match the route's search schema, so the browser stops input the schema
  // would silently drop.
  maxLength?: number;
}) {
  const commit = (raw: string) => {
    const q = raw.trim() || undefined;
    if (q !== value) onCommit?.(q);
  };
  return (
    <label className="pg-search">
      <Search size={16} className="ui-icon" aria-hidden />
      <span className="ui-sr">{label}</span>
      {onCommit ? (
        <input
          type="search"
          key={value ?? ''}
          defaultValue={value ?? ''}
          placeholder={placeholder ?? label}
          maxLength={maxLength}
          onKeyDown={(e) => {
            if (e.key === 'Enter') commit(e.currentTarget.value);
          }}
          onBlur={(e) => commit(e.currentTarget.value)}
        />
      ) : (
        <input
          type="search"
          value={value ?? ''}
          placeholder={placeholder ?? label}
          maxLength={maxLength}
          onChange={(e) => onChange?.(e.target.value)}
        />
      )}
    </label>
  );
}

// A bordered panel for a form or a group of settings, with an optional
// title row and a footer for its buttons.
export function Card({
  title,
  description,
  actions,
  footer,
  className,
  children,
}: {
  title?: ReactNode;
  description?: ReactNode;
  actions?: ReactNode;
  footer?: ReactNode;
  className?: string;
  children: ReactNode;
}) {
  return (
    <div className={cx('pg-card', className)}>
      {(title || actions) && (
        <div className="pg-card-h">
          <div className="pg-card-ht">
            {title && <h2>{title}</h2>}
            {description && <p>{description}</p>}
          </div>
          {actions && <div className="pg-card-a">{actions}</div>}
        </div>
      )}
      <div className="pg-card-b">{children}</div>
      {footer && <div className="pg-card-f">{footer}</div>}
    </div>
  );
}

export function EmptyState({ title, children }: { title: string; children?: ReactNode }) {
  return (
    <div className="pg-empty">
      <p className="pg-empty-t">{title}</p>
      {children && <div className="pg-empty-b">{children}</div>}
    </div>
  );
}

export function LoadError({ what, onRetry }: { what: string; onRetry?: () => void }) {
  return (
    <div className="pg-empty" role="alert">
      <p className="pg-empty-t">Could not load {what}.</p>
      {onRetry && (
        <div className="pg-empty-b">
          <Button size="sm" onClick={onRetry}>
            Try again
          </Button>
        </div>
      )}
    </div>
  );
}

// Grey placeholder rows while a table loads, so the frame does not jump.
export function SkeletonRows({ rows = 4, cols }: { rows?: number; cols: number }) {
  return (
    <>
      {Array.from({ length: rows }, (_, r) => (
        <tr key={r} aria-hidden>
          {Array.from({ length: cols }, (_, c) => (
            <td key={c}>
              <span className="pg-skel" />
            </td>
          ))}
        </tr>
      ))}
    </>
  );
}

// Previous and Next for lists whose API returns a page without a total.
export function PrevNext({
  label,
  onPrev,
  onNext,
  prevDisabled,
  nextDisabled,
  busy,
}: {
  label: ReactNode;
  onPrev: () => void;
  onNext: () => void;
  prevDisabled: boolean;
  nextDisabled: boolean;
  // The page is loading.
  busy?: boolean | undefined;
}) {
  return (
    <nav className="ui-pager" aria-label="Pagination">
      <span className="ui-num">{label}</span>
      <div className="ui-pager-pages">
        <Button size="sm" busy={busy} disabled={prevDisabled} onClick={onPrev}>
          Previous
        </Button>
        <Button size="sm" busy={busy} disabled={nextDisabled} onClick={onNext}>
          Next
        </Button>
      </div>
    </nav>
  );
}

// The screen's create button in the top bar: "+ New menu" on desktop, a bordered
// "+" on a phone, as the entry list does.
export function NewAction({ label, onClick, disabled }: { label: string; onClick: () => void; disabled?: boolean }) {
  return (
    <PageAction>
      <Button variant="primary" className="pg-new-full" disabled={disabled} onClick={onClick}>
        <Plus size={16} className="ui-icon" aria-hidden />
        {label}
      </Button>
      <IconButton label={label} bordered className="pg-new-icon" disabled={disabled} onClick={onClick}>
        <Plus size={16} className="ui-icon" aria-hidden />
      </IconButton>
    </PageAction>
  );
}

import { ChevronDown, Plus, X } from 'lucide-react';
import type { ButtonHTMLAttributes, ReactNode } from 'react';
import { cx } from './cx';

export type BadgeTone = 'default' | 'ok' | 'warn' | 'err' | 'info' | 'vio';

export function Badge({
  tone = 'default',
  icon,
  children,
}: {
  tone?: BadgeTone;
  icon?: ReactNode;
  children: ReactNode;
}) {
  return (
    <span className={cx('ui-badge', tone !== 'default' && `ui-badge-${tone}`)}>
      {icon}
      {children}
    </span>
  );
}

export type Stage = 'idea' | 'draft' | 'review' | 'published';

const stageWords: Record<Stage, string> = {
  idea: 'Idea',
  draft: 'Draft',
  review: 'Review',
  published: 'Published',
};

// A dot and a word, always together: the stage never rests on colour alone.
export function StageBadge({ stage }: { stage: Stage }) {
  return <span className={`ui-stage ui-stage-${stage}`}>{stageWords[stage]}</span>;
}

export function Chip({ children, onRemove }: { children: string; onRemove?: () => void }) {
  return (
    <span className="ui-chip">
      {children}
      {onRemove && (
        <button type="button" aria-label={`Remove ${children}`} onClick={onRemove}>
          <X size={12} className="ui-icon" aria-hidden />
        </button>
      )}
    </span>
  );
}

export function Kbd({ children }: { children: string }) {
  return <kbd className="ui-kbd">{children}</kbd>;
}

// A list filter: "+ Author" while empty, "Stage: Draft, Review" once set. It is
// the trigger of the filter's menu, so it takes the trigger's props.
export function FilterPill({
  label,
  value,
  className,
  type = 'button',
  ...props
}: ButtonHTMLAttributes<HTMLButtonElement> & { label: string; value?: string }) {
  return (
    <button type={type} className={cx('ui-fpill', value && 'ui-fpill-on', className)} {...props}>
      {value ? (
        <>
          {label}: <span className="ui-fpill-v">{value}</span>
          <ChevronDown size={13} className="ui-icon" aria-hidden />
        </>
      ) : (
        <>
          <Plus size={13} className="ui-icon" aria-hidden />
          {label}
        </>
      )}
    </button>
  );
}

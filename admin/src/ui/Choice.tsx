import { Checkbox as BaseCheckbox } from '@base-ui/react/checkbox';
import { Radio as BaseRadio } from '@base-ui/react/radio';
import { RadioGroup as BaseRadioGroup } from '@base-ui/react/radio-group';
import { Switch as BaseSwitch } from '@base-ui/react/switch';
import { Check, Minus } from 'lucide-react';
import { type ReactNode, useLayoutEffect, useRef, useState } from 'react';
import { cx } from './cx';

type Toggle = {
  checked?: boolean;
  defaultChecked?: boolean;
  onCheckedChange?: (checked: boolean) => void;
  disabled?: boolean;
  name?: string;
  children: ReactNode;
};

function toggleProps({ checked, defaultChecked, onCheckedChange, disabled, name }: Omit<Toggle, 'children'>) {
  return {
    ...(checked !== undefined && { checked }),
    ...(defaultChecked !== undefined && { defaultChecked }),
    ...(onCheckedChange && { onCheckedChange: (next: boolean) => onCheckedChange(next) }),
    ...(disabled !== undefined && { disabled }),
    ...(name !== undefined && { name }),
  };
}

export function Checkbox({ indeterminate, children, ...props }: Toggle & { indeterminate?: boolean }) {
  return (
    <label className="ui-check-label">
      <BaseCheckbox.Root
        className="ui-ck"
        {...toggleProps(props)}
        {...(indeterminate !== undefined && { indeterminate })}
      >
        <BaseCheckbox.Indicator
          render={(indicatorProps, state) => (
            <span {...indicatorProps}>
              {state.indeterminate ? (
                <Minus size={12} strokeWidth={3} className="ui-icon" aria-hidden />
              ) : (
                <Check size={12} strokeWidth={3} className="ui-icon" aria-hidden />
              )}
            </span>
          )}
        />
      </BaseCheckbox.Root>
      {children}
    </label>
  );
}

export function Switch({ children, ...props }: Toggle) {
  return (
    <label className="ui-check-label ui-switch-label">
      <BaseSwitch.Root className="ui-sw" {...toggleProps(props)}>
        <BaseSwitch.Thumb className="ui-sw-thumb" />
      </BaseSwitch.Root>
      {children}
    </label>
  );
}

type Group = {
  value?: string;
  defaultValue?: string;
  onValueChange?: (value: string) => void;
  disabled?: boolean;
  name?: string;
  label: string;
  className?: string;
  children: ReactNode;
  'aria-invalid'?: boolean | undefined;
  'aria-describedby'?: string | undefined;
};

function groupProps({
  value,
  defaultValue,
  onValueChange,
  disabled,
  name,
  'aria-invalid': invalid,
  'aria-describedby': describedBy,
}: Omit<Group, 'children' | 'label' | 'className'>) {
  return {
    ...(value !== undefined && { value }),
    ...(defaultValue !== undefined && { defaultValue }),
    ...(onValueChange && {
      onValueChange: (next: unknown) => {
        if (typeof next === 'string') onValueChange(next);
      },
    }),
    ...(disabled !== undefined && { disabled }),
    ...(name !== undefined && { name }),
    ...(invalid !== undefined && { 'aria-invalid': invalid }),
    ...(describedBy !== undefined && { 'aria-describedby': describedBy }),
  };
}

export function RadioGroup({ label, className, children, onValueChange, ...props }: Group) {
  const group = useRef<HTMLDivElement>(null);
  const known = useRef(props.value);
  const [round, setRound] = useState(0);
  // Base UI makes the checked option the one Tab reaches only when the group
  // appears. A value put back from outside, as Discard does, needs a new group.
  useLayoutEffect(() => {
    if (props.value === known.current || group.current?.contains(document.activeElement)) return;
    known.current = props.value;
    setRound((n) => n + 1);
  }, [props.value]);
  const choose = (next: string) => {
    known.current = next;
    onValueChange?.(next);
  };
  return (
    <BaseRadioGroup key={round} ref={group} aria-label={label} className={cx('ui-radio-group', className)} {...groupProps({ ...props, onValueChange: choose })}>
      {children}
    </BaseRadioGroup>
  );
}

function RadioDot({ value, disabled }: { value: string; disabled?: boolean | undefined }) {
  return (
    <BaseRadio.Root className="ui-radio" value={value} {...(disabled !== undefined && { disabled })}>
      <BaseRadio.Indicator className="ui-radio-dot" />
    </BaseRadio.Root>
  );
}

export function Radio({ value, disabled, children }: { value: string; disabled?: boolean; children: ReactNode }) {
  return (
    <label className="ui-check-label">
      <RadioDot value={value} disabled={disabled} />
      {children}
    </label>
  );
}

export function RadioCard({
  value,
  title,
  description,
  disabled,
}: {
  value: string;
  title: ReactNode;
  description?: ReactNode;
  disabled?: boolean;
}) {
  return (
    <label className="ui-opt">
      <RadioDot value={value} disabled={disabled} />
      <span className="ui-opt-text">
        <span className="ui-opt-title">{title}</span>
        {description && <span className="ui-help">{description}</span>}
      </span>
    </label>
  );
}

// A filter with two to four choices.
export function Segmented({
  label,
  options,
  ...props
}: Omit<Group, 'children' | 'className'> & { options: Array<{ value: string; label: ReactNode }> }) {
  return (
    <BaseRadioGroup aria-label={label} className="ui-seg" {...groupProps(props)}>
      {options.map((option) => (
        <BaseRadio.Root key={option.value} value={option.value} className="ui-seg-item">
          {option.label}
        </BaseRadio.Root>
      ))}
    </BaseRadioGroup>
  );
}

import { Select as BaseSelect } from '@base-ui/react/select';
import { Check, ChevronDown } from 'lucide-react';
import { type ReactNode, useId } from 'react';
import { cx } from './cx';
import { MenuRowContent } from './Menu';

export type SelectOption = { value: string; label: string; sub?: ReactNode; meta?: ReactNode };

export function Select({
  label,
  options,
  value,
  defaultValue,
  onValueChange,
  placeholder,
  description,
  name,
  disabled,
  hideLabel = false,
  className,
}: {
  label: string;
  options: SelectOption[];
  value?: string;
  defaultValue?: string;
  onValueChange?: (value: string) => void;
  placeholder?: string;
  description?: ReactNode;
  name?: string;
  disabled?: boolean;
  // In a table row the column header names the control; the label stays for screen readers.
  hideLabel?: boolean;
  className?: string;
}) {
  const descriptionId = useId();
  return (
    <div className={cx('ui-field', className)}>
      <BaseSelect.Root
        items={options}
        {...(value !== undefined && { value })}
        {...(defaultValue !== undefined && { defaultValue })}
        {...(onValueChange && {
          onValueChange: (next: unknown) => {
            if (typeof next === 'string') onValueChange(next);
          },
        })}
        {...(name !== undefined && { name })}
        {...(disabled !== undefined && { disabled })}
      >
        <BaseSelect.Label className={hideLabel ? 'ui-sr' : 'ui-label'}>{label}</BaseSelect.Label>
        <BaseSelect.Trigger className="ui-inp ui-selb" {...(description && { 'aria-describedby': descriptionId })}>
          <BaseSelect.Value {...(placeholder !== undefined && { placeholder })} />
          <BaseSelect.Icon className="ui-icon">
            <ChevronDown size={14} aria-hidden />
          </BaseSelect.Icon>
        </BaseSelect.Trigger>
        <BaseSelect.Portal>
          <BaseSelect.Positioner sideOffset={6} alignItemWithTrigger={false}>
            <BaseSelect.Popup className="ui-menu ui-anchor-width">
              <BaseSelect.List>
                {options.map((option) => (
                  <BaseSelect.Item key={option.value} value={option.value} className="ui-mi">
                    <MenuRowContent
                      sub={option.sub}
                      meta={option.meta}
                      tick={
                        <BaseSelect.ItemIndicator className="ui-mi-tick">
                          <Check size={16} className="ui-icon" aria-hidden />
                        </BaseSelect.ItemIndicator>
                      }
                    >
                      <BaseSelect.ItemText>{option.label}</BaseSelect.ItemText>
                    </MenuRowContent>
                  </BaseSelect.Item>
                ))}
              </BaseSelect.List>
            </BaseSelect.Popup>
          </BaseSelect.Positioner>
        </BaseSelect.Portal>
      </BaseSelect.Root>
      {description && (
        <p id={descriptionId} className="ui-help">
          {description}
        </p>
      )}
    </div>
  );
}

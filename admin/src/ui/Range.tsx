import { NumberField as BaseNumberField } from '@base-ui/react/number-field';
import { Slider as BaseSlider } from '@base-ui/react/slider';
import { Minus, Plus } from 'lucide-react';
import { type ReactNode, useId } from 'react';

type NumberProps = {
  label: string;
  description?: ReactNode;
  value?: number | null;
  defaultValue?: number;
  onValueChange?: (value: number | null) => void;
  min?: number;
  max?: number;
  step?: number;
  name?: string;
  disabled?: boolean;
};

function numberProps({
  value,
  defaultValue,
  onValueChange,
  min,
  max,
  step,
  name,
  disabled,
}: Omit<NumberProps, 'label' | 'description'>) {
  return {
    ...(value !== undefined && { value }),
    ...(defaultValue !== undefined && { defaultValue }),
    ...(onValueChange && { onValueChange: (next: number | null) => onValueChange(next) }),
    ...(min !== undefined && { min }),
    ...(max !== undefined && { max }),
    ...(step !== undefined && { step }),
    ...(name !== undefined && { name }),
    ...(disabled !== undefined && { disabled }),
  };
}

export function NumberField({ label, description, ...props }: NumberProps) {
  const id = useId();
  return (
    <BaseNumberField.Root id={id} className="ui-field" {...numberProps(props)}>
      <label className="ui-label" htmlFor={id}>
        {label}
      </label>
      <BaseNumberField.Group className="ui-nf">
        <BaseNumberField.Decrement aria-label="Decrease">
          <Minus size={16} className="ui-icon" aria-hidden />
        </BaseNumberField.Decrement>
        <BaseNumberField.Input className="ui-inp" />
        <BaseNumberField.Increment aria-label="Increase">
          <Plus size={16} className="ui-icon" aria-hidden />
        </BaseNumberField.Increment>
      </BaseNumberField.Group>
      {description && <p className="ui-help">{description}</p>}
    </BaseNumberField.Root>
  );
}

export function Slider({
  label,
  description,
  value,
  defaultValue,
  onValueChange,
  min = 0,
  max = 100,
  step = 1,
  format,
  name,
  disabled,
}: {
  label: string;
  description?: ReactNode;
  value?: number;
  defaultValue?: number;
  onValueChange?: (value: number) => void;
  min?: number;
  max?: number;
  step?: number;
  format?: Intl.NumberFormatOptions;
  name?: string;
  disabled?: boolean;
}) {
  return (
    <BaseSlider.Root
      className="ui-field"
      min={min}
      max={max}
      step={step}
      {...(value !== undefined && { value })}
      {...(defaultValue !== undefined && { defaultValue })}
      {...(onValueChange && {
        onValueChange: (next: number | readonly number[]) => {
          if (typeof next === 'number') onValueChange(next);
        },
      })}
      {...(format !== undefined && { format })}
      {...(name !== undefined && { name })}
      {...(disabled !== undefined && { disabled })}
    >
      <div className="ui-slider-head">
        <BaseSlider.Label className="ui-label">{label}</BaseSlider.Label>
        <BaseSlider.Value className="ui-slider-value" />
      </div>
      <BaseSlider.Control className="ui-slider-control">
        <BaseSlider.Track className="ui-slider-track">
          <BaseSlider.Indicator className="ui-slider-indicator" />
          <BaseSlider.Thumb className="ui-slider-thumb" />
        </BaseSlider.Track>
      </BaseSlider.Control>
      {description && <p className="ui-help">{description}</p>}
    </BaseSlider.Root>
  );
}

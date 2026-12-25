import { Menu as BaseMenu } from '@base-ui/react/menu';
import { Check } from 'lucide-react';
import { isValidElement, type ReactElement, type ReactNode } from 'react';
import { Kbd } from './Badge';
import { cx } from './cx';

// kit.mitem, the one menu row in the admin: indicator (icon, checkbox, radio or
// nothing), label with an optional sub line, then meta, shortcut or tick.
export function MenuRowContent({
  lead,
  children,
  sub,
  meta,
  shortcut,
  tick,
}: {
  lead?: ReactNode;
  children: ReactNode;
  sub?: ReactNode;
  meta?: ReactNode;
  shortcut?: string;
  tick?: ReactNode;
}) {
  return (
    <>
      {lead !== undefined && (
        <span className="ui-mi-lead" aria-hidden>
          {lead}
        </span>
      )}
      <span className="ui-mi-label">
        <span>{children}</span>
        {sub && <span className="ui-mi-sub">{sub}</span>}
      </span>
      {meta !== undefined && <span className="ui-mi-meta">{meta}</span>}
      {shortcut && (
        <span className="ui-mi-meta">
          <Kbd>{shortcut}</Kbd>
        </span>
      )}
      {tick}
    </>
  );
}

export function Menu({ trigger, label, children }: { trigger: ReactElement; label?: string; children: ReactNode }) {
  // A busy trigger is not natively disabled, so the menu itself must stay shut.
  const busy = isValidElement<{ busy?: boolean }>(trigger) && !!trigger.props.busy;
  return (
    <BaseMenu.Root onOpenChange={(open, details) => { if (open && busy) details.cancel(); }}>
      <BaseMenu.Trigger render={trigger} />
      <BaseMenu.Portal>
        <BaseMenu.Positioner className="ui-menu-positioner" sideOffset={6} align="start">
          <BaseMenu.Popup className="ui-menu" aria-label={label}>
            {children}
          </BaseMenu.Popup>
        </BaseMenu.Positioner>
      </BaseMenu.Portal>
    </BaseMenu.Root>
  );
}

type RowProps = {
  children: ReactNode;
  sub?: ReactNode;
  meta?: ReactNode;
  disabled?: boolean;
};

export function MenuItem({
  icon,
  shortcut,
  danger = false,
  onClick,
  disabled,
  children,
  sub,
  meta,
}: RowProps & {
  icon?: ReactNode;
  shortcut?: string;
  danger?: boolean;
  onClick?: () => void;
}) {
  return (
    <BaseMenu.Item
      className={cx('ui-mi', danger && 'ui-mi-danger')}
      {...(onClick && { onClick })}
      {...(disabled !== undefined && { disabled })}
    >
      <MenuRowContent lead={icon} sub={sub} meta={meta} {...(shortcut !== undefined && { shortcut })}>
        {children}
      </MenuRowContent>
    </BaseMenu.Item>
  );
}

export function MenuCheckboxItem({
  checked,
  onCheckedChange,
  disabled,
  children,
  sub,
  meta,
}: RowProps & { checked: boolean; onCheckedChange: (checked: boolean) => void }) {
  return (
    <BaseMenu.CheckboxItem
      className="ui-mi"
      checked={checked}
      onCheckedChange={(next) => onCheckedChange(next)}
      closeOnClick={false}
      {...(disabled !== undefined && { disabled })}
    >
      <span className="ui-ck" aria-hidden>
        <BaseMenu.CheckboxItemIndicator>
          <Check size={12} strokeWidth={3} className="ui-icon" />
        </BaseMenu.CheckboxItemIndicator>
      </span>
      <MenuRowContent sub={sub} meta={meta}>
        {children}
      </MenuRowContent>
    </BaseMenu.CheckboxItem>
  );
}

export function MenuRadioGroup({
  value,
  onValueChange,
  label,
  children,
}: {
  value: string;
  onValueChange: (value: string) => void;
  label?: string;
  children: ReactNode;
}) {
  return (
    <BaseMenu.RadioGroup
      value={value}
      onValueChange={(next: unknown) => {
        if (typeof next === 'string') onValueChange(next);
      }}
    >
      {label && <BaseMenu.GroupLabel className="ui-mh">{label}</BaseMenu.GroupLabel>}
      {children}
    </BaseMenu.RadioGroup>
  );
}

// `indicator="radio"` draws a radio at the start; `"tick"` draws a check at the end.
export function MenuRadioItem({
  value,
  indicator = 'radio',
  disabled,
  children,
  sub,
  meta,
}: RowProps & { value: string; indicator?: 'radio' | 'tick' }) {
  return (
    <BaseMenu.RadioItem
      className="ui-mi"
      value={value}
      closeOnClick={false}
      {...(disabled !== undefined && { disabled })}
    >
      {indicator === 'radio' && (
        <span className="ui-radio" aria-hidden>
          <BaseMenu.RadioItemIndicator className="ui-radio-dot" />
        </span>
      )}
      <MenuRowContent
        sub={sub}
        meta={meta}
        tick={
          indicator === 'tick' && (
            <BaseMenu.RadioItemIndicator className="ui-mi-tick">
              <Check size={16} className="ui-icon" aria-hidden />
            </BaseMenu.RadioItemIndicator>
          )
        }
      >
        {children}
      </MenuRowContent>
    </BaseMenu.RadioItem>
  );
}

export function MenuGroup({ label, children }: { label: string; children: ReactNode }) {
  return (
    <BaseMenu.Group>
      <BaseMenu.GroupLabel className="ui-mh">{label}</BaseMenu.GroupLabel>
      {children}
    </BaseMenu.Group>
  );
}

export function MenuSeparator() {
  return <BaseMenu.Separator className="ui-msep" />;
}

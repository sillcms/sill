import { Tabs as BaseTabs } from '@base-ui/react/tabs';
import type { ReactNode } from 'react';

export type TabItem = { value: string; label: ReactNode; count?: number };

// Underline tabs for page sections; panel tabs for the docked side panel.
export function Tabs({
  label,
  tabs,
  variant = 'underline',
  value,
  defaultValue,
  onValueChange,
  children,
}: {
  label: string;
  tabs: TabItem[];
  variant?: 'underline' | 'panel';
  value?: string;
  defaultValue?: string;
  onValueChange?: (value: string) => void;
  children?: ReactNode;
}) {
  return (
    <BaseTabs.Root
      {...(value !== undefined && { value })}
      {...(defaultValue !== undefined && { defaultValue })}
      {...(onValueChange && {
        onValueChange: (next: unknown) => {
          if (typeof next === 'string') onValueChange(next);
        },
      })}
    >
      <BaseTabs.List aria-label={label} className={variant === 'underline' ? 'ui-tabs' : 'ui-ptabs'}>
        {tabs.map((tab) => (
          <BaseTabs.Tab key={tab.value} value={tab.value} className={variant === 'underline' ? 'ui-tab' : 'ui-ptab'}>
            {tab.label}
            {tab.count !== undefined && <span className="ui-badge ui-tab-count">{tab.count}</span>}
          </BaseTabs.Tab>
        ))}
      </BaseTabs.List>
      {children}
    </BaseTabs.Root>
  );
}

export function TabPanel({ value, children }: { value: string; children: ReactNode }) {
  return <BaseTabs.Panel value={value}>{children}</BaseTabs.Panel>;
}

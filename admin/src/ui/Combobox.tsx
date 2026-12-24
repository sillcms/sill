import { Combobox as BaseCombobox } from '@base-ui/react/combobox';
import { Check, Plus, X } from 'lucide-react';
import { type ReactNode, useId, useState } from 'react';
import { type CreateRow, isCreateRow, withCreateRow } from './helpers';
import { MenuRowContent } from './Menu';

export type ComboItem = { value: string; label: string; meta?: ReactNode };

type Row = ComboItem | CreateRow;

const rowLabel = (row: Row) => (isCreateRow(row) ? row.create : row.label);
const rowKey = (row: Row) => (isCreateRow(row) ? `create:${row.create}` : row.value);

// Multi-select with chips. When the typed text names no existing item, a last
// row offers to create it; `onCreate` gets the text and decides what to add.
export function Combobox({
  label,
  items,
  value,
  onValueChange,
  onCreate,
  createNoun = 'item',
  placeholder,
  emptyText = 'No matches.',
  disabled = false,
  hideLabel = false,
  closeOnPick = false,
}: {
  label: string;
  items: ComboItem[];
  value: string[];
  onValueChange: (value: string[]) => void;
  onCreate?: (label: string) => void;
  createNoun?: string;
  placeholder?: string;
  emptyText?: string;
  disabled?: boolean;
  // A form row that shows the label itself keeps this one for screen readers.
  hideLabel?: boolean;
  // For a field that takes one value, where a pick is the end of the choice.
  closeOnPick?: boolean;
}) {
  const id = useId();
  const [query, setQuery] = useState('');
  const [open, setOpen] = useState(false);
  const rows: Row[] = onCreate ? withCreateRow(items, query, (item) => item.label) : items;
  const selected = value.flatMap((one) => {
    const item = items.find((choice) => choice.value === one);
    return item ? [item] : [];
  });

  return (
    <BaseCombobox.Root<Row, true>
      items={rows}
      multiple
      open={open}
      onOpenChange={setOpen}
      disabled={disabled}
      value={selected}
      onValueChange={(next) => {
        const created = next.find(isCreateRow);
        if (created && onCreate) onCreate(created.create);
        else onValueChange(next.flatMap((row) => (isCreateRow(row) ? [] : [row.value])));
        setQuery('');
        if (closeOnPick) setOpen(false);
      }}
      inputValue={query}
      onInputValueChange={setQuery}
      itemToStringLabel={rowLabel}
      itemToStringValue={rowKey}
      isItemEqualToValue={(a, b) => rowKey(a) === rowKey(b)}
    >
      <div className="ui-field">
        <label className={hideLabel ? 'ui-sr' : 'ui-label'} htmlFor={id}>
          {label}
        </label>
        <BaseCombobox.InputGroup className="ui-inp ui-cbx">
          <BaseCombobox.Chips className="ui-cbx-chips">
            <BaseCombobox.Value>
              {(chosen: Row[]) =>
                chosen.map((row) => (
                  <BaseCombobox.Chip key={rowKey(row)} className="ui-chip" aria-label={rowLabel(row)}>
                    {rowLabel(row)}
                    {!disabled && (
                      <BaseCombobox.ChipRemove aria-label={`Remove ${rowLabel(row)}`} className="ui-chip-x">
                        <X size={12} className="ui-icon" aria-hidden />
                      </BaseCombobox.ChipRemove>
                    )}
                  </BaseCombobox.Chip>
                ))
              }
            </BaseCombobox.Value>
          </BaseCombobox.Chips>
          <BaseCombobox.Input
            id={id}
            className="ui-cbx-input"
            {...(placeholder !== undefined && selected.length === 0 && { placeholder })}
          />
        </BaseCombobox.InputGroup>
      </div>
      <BaseCombobox.Portal>
        <BaseCombobox.Positioner sideOffset={6} align="start">
          <BaseCombobox.Popup className="ui-menu ui-anchor-width">
            <BaseCombobox.Empty className="ui-empty-row">{emptyText}</BaseCombobox.Empty>
            <BaseCombobox.List>
              {(row: Row) =>
                isCreateRow(row) ? (
                  <BaseCombobox.Item key={rowKey(row)} value={row} className="ui-mi ui-mi-create">
                    <MenuRowContent lead={<Plus size={16} className="ui-icon" />}>
                      Create {createNoun} “{row.create}”
                    </MenuRowContent>
                  </BaseCombobox.Item>
                ) : (
                  <BaseCombobox.Item key={rowKey(row)} value={row} className="ui-mi">
                    <MenuRowContent
                      meta={row.meta}
                      tick={
                        <BaseCombobox.ItemIndicator className="ui-mi-tick">
                          <Check size={16} className="ui-icon" aria-hidden />
                        </BaseCombobox.ItemIndicator>
                      }
                    >
                      {row.label}
                    </MenuRowContent>
                  </BaseCombobox.Item>
                )
              }
            </BaseCombobox.List>
          </BaseCombobox.Popup>
        </BaseCombobox.Positioner>
      </BaseCombobox.Portal>
    </BaseCombobox.Root>
  );
}

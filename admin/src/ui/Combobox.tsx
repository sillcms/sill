import { Combobox as BaseCombobox } from '@base-ui/react/combobox';
import { Check, Plus, X } from 'lucide-react';
import { useId, useState } from 'react';
import { type CreateRow, isCreateRow, withCreateRow } from './helpers';
import { MenuRowContent } from './Menu';

export type ComboItem = { value: string; label: string; meta?: string | undefined };

type MoreRow = { more: string };
type Row = ComboItem | CreateRow | MoreRow;

const isMoreRow = (row: Row): row is MoreRow => 'more' in row;
const rowLabel = (row: Row) => (isMoreRow(row) ? row.more : isCreateRow(row) ? row.create : row.label);
const rowKey = (row: Row) => (isMoreRow(row) ? 'more:' : isCreateRow(row) ? `create:${row.create}` : row.value);
const rowMeta = (row: Row) => (isMoreRow(row) || isCreateRow(row) ? undefined : row.meta);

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
  hideChips = false,
  showMetaInChips = false,
  onSearch,
  more,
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
  // For a field that lists the chosen items itself.
  hideChips?: boolean;
  // For choices whose meta tells two items with the same label apart.
  showMetaInChips?: boolean;
  // For items the server searches: it gets what is typed, and `items` holds the
  // matches, shown as they are. A value outside them is not in onValueChange.
  onSearch?: (query: string) => void;
  // For a list that does not hold every match: a last row that asks for the next ones.
  more?: { label: string; meta: string; onPick: () => void } | undefined;
}) {
  const id = useId();
  const [query, setQuery] = useState('');
  const [open, setOpen] = useState(false);
  const search = (next: string) => {
    setQuery(next);
    onSearch?.(next);
  };
  const rows: Row[] = onCreate ? withCreateRow(items, query, (item) => item.label) : more ? [...items, { more: more.label }] : items;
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
      onValueChange={(next, details) => {
        // Base UI empties the field when Escape is pressed with the list closed.
        // The key goes on to close the dialog around it instead.
        if (details.reason === 'escape-key') {
          details.allowPropagation();
          return;
        }
        if (next.some(isMoreRow)) {
          // Base UI closes a searched list and empties the field after a pick.
          details.cancel();
          more?.onPick();
          return;
        }
        const created = next.find(isCreateRow);
        if (created && onCreate) onCreate(created.create);
        else onValueChange(next.flatMap((row) => (isCreateRow(row) || isMoreRow(row) ? [] : [row.value])));
        search('');
        if (closeOnPick) setOpen(false);
      }}
      inputValue={query}
      onInputValueChange={search}
      {...(onSearch && { filter: null })}
      itemToStringLabel={rowLabel}
      itemToStringValue={rowKey}
      isItemEqualToValue={(a, b) => rowKey(a) === rowKey(b)}
    >
      <div className="ui-field">
        <label className={hideLabel ? 'ui-sr' : 'ui-label'} htmlFor={id}>
          {label}
        </label>
        <BaseCombobox.InputGroup className="ui-inp ui-cbx">
          {!hideChips && (
            <BaseCombobox.Chips className="ui-cbx-chips">
              <BaseCombobox.Value>
                {(chosen: Row[]) =>
                  chosen.map((row) => {
                    const label = rowLabel(row);
                    const meta = showMetaInChips ? rowMeta(row) : undefined;
                    const chipName = meta ? `${label} ${meta}` : label;
                    return (
                      <BaseCombobox.Chip key={rowKey(row)} className="ui-chip" aria-label={chipName}>
                        {meta ? (
                          <span>
                            {label}{' '}
                            <span className="ui-mi-sub">{meta}</span>
                          </span>
                        ) : (
                          label
                        )}
                        {!disabled && (
                          <BaseCombobox.ChipRemove aria-label={`Remove ${chipName}`} className="ui-chip-x">
                            <X size={12} className="ui-icon" aria-hidden />
                          </BaseCombobox.ChipRemove>
                        )}
                      </BaseCombobox.Chip>
                    );
                  })
                }
              </BaseCombobox.Value>
            </BaseCombobox.Chips>
          )}
          <BaseCombobox.Input
            id={id}
            className="ui-cbx-input"
            {...(placeholder !== undefined && (hideChips || selected.length === 0) && { placeholder })}
          />
        </BaseCombobox.InputGroup>
      </div>
      <BaseCombobox.Portal>
        <BaseCombobox.Positioner sideOffset={6} align="start">
          <BaseCombobox.Popup className="ui-menu ui-anchor-width">
            <BaseCombobox.Empty className="ui-empty-row">{emptyText}</BaseCombobox.Empty>
            <BaseCombobox.List>
              {(row: Row) =>
                isMoreRow(row) ? (
                  <BaseCombobox.Item key={rowKey(row)} value={row} className="ui-mi ui-mi-create">
                    <MenuRowContent meta={more?.meta}>{row.more}</MenuRowContent>
                  </BaseCombobox.Item>
                ) : isCreateRow(row) ? (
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

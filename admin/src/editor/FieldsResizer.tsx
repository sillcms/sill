import { useRef, type KeyboardEvent, type PointerEvent } from 'react';
import { MAX_FIELDS, MIN_FIELDS, fieldsFromKey, fieldsFromPointer } from './fields-width';

// The border between the fields panel and the preview, a separator that moves.
export function FieldsResizer({
  value,
  fieldsOnRight,
  onChange,
  onReset,
}: {
  value: number;
  fieldsOnRight: boolean;
  onChange: (percent: number) => void;
  onReset: () => void;
}) {
  const dragging = useRef(false);

  function move(event: PointerEvent<HTMLDivElement>) {
    const box = event.currentTarget.parentElement?.getBoundingClientRect();
    if (dragging.current && box) onChange(fieldsFromPointer(event.clientX, box, fieldsOnRight));
  }

  function key(event: KeyboardEvent<HTMLDivElement>) {
    const next = fieldsFromKey(event.key, value, fieldsOnRight);
    if (next === null) return;
    event.preventDefault();
    onChange(next);
  }

  return (
    <div
      role="separator"
      aria-orientation="vertical"
      aria-label="Fields panel width"
      aria-valuemin={MIN_FIELDS}
      aria-valuemax={MAX_FIELDS}
      aria-valuenow={value}
      aria-valuetext={`${value}% of the window`}
      tabIndex={0}
      className="ed-resize"
      title="Drag to resize. Double-click to reset."
      onPointerDown={(event) => {
        if (event.button !== 0) return;
        dragging.current = true;
        event.currentTarget.setPointerCapture(event.pointerId);
        event.preventDefault();
      }}
      onPointerMove={move}
      onPointerUp={() => (dragging.current = false)}
      onPointerCancel={() => (dragging.current = false)}
      onDoubleClick={onReset}
      onKeyDown={key}
    />
  );
}

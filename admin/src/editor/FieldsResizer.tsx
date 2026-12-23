import { useEffect, useRef, type KeyboardEvent, type PointerEvent } from 'react';
import { MAX_FIELDS, MIN_FIELDS, fieldsFromKey, fieldsFromPointer } from './fields-width';

export function FieldsResizer({
  value,
  min = MIN_FIELDS,
  fieldsOnRight,
  onChange,
  onReset,
}: {
  value: number;
  // The smallest share at the editor's current width (minFieldsFor).
  min?: number;
  fieldsOnRight: boolean;
  onChange: (percent: number) => void;
  onReset: () => void;
}) {
  // The pointer that holds the border, or null when no drag is under way.
  const dragging = useRef<number | null>(null);
  const barRef = useRef<HTMLDivElement>(null);
  const resizeHost = useRef<HTMLElement | null>(null);
  const end = (pointerId?: number) => {
    if (pointerId !== undefined && dragging.current !== pointerId) return;
    dragging.current = null;
    resizeHost.current?.removeAttribute('data-resizing');
    resizeHost.current = null;
  };
  const stop = (event: PointerEvent<HTMLDivElement>) => end(event.pointerId);

  // A release outside the window never reaches the bar; losing focus ends the drag too.
  useEffect(() => {
    const blur = () => end();
    window.addEventListener('blur', blur);
    return () => {
      window.removeEventListener('blur', blur);
      resizeHost.current?.removeAttribute('data-resizing');
      resizeHost.current = null;
    };
  }, []);

  function move(event: PointerEvent<HTMLDivElement>) {
    const box = event.currentTarget.parentElement?.getBoundingClientRect();
    if (dragging.current !== event.pointerId) return;
    if ((event.buttons & 1) === 0) return end();
    if (box) onChange(fieldsFromPointer(event.clientX, box, fieldsOnRight));
  }

  function key(event: KeyboardEvent<HTMLDivElement>) {
    const next = fieldsFromKey(event.key, value, fieldsOnRight, min);
    if (next === null) return;
    event.preventDefault();
    onChange(next);
  }

  return (
    <div
      role="separator"
      aria-orientation="vertical"
      aria-label="Fields panel width"
      aria-valuemin={min}
      aria-valuemax={MAX_FIELDS}
      aria-valuenow={value}
      aria-valuetext={`${value}% of the editor`}
      tabIndex={0}
      ref={barRef}
      className="ed-resize"
      title="Drag to resize. Double-click to reset."
      onPointerDown={(event) => {
        if (event.button !== 0 || dragging.current !== null) return;
        dragging.current = event.pointerId;
        resizeHost.current = event.currentTarget.parentElement;
        resizeHost.current?.setAttribute('data-resizing', '');
        event.currentTarget.setPointerCapture(event.pointerId);
        event.preventDefault();
      }}
      onPointerMove={move}
      onPointerUp={stop}
      onPointerCancel={stop}
      onLostPointerCapture={stop}
      onDoubleClick={onReset}
      onKeyDown={key}
    />
  );
}

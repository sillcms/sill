// How wide the fields panel is beside the live preview, as a percent of the
// editor, remembered per browser. Like the view choice it is only a layout.

export const MIN_FIELDS = 10;
export const MAX_FIELDS = 60;
export const FIELDS_STEP = 2;
// Side by side in the Form view the two share the room; Visual favours the page.
export const DEFAULT_FORM_FIELDS = 30;
export const DEFAULT_VISUAL_FIELDS = 26;

const KEY = 'sill.editor.fields-width';

export function clampFields(percent: number): number {
  return Math.round(Math.min(MAX_FIELDS, Math.max(MIN_FIELDS, percent)));
}

export function readFieldsWidth(storage: Pick<Storage, 'getItem'> = localStorage): number | null {
  const raw = storage.getItem(KEY);
  const value = raw === null ? NaN : Number(raw);
  return Number.isFinite(value) ? clampFields(value) : null;
}

export function writeFieldsWidth(percent: number | null, storage: Pick<Storage, 'setItem' | 'removeItem'> = localStorage) {
  if (percent === null) storage.removeItem(KEY);
  else storage.setItem(KEY, String(clampFields(percent)));
}

// The fields panel's share for a pointer at x. In the Form view the panel is
// left of the border, in Visual it is right of it.
export function fieldsFromPointer(x: number, box: { left: number; width: number }, fieldsOnRight: boolean): number {
  if (box.width <= 0) return DEFAULT_FORM_FIELDS;
  const share = fieldsOnRight ? (box.left + box.width - x) / box.width : (x - box.left) / box.width;
  return clampFields(share * 100);
}

// Arrow keys move the border, so Right widens a panel on its left and narrows one on its right.
export function fieldsFromKey(key: string, current: number, fieldsOnRight: boolean): number | null {
  if (key === 'Home') return MIN_FIELDS;
  if (key === 'End') return MAX_FIELDS;
  if (key !== 'ArrowLeft' && key !== 'ArrowRight') return null;
  const right = key === 'ArrowRight';
  return clampFields(current + (right !== fieldsOnRight ? FIELDS_STEP : -FIELDS_STEP));
}

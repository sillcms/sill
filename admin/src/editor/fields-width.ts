// How wide the fields panel is beside the live preview, as a percent of the
// editor, remembered per browser. Like the view choice it is only a layout.

export const MIN_FIELDS = 10;
// Where 10 percent is narrower than this, the minimum rises to this many px.
export const MIN_FIELDS_PX = 160;
export const MAX_FIELDS = 60;
export const FIELDS_STEP = 2;
// Side by side in the Form view the two share the room; Visual favours the page.
export const DEFAULT_FORM_FIELDS = 30;
export const DEFAULT_VISUAL_FIELDS = 26;

const KEY = 'sill.editor.fields-width';

// The smallest share for an editor this wide: 10 percent, or 160 px where
// that is more. Unknown widths (0) get the plain 10 percent.
export function minFieldsFor(width: number): number {
  if (width <= 0) return MIN_FIELDS;
  return Math.min(MAX_FIELDS, Math.max(MIN_FIELDS, Math.ceil((MIN_FIELDS_PX / width) * 100)));
}

export function clampFields(percent: number, min: number = MIN_FIELDS): number {
  return Math.round(Math.min(MAX_FIELDS, Math.max(min, percent)));
}

// The share drawn, announced and saved: the chosen one, raised to the minimum
// for this width, so the three always agree.
export function shownFields(percent: number, width: number): number {
  return clampFields(percent, minFieldsFor(width));
}

export function readFieldsWidth(storage?: Pick<Storage, 'getItem'>): number | null {
  try {
    const raw = (storage ?? localStorage).getItem(KEY);
    const value = raw === null ? NaN : Number(raw);
    return Number.isFinite(value) ? clampFields(value) : null;
  } catch {
    return null;
  }
}

export function writeFieldsWidth(percent: number | null, storage?: Pick<Storage, 'setItem' | 'removeItem'>) {
  try {
    if (percent === null) (storage ?? localStorage).removeItem(KEY);
    else (storage ?? localStorage).setItem(KEY, String(clampFields(percent)));
  } catch {
    // The width still applies to this open editor; remembering it is optional.
  }
}

// The fields panel's share for a pointer at x. In the Form view the panel is
// left of the border, in Visual it is right of it.
export function fieldsFromPointer(x: number, box: { left: number; width: number }, fieldsOnRight: boolean): number {
  if (box.width <= 0) return DEFAULT_FORM_FIELDS;
  const share = fieldsOnRight ? (box.left + box.width - x) / box.width : (x - box.left) / box.width;
  return clampFields(share * 100, minFieldsFor(box.width));
}

// Arrow keys move the border, so Right widens a panel on its left and narrows one on its right.
export function fieldsFromKey(key: string, current: number, fieldsOnRight: boolean, min: number = MIN_FIELDS): number | null {
  if (key === 'Home') return min;
  if (key === 'End') return MAX_FIELDS;
  if (key !== 'ArrowLeft' && key !== 'ArrowRight') return null;
  const right = key === 'ArrowRight';
  return clampFields(current + (right !== fieldsOnRight ? FIELDS_STEP : -FIELDS_STEP), min);
}

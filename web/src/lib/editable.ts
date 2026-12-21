import { AsyncLocalStorage } from "node:async_hooks";

// One flag per request, so a theme component can ask without a prop passed
// down through every layout and template.
const request = new AsyncLocalStorage<{ live: boolean }>();

/** Runs one request with the live preview flag off; the middleware wraps every request in it. */
export function withEditScope<T>(fn: () => T): T {
  return request.run({ live: false }, fn);
}

/** Turns the marks on for the rest of this request. Only _preview.astro calls it, for an lp_ token. */
export function markLivePreview(): void {
  const scope = request.getStore();
  if (scope) scope.live = true;
}

export function isLivePreview(): boolean {
  return request.getStore()?.live === true;
}

export type EditableMark = { "data-sill-field"?: string; "data-sill-multiline"?: "true" };

/**
 * The attributes that tell the live preview's edit layer which field an
 * element shows, or none outside a live preview. field is the path inside the
 * section, such as "heading" or "cards.1.title".
 */
export function editable(field: string, options: { multiline?: boolean } = {}): EditableMark {
  if (!isLivePreview()) return {};
  return options.multiline ? { "data-sill-field": field, "data-sill-multiline": "true" } : { "data-sill-field": field };
}

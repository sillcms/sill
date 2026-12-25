// What the editor says about an address textHref or sectionHref refuses.
export const LINK_RULE = 'Use a site path like /about/, an http(s) address, mailto: or tel:, without spaces.';

// The site refuses an address with a space, and people type phone numbers with them.
export function phoneWithoutSpaces(href: string): string {
  return /^\s*tel:/i.test(href) ? href.replace(/\s/g, '') : href;
}

// The link addresses the editor keeps: http(s), mailto:, tel: and site paths.
// Anything else (javascript:, data:, vbscript:, protocol-relative //host) is
// refused. Control characters and backslashes are refused anywhere, because
// browsers drop the first and read `/\host` as `//host`.
export function safeHref(href: string): string | null {
  const value = href.trim();
  if (/[\\\x00-\x1f\x7f]/.test(value)) return null;
  return /^(https?:\/\/|mailto:|tel:|\/(?!\/))/i.test(value) ? phoneWithoutSpaces(value) : null;
}

// Whether the API takes the address of a link; content.ValidLinkHref in Go is
// the rule, and both are tested with the same addresses.
function apiTakes(href: string): boolean {
  if (/^(?:mailto|tel):/i.test(href)) return /^[^:]+:[^\x00-\x20\x7f\\]+$/.test(href);
  if (/[\p{White_Space}\p{Cc}]/u.test(href)) return false;
  if (href.startsWith('/')) return !/^\/[/\\]/.test(href);
  const url = /^https?:\/\/(?:[^/?#@\\]*@)?([^/?#@]+)(\/[^?#]*)?(?:\?[^#]*)?(#.*)?$/i.exec(href);
  if (!url) return false;
  const [, host = '', path = '', fragment = ''] = url;
  // Go takes only bytes outside ASCII, and %25, as escapes in a host.
  return /^(?:\[[^\]]+\]|(?:[^:\\^`{|}%]|%[89a-f][\da-f]|%25)+)(?::\d*)?$/i.test(host) && !/%(?![\da-f]{2})/i.test(path + fragment);
}

// The address of a button, card or logo as it is saved, or null when the API
// refuses it.
export function sectionHref(href: string): string | null {
  const value = phoneWithoutSpaces(href.trim());
  return apiTakes(value) ? value : null;
}

// The same for a link someone types into a text, which must also be safe.
export function textHref(href: string): string | null {
  const value = safeHref(href);
  return value !== null && apiTakes(value) ? value : null;
}

type Def = { _key?: unknown; _type?: unknown; href?: unknown };
type Block = { markDefs?: unknown; children?: unknown };

// How many stored links, used by some text, carry an address safeHref
// refuses. The editor shows their text without the link, so the editor is told.
export function countUnsafeLinks(body: readonly unknown[]): number {
  let n = 0;
  for (const block of body) {
    const { markDefs, children } = (block ?? {}) as Block;
    if (!Array.isArray(markDefs) || !Array.isArray(children)) continue;
    const used = new Set(children.flatMap((c) => ((c as { marks?: unknown })?.marks as unknown[] | undefined) ?? []));
    for (const d of markDefs as Def[])
      if (d?._type === 'link' && typeof d.href === 'string' && used.has(d._key) && safeHref(d.href) === null) n++;
  }
  return n;
}

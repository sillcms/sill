// What the editor says about an address safeHref refuses.
export const LINK_RULE = 'Use a site path like /about/, an http(s) address, mailto: or tel:.';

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

// The same for a button, card or logo, whose address the API also takes with a
// backslash after the start of its path.
export function sectionHref(href: string): string | null {
  const value = href.trim();
  return safeHref(value) ?? (/^(https?:\/\/[^\s/\\]+\/|\/(?![/\\]))[^\s\x00-\x1f\x7f]*$/i.test(value) ? value : null);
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
